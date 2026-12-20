package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// nodeEvents serves the event ring, which outlives Docker going down.
func (h *handler) nodeEvents(w http.ResponseWriter, _ *http.Request) {
	out := NodeEventLog{Events: []NodeEvent{}}
	if h.deps.Events == nil {
		h.writeJSON(w, http.StatusOK, out)
		return
	}
	log := h.deps.Events.Recent()
	if log.Err != nil {
		out.StreamError = log.Err.Error()
	}
	for _, ev := range log.Events {
		attrs := ev.Actor.Attributes
		e := NodeEvent{
			Time:        ev.Time().UTC().Format(time.RFC3339Nano),
			ContainerID: ev.Actor.ID,
			Container:   attrs["name"],
			Image:       attrs["image"],
			Action:      ev.Action,
			GapBefore:   ev.GapBefore,
		}
		if action, health, ok := strings.Cut(ev.Action, ": "); ok && action == "health_status" {
			e.Action, e.Health = action, health
		}
		switch e.Action {
		case "die":
			if code, err := strconv.Atoi(attrs["exitCode"]); err == nil {
				e.ExitCode = &code
			}
		case "kill":
			e.Signal = attrs["signal"]
		}
		out.Events = append(out.Events, e)
	}
	h.writeJSON(w, http.StatusOK, out)
}

// dockerUnreachable answers a tab that reads Docker while it can't be.
func (h *handler) dockerUnreachable(w http.ResponseWriter, err error) {
	h.writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "Docker unreachable: " + err.Error()})
}

const inventoryPageSize = 25

type inventoryQuery struct {
	page           int
	q, state, sort string
}

func parseInventoryQuery(rawQuery string, states ...string) (inventoryQuery, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		// ParseQuery drops malformed values, including a malformed page.
		for param := range strings.SplitSeq(rawQuery, "&") {
			name, _, _ := strings.Cut(param, "=")
			if name, _ := url.QueryUnescape(name); name == "page" {
				return inventoryQuery{}, fmt.Errorf("%w: malformed inventory query", domain.ErrInvalid)
			}
		}
	}
	pages, paged := values["page"]
	if !paged {
		return inventoryQuery{}, nil
	}
	page, err := strconv.Atoi(pages[0])
	if err != nil || page < 1 || len(pages) != 1 {
		return inventoryQuery{}, domain.InvalidField("page", "page must be a positive integer")
	}
	state := values.Get("state")
	if state != "" && !slices.Contains(states, state) {
		return inventoryQuery{}, domain.InvalidField("state", "state must be one of: "+strings.Join(states, ", "))
	}
	return inventoryQuery{
		page: page, q: strings.ToLower(strings.TrimSpace(values.Get("q"))), state: state, sort: values.Get("sort"),
	}, nil
}

func inventoryPage[T any](items []T, page int) ([]T, int) {
	if len(items) == 0 {
		return items, 1
	}
	page = min(page, (len(items)-1)/inventoryPageSize+1)
	start := (page - 1) * inventoryPageSize
	return items[start:min(start+inventoryPageSize, len(items))], page
}

func (h *handler) nodeContainers(w http.ResponseWriter, r *http.Request) {
	query, err := parseInventoryQuery(r.URL.RawQuery, "running", "not-running", "trouble")
	if err != nil {
		h.writeError(w, err)
		return
	}
	ctx := r.Context()
	n := h.readNode(ctx, reuseDockerSummary)
	if n.dockerErr != nil {
		h.dockerUnreachable(w, n.dockerErr)
		return
	}
	containers := n.docker.Containers
	total := len(containers)
	page := query.page
	var names map[string]string
	if page == 0 {
		names = h.appNames(ctx, containers)
	} else {
		var matches []nodeinfo.Container
		for _, c := range containers {
			switch query.state {
			case "running":
				if !c.Running() {
					continue
				}
			case "not-running":
				if c.Running() {
					continue
				}
			case "trouble":
				if service.ContainerTrouble(c.State, c.HealthStatus()) == "" {
					continue
				}
			}
			if query.q == "" || strings.Contains(strings.ToLower(c.Name()), query.q) ||
				strings.Contains(strings.ToLower(c.Image), query.q) || strings.Contains(strings.ToLower(c.ID), query.q) {
				matches = append(matches, c)
			}
		}
		slices.SortFunc(matches, func(a, b nodeinfo.Container) int {
			if a.Created != b.Created {
				return cmp.Compare(b.Created, a.Created)
			}
			return strings.Compare(a.ID, b.ID)
		})
		total = len(matches)
		containers, page = inventoryPage(matches, page)
		names = h.pageAppNames(ctx, containers)
	}
	var running []string
	for _, c := range containers {
		if c.Running() {
			running = append(running, c.ID)
		}
	}
	var stats map[string]nodeinfo.ContainerStats
	if page == 0 || len(running) > 0 {
		stats = h.deps.Docker.Stats(ctx, n.docker.APIVersion, running)
	}
	out := make([]NodeContainer, 0, len(containers))
	for _, c := range containers {
		ctr := NodeContainer{
			ID:      c.ID,
			Name:    c.Name(),
			Image:   c.Image,
			Created: time.Unix(c.Created, 0).UTC().Format(time.RFC3339),
			State:   c.State,
			Health:  c.HealthStatus(),
			Status:  c.Status,
			Ports:   ports(c.Ports),
		}
		ctr.Trouble = service.ContainerTrouble(ctr.State, ctr.Health)
		if id, ok := c.Labels[domain.AppLabel]; ok {
			ctr.App = &ContainerApp{ID: id, Name: names[id]}
		}
		if s, ok := stats[c.ID]; ok && c.Running() {
			ctr.Stats = containerStats(s)
		}
		out = append(out, ctr)
	}
	if page != 0 {
		h.writeJSON(w, http.StatusOK, NodeContainerPage{Items: out, Total: total, Page: page, PageSize: inventoryPageSize})
		return
	}
	h.writeJSON(w, http.StatusOK, out)
}

func containerStats(s nodeinfo.ContainerStats) *ContainerStats {
	out := &ContainerStats{MemoryUsed: s.MemUsed, MemoryLimit: s.MemLimit}
	if s.HasCPU {
		cpu := s.CPUPercent / 100
		out.CPU = &cpu
	}
	return out
}

func (h *handler) nodeImages(w http.ResponseWriter, r *http.Request) {
	query, err := parseInventoryQuery(r.URL.RawQuery, "unused")
	if err != nil {
		h.writeError(w, err)
		return
	}
	if query.sort != "" && query.sort != "size" {
		h.writeError(w, domain.InvalidField("sort", "sort must be size"))
		return
	}
	ctx := r.Context()
	n := h.readNode(ctx, freshDockerSummary)
	var images []nodeinfo.Image
	if n.dockerErr == nil {
		images, n.dockerErr = h.deps.Docker.Images(ctx, n.docker.APIVersion)
	}
	if n.dockerErr != nil {
		h.dockerUnreachable(w, n.dockerErr)
		return
	}
	used := map[string]bool{}
	for _, c := range n.docker.Containers {
		used[c.ImageID] = true
	}
	page := query.page
	total := len(images)
	if page != 0 {
		var matches []nodeinfo.Image
		for _, img := range images {
			if query.state == "unused" && used[img.ID] {
				continue
			}
			if query.q == "" || strings.Contains(strings.ToLower(img.ID), query.q) ||
				slices.ContainsFunc(img.RepoTags, func(tag string) bool { return strings.Contains(strings.ToLower(tag), query.q) }) {
				matches = append(matches, img)
			}
		}
		slices.SortFunc(matches, func(a, b nodeinfo.Image) int {
			primaryA, primaryB := a.Created, b.Created
			if query.sort == "size" {
				primaryA, primaryB = a.Size, b.Size
			}
			if primaryA != primaryB {
				return cmp.Compare(primaryB, primaryA)
			}
			return strings.Compare(a.ID, b.ID)
		})
		total = len(matches)
		images, page = inventoryPage(matches, page)
	}
	out := make([]NodeImage, 0, len(images))
	for _, img := range images {
		tags := img.RepoTags
		if tags == nil {
			tags = []string{}
		}
		out = append(out, NodeImage{
			ID:      img.ID,
			Tags:    tags,
			Size:    img.Size,
			Created: time.Unix(img.Created, 0).UTC().Format(time.RFC3339),
			InUse:   used[img.ID],
		})
	}
	if page != 0 {
		h.writeJSON(w, http.StatusOK, NodeImagePage{Items: out, Total: total, Page: page, PageSize: inventoryPageSize})
		return
	}
	h.writeJSON(w, http.StatusOK, out)
}

func (h *handler) nodeDocker(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	n := h.readNode(ctx, freshDockerSummary)
	var v nodeinfo.DockerVersion
	if n.dockerErr == nil {
		v, n.dockerErr = h.deps.Docker.Version(ctx, n.docker.APIVersion)
	}
	if n.dockerErr != nil {
		h.dockerUnreachable(w, n.dockerErr)
		return
	}
	info := n.docker.Info
	out := NodeDockerInfo{
		Version:       v.Version,
		APIVersion:    n.docker.APIVersion,
		MinAPIVersion: v.MinAPIVersion,
		MaxAPIVersion: n.docker.DaemonAPIVersion,
		Driver:        info.Driver,
		CgroupVersion: info.CgroupVersion,
		CgroupDriver:  info.CgroupDriver,
		RootDir:       info.DockerRootDir,
		Warnings:      info.Warnings,
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	du, err := h.diskUsage.get(ctx, h.deps.Docker, n.docker.APIVersion)
	if err != nil {
		out.DiskUsageError = err.Error()
	} else {
		use := func(u nodeinfo.DiskUse) DockerDiskUse {
			return DockerDiskUse{Total: u.Total, Active: u.Active, Size: u.Size, Reclaimable: u.Reclaimable}
		}
		out.DiskUsage = &DockerDiskUsage{
			Images:     use(du.Images),
			Containers: use(du.Containers),
			Volumes:    use(du.Volumes),
			BuildCache: use(du.BuildCache),
			At:         du.At.UTC().Format(time.RFC3339),
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}

// diskUsageTTL is how long a system/df answer is shared before the next
// request asks Docker again: system/df is slow and grows with the Node's
// data.
const diskUsageTTL = 60 * time.Second

// sharedDiskUsage shares Docker's system/df answer between requests for
// diskUsageTTL after Docker computed it. Concurrent requests
// wait for one call rather than each making their own; a failed call
// isn't shared.
type sharedDiskUsage struct {
	now func() time.Time

	mu   sync.Mutex // held while system/df runs
	last *nodeinfo.DiskUsage
}

func (s *sharedDiskUsage) get(ctx context.Context, docker NodeDocker, apiVersion string) (nodeinfo.DiskUsage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil && s.now().Sub(s.last.At) < diskUsageTTL {
		return *s.last, nil
	}
	du, err := docker.DiskUsage(ctx, apiVersion)
	if err != nil {
		return nodeinfo.DiskUsage{}, err
	}
	s.last = &du
	return du, nil
}

// pageAppNames only looks up Apps whose containers made it onto the page.
func (h *handler) pageAppNames(ctx context.Context, cs []nodeinfo.Container) map[string]string {
	if h.deps.Apps == nil {
		return nil
	}
	var names map[string]string
	for _, c := range cs {
		id, appContainer := c.Labels[domain.AppLabel]
		if _, known := names[id]; !appContainer || known {
			continue
		}
		if names == nil {
			names = make(map[string]string)
		}
		app, err := h.deps.Apps.Get(ctx, id)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			h.deps.Log.Warn("look up app for the containers tab", "app", id, "err", err)
		}
		names[id] = app.Name
	}
	return names
}

// appNames maps App IDs to names, when any container is an App's.
func (h *handler) appNames(ctx context.Context, cs []nodeinfo.Container) map[string]string {
	names := map[string]string{}
	hasApp := false
	for _, c := range cs {
		_, ok := c.Labels[domain.AppLabel]
		hasApp = hasApp || ok
	}
	if !hasApp || h.deps.Apps == nil {
		return names
	}
	apps, err := h.deps.Apps.List(ctx)
	if err != nil {
		h.deps.Log.Warn("list apps for the containers tab", "err", err)
		return names
	}
	for _, a := range apps {
		names[a.ID] = a.Name
	}
	return names
}

// ports are a container's ports without duplicates and without the IPv6
// twin Docker lists next to a port published on every IPv4 address.
func ports(ps []nodeinfo.Port) []ContainerPort {
	type key struct {
		public, private int
		proto           string
	}
	v4 := map[key]bool{}
	for _, p := range ps {
		if p.PublicPort != 0 && !strings.Contains(p.IP, ":") {
			v4[key{p.PublicPort, p.PrivatePort, p.Type}] = true
		}
	}
	out := []ContainerPort{}
	seen := map[ContainerPort]bool{}
	for _, p := range ps {
		if strings.Contains(p.IP, ":") && v4[key{p.PublicPort, p.PrivatePort, p.Type}] {
			continue
		}
		cp := ContainerPort{PrivatePort: p.PrivatePort, Type: p.Type}
		if p.PublicPort != 0 {
			cp.IP, cp.PublicPort = p.IP, p.PublicPort
		}
		if !seen[cp] {
			seen[cp] = true
			out = append(out, cp)
		}
	}
	return out
}
