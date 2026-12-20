package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/pantalan"
)

// The Node overview's tabs: one endpoint each.

func TestTheContainersEndpointListsEveryContainerWithItsAppAndStats(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	app, err := s.apps.Create(t.Context(), domain.App{
		ProjectID: s.project(), Name: "shop", RepoURL: "https://example.test/acme/shop.git", Port: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Unix()
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			{
				ID: "c1", Names: []string{"/pantalan-shop-1"}, Image: "pantalan/shop:abc", Created: created,
				State: "running", Status: "Up 3 hours (healthy)", Health: &struct{ Status string }{"healthy"},
				Labels: map[string]string{domain.AppLabel: app.ID},
				Ports: []nodeinfo.Port{
					{IP: "127.0.0.1", PrivatePort: 8080, PublicPort: 49153, Type: "tcp"},
				},
			},
			{
				ID: "c2", Names: []string{"/db"}, Image: "postgres:17", Created: created,
				State: "running", Status: "Up 2 days",
				Ports: []nodeinfo.Port{
					{IP: "0.0.0.0", PrivatePort: 5432, PublicPort: 5432, Type: "tcp"},
					{IP: "::", PrivatePort: 5432, PublicPort: 5432, Type: "tcp"},
					{PrivatePort: 5433, Type: "tcp"},
				},
			},
			{
				ID: "c3", Names: []string{"/pantalan-gone-1"}, Image: "pantalan/gone:def", Created: created,
				State: "restarting", Status: "Restarting (1) 5 seconds ago",
				Labels: map[string]string{domain.AppLabel: "no-such-app"},
			},
		}
		d.stats = map[string]nodeinfo.ContainerStats{
			"c1": {CPUPercent: 12.5, HasCPU: true, MemUsed: 256 << 20, MemLimit: 1 << 30},
			"c2": {MemUsed: 64 << 20, MemLimit: 8 << 30},
		}
	})

	got := s.get("/api/v1/node/containers", withToken(adminToken))

	assertJSON(t, "GET /api/v1/node/containers", got, http.StatusOK, `[
		{
			"id": "c1", "name": "pantalan-shop-1", "image": "pantalan/shop:abc",
			"created": "2026-01-01T12:00:00Z",
			"state": "running", "health": "healthy", "status": "Up 3 hours (healthy)",
			"ports": [{"ip": "127.0.0.1", "private_port": 8080, "public_port": 49153, "type": "tcp"}],
			"app": {"id": "`+app.ID+`", "name": "shop"},
			"stats": {"cpu": 0.125, "memory_used": 268435456, "memory_limit": 1073741824}
		},
		{
			"id": "c2", "name": "db", "image": "postgres:17",
			"created": "2026-01-01T12:00:00Z",
			"state": "running", "status": "Up 2 days",
			"ports": [
				{"ip": "0.0.0.0", "private_port": 5432, "public_port": 5432, "type": "tcp"},
				{"private_port": 5433, "type": "tcp"}
			],
			"stats": {"memory_used": 67108864, "memory_limit": 8589934592}
		},
		{
			"id": "c3", "name": "pantalan-gone-1", "image": "pantalan/gone:def",
			"created": "2026-01-01T12:00:00Z",
			"state": "restarting", "status": "Restarting (1) 5 seconds ago", "trouble": "restarting",
			"ports": [],
			"app": {"id": "no-such-app"}
		}
	]`)
}

func TestPagedContainersFilterByStateAndSearch(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			{ID: "restart", Names: []string{"/web-restart"}, Created: 2, State: "restarting"},
			{ID: "failed-health", Names: []string{"/web"}, Image: "example/worker:1", Created: 2, State: "running", Status: "Up (unhealthy)"},
			{ID: "idle", Names: []string{"/web-idle"}, Created: 3, State: "exited"},
			{ID: "ok", Names: []string{"/worker"}, Created: 1, State: "running", Status: "Up (healthy)"},
		}
	})
	for _, tc := range []struct {
		query string
		ids   []string
	}{
		{"page=1&state=running&q=WORKER", []string{"failed-health", "ok"}},
		{"page=1&state=not-running&q=WEB", []string{"idle", "restart"}},
		{"page=1&state=trouble", []string{"failed-health", "restart"}},
		{"page=1&q=HEALTH", []string{"failed-health"}},
		{"page=9&q=missing", nil},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page := readInventoryResponse[httpapi.NodeContainerPage](t, s, "containers?"+tc.query)
			if page.Page != 1 || page.PageSize != 25 || page.Total != len(tc.ids) || page.Items == nil ||
				!slices.Equal(containerIDs(page.Items), tc.ids) {
				t.Errorf("page = %+v, want page 1 of size 25 with IDs %v", page, tc.ids)
			}
		})
	}
}

type inventoryStatsDocker struct {
	*fakeDocker
	lastIDs []string
}

func (d *inventoryStatsDocker) Stats(ctx context.Context, version string, ids []string) map[string]nodeinfo.ContainerStats {
	d.change(func(*fakeDocker) { d.lastIDs = slices.Clone(ids) })
	return d.fakeDocker.Stats(ctx, version, ids)
}

type inventoryAppLookups struct {
	pantalan.Store
	mu  sync.Mutex
	ids []string
}

func (a *inventoryAppLookups) GetApp(ctx context.Context, id string) (domain.App, error) {
	a.mu.Lock()
	a.ids = append(a.ids, id)
	a.mu.Unlock()
	return a.Store.GetApp(ctx, id)
}

func (a *inventoryAppLookups) takeIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := a.ids
	a.ids = nil
	return ids
}

func TestPagedContainersClampAndOnlyEnrichSelectedPage(t *testing.T) {
	s := newSeam(t)
	app, err := s.apps.Create(t.Context(), domain.App{
		ProjectID: s.project(), Name: "shop", RepoURL: "https://example.test/acme/shop.git", Port: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	docker := &inventoryStatsDocker{fakeDocker: s.docker}
	apps := &inventoryAppLookups{Store: s.edges.Store}
	s.edges.Docker, s.edges.Store = docker, apps
	s.restart()
	apps.takeIDs()
	healthyNode(s)

	var original []string
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = nil
		for i := 29; i >= 0; i-- {
			id := fmt.Sprintf("c-%02d", i)
			original = append(original, id)
			c := nodeinfo.Container{ID: id, Created: 1, State: "running"}
			switch i {
			case 29:
				c.Created = 2
			case 24, 25:
				c.Labels = map[string]string{domain.AppLabel: app.ID}
			case 1:
				c.State = "exited"
				c.Labels = map[string]string{domain.AppLabel: "off-page-app"}
			}
			d.summary.Containers = append(d.summary.Containers, c)
		}
		d.stats = map[string]nodeinfo.ContainerStats{"c-24": {MemUsed: 42}}
	})

	last := readInventoryResponse[httpapi.NodeContainerPage](t, s, "containers?page=999")
	wantLast := []string{"c-24", "c-25", "c-26", "c-27", "c-28"}
	if last.Page != 2 || last.Total != 30 || last.PageSize != 25 || !slices.Equal(containerIDs(last.Items), wantLast) {
		t.Fatalf("last page = %+v, want page 2 of size 25 with IDs %v", last, wantLast)
	}
	for _, c := range last.Items[:2] {
		if c.App == nil || c.App.ID != app.ID || c.App.Name != "shop" {
			t.Errorf("%s App = %+v, want shop", c.ID, c.App)
		}
	}
	if c := last.Items[0]; c.Stats == nil || c.Stats.MemoryUsed != 42 {
		t.Errorf("%s stats = %+v, want 42 bytes of memory", c.ID, c.Stats)
	}
	if got := apps.takeIDs(); !slices.Equal(got, []string{app.ID}) {
		t.Errorf("looked up Apps %v, want only the selected page's one App", got)
	}
	docker.change(func(*fakeDocker) {
		if !slices.Equal(docker.lastIDs, wantLast) {
			t.Errorf("asked for stats of %v, want %v", docker.lastIDs, wantLast)
		}
	})

	first := readInventoryResponse[httpapi.NodeContainerPage](t, s, "containers?page=1")
	wantFirst := []string{"c-29"}
	for i := 0; i < 24; i++ {
		wantFirst = append(wantFirst, fmt.Sprintf("c-%02d", i))
	}
	if first.Page != 1 || !slices.Equal(containerIDs(first.Items), wantFirst) {
		t.Errorf("first page IDs = %v, want %v", containerIDs(first.Items), wantFirst)
	}
	wantRunning := slices.Delete(slices.Clone(wantFirst), 2, 3) // c-01 is exited
	docker.change(func(*fakeDocker) {
		if !slices.Equal(docker.lastIDs, wantRunning) {
			t.Errorf("asked for stats of %v, want only running containers on page 1: %v", docker.lastIDs, wantRunning)
		}
	})

	all := readInventoryResponse[[]httpapi.NodeContainer](t, s, "containers?state=trouble&q=missing")
	if got := containerIDs(all); !slices.Equal(got, original) {
		t.Errorf("unpaged IDs = %v, want the unchanged Docker order %v", got, original)
	}
}

func readInventoryResponse[T any](t *testing.T, s *seam, path string) T {
	t.Helper()
	got := s.inProcessGET(t.Context(), "/api/v1/node/"+path)
	var result T
	if err := json.Unmarshal([]byte(got.body), &result); got.status != http.StatusOK || err != nil {
		t.Fatalf("GET %s = %d %q: %v", path, got.status, got.body, err)
	}
	return result
}

func containerIDs(containers []httpapi.NodeContainer) []string {
	ids := make([]string, len(containers))
	for i, c := range containers {
		ids[i] = c.ID
	}
	return ids
}

func TestOverviewAndContainersShareOnlySuccessfulDockerSummaries(t *testing.T) {
	for _, name := range []string{"success", "failure"} {
		t.Run(name, func(t *testing.T) {
			s, other := newSeam(t), newSeam(t)
			docker := &overviewDocker{failFirst: name == "failure"}
			s.edges.Docker = docker
			s.restart()
			other.docker.change(func(d *fakeDocker) {
				d.summary.Containers = []nodeinfo.Container{{ID: "different-node"}}
			})
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				docker.release = release
				overview := make(chan response, 1)
				go func() { overview <- s.inProcessGET(t.Context(), "/api/v1/node") }()
				synctest.Wait()

				containers := make(chan response, 1)
				go func() { containers <- s.inProcessGET(t.Context(), "/api/v1/node/containers") }()
				synctest.Wait()
				if docker.reads != 1 {
					t.Errorf("%d reads before the first finished, want 1", docker.reads)
				}

				otherContainers := other.inProcessGET(t.Context(), "/api/v1/node/containers")
				var list []httpapi.NodeContainer
				if err := json.Unmarshal([]byte(otherContainers.body), &list); err != nil ||
					otherContainers.status != http.StatusOK || len(list) != 1 || list[0].ID != "different-node" {
					t.Errorf("the other Node's containers = %d %s", otherContainers.status, otherContainers.body)
				}

				s.clock.advance(2 * time.Second) // the TTL starts when the read succeeds
				close(release)
				first, second := <-overview, <-containers
				wantReads := 1
				if docker.failFirst {
					wantReads = 2
				}
				if first.status != http.StatusOK || field(t, first, "docker.reachable") != !docker.failFirst {
					t.Errorf("overview = %d %s, want 200 with Docker reachable = %v", first.status, first.body, !docker.failFirst)
				}
				if second.status != http.StatusOK || docker.reads != wantReads {
					t.Errorf("Containers = %d %s after %d reads, want 200 after %d reads", second.status, second.body, docker.reads, wantReads)
				}

				s.clock.advance(999 * time.Millisecond)
				s.inProcessGET(t.Context(), "/api/v1/node")
				if docker.reads != wantReads {
					t.Errorf("summary reread before expiry: %d reads, want %d", docker.reads, wantReads)
				}
				s.clock.advance(time.Millisecond)
				s.inProcessGET(t.Context(), "/api/v1/node")
				if docker.reads != wantReads+1 {
					t.Errorf("summary not reread at expiry: %d reads, want %d", docker.reads, wantReads+1)
				}
			})
		})
	}
}

type overviewDocker struct {
	fakeDocker
	release   <-chan struct{}
	failFirst bool
	reads     int
}

func (d *overviewDocker) Summary(context.Context) (nodeinfo.DockerSummary, error) {
	d.mu.Lock()
	d.reads++
	first := d.reads == 1
	d.mu.Unlock()
	if first {
		<-d.release
		if d.failFirst {
			return nodeinfo.DockerSummary{}, errors.New("Docker failed the first read")
		}
	}
	return nodeinfo.DockerSummary{}, nil
}

func TestTheImagesEndpointListsTagsSizeCreationAndUse(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{
			{ID: "sha256:pg", RepoTags: []string{"postgres:17", "postgres:latest"}, Size: 450 << 20, Created: time.Date(2025, 12, 1, 8, 30, 0, 0, time.UTC).Unix()},
			{ID: "sha256:dangling", Size: 12 << 20, Created: time.Date(2025, 11, 2, 0, 0, 0, 0, time.UTC).Unix()},
		}
	})

	got := s.get("/api/v1/node/images", withToken(adminToken))

	assertJSON(t, "GET /api/v1/node/images", got, http.StatusOK, `[
		{"id": "sha256:pg", "tags": ["postgres:17", "postgres:latest"], "size": 471859200, "created": "2025-12-01T08:30:00Z", "in_use": true},
		{"id": "sha256:dangling", "tags": [], "size": 12582912, "created": "2025-11-02T00:00:00Z", "in_use": false}
	]`)
}

func TestPagedImagesFilterSearchAndSort(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{
			{ID: "sha256:z", RepoTags: []string{"other/worker:dev", "registry/worker:prod"}, Created: 9, Size: 40},
			{ID: "sha256:bb", RepoTags: []string{"registry/worker:prod"}, Created: 4, Size: 128},
			{ID: "sha256:a", Created: 9, Size: 40},
			{ID: "sha256:pg", Created: 10, Size: 8},
		}
	})
	for _, tc := range []struct {
		query string
		ids   []string
	}{
		{"page=1", []string{"sha256:pg", "sha256:a", "sha256:z", "sha256:bb"}},
		{"page=1&sort=size", []string{"sha256:bb", "sha256:a", "sha256:z", "sha256:pg"}},
		{"page=1&state=unused", []string{"sha256:a", "sha256:z"}},
		{"page=1&state=unused&q=WORKER%3APROD", []string{"sha256:z"}},
		{"page=1&q=SHA256%3APG", []string{"sha256:pg"}},
		{"page=2&q=missing", nil},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page := readInventoryResponse[httpapi.NodeImagePage](t, s, "images?"+tc.query)
			if page.Page != 1 || page.PageSize != 25 || page.Total != len(tc.ids) || page.Items == nil ||
				!slices.Equal(imageIDs(page.Items), tc.ids) {
				t.Errorf("page = %+v, want page 1 of size 25 with IDs %v", page, tc.ids)
			}
		})
	}
	all := readInventoryResponse[[]httpapi.NodeImage](t, s, "images?state=unused&sort=size")
	want := []string{"sha256:z", "sha256:bb", "sha256:a", "sha256:pg"}
	if got := imageIDs(all); !slices.Equal(got, want) {
		t.Errorf("unpaged IDs = %v, want the unchanged Docker order %v", got, want)
	}
}

func imageIDs(images []httpapi.NodeImage) []string {
	ids := make([]string, len(images))
	for i, img := range images {
		ids[i] = img.ID
	}
	return ids
}

func TestPagedInventoryDistinguishesInvalidQueriesFromAnUnreachableDaemon(t *testing.T) {
	s := newSeam(t)
	s.docker.change(func(d *fakeDocker) { d.down = errors.New("daemon stopped") })
	for _, endpoint := range []string{"containers", "images"} {
		for _, query := range []string{"page", "page=0", "page=-1", "page=1.5", "page=%ZZ", "page=1&page=2", "page=1&state=wrong"} {
			path := "/api/v1/node/" + endpoint + "?" + query
			got := s.inProcessGET(t.Context(), path)
			if got.status != http.StatusBadRequest || strings.Contains(got.body, "Docker unreachable") {
				t.Errorf("GET %s = %d %q, want query error (400)", path, got.status, got.body)
			}
		}
		path := "/api/v1/node/" + endpoint + "?page=1"
		got := s.inProcessGET(t.Context(), path)
		if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "Docker unreachable: daemon stopped") {
			t.Errorf("GET %s = %d %q, want Docker error (503)", path, got.status, got.body)
		}
	}
	if got := s.inProcessGET(t.Context(), "/api/v1/node/images?page=1&sort=wrong"); got.status != http.StatusBadRequest {
		t.Errorf("invalid image sort = %d %q, want 400", got.status, got.body)
	}
}

func TestTheDockerEndpointGivesTheEngineItsWarningsAndDiskUsage(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) {
		d.summary.APIVersion = "1.47"
		d.summary.DaemonAPIVersion = "1.48"
		d.summary.Info.Warnings = []string{"No swap limit support"}
		d.version = nodeinfo.DockerVersion{Version: "27.3.1", APIVersion: "1.48", MinAPIVersion: "1.24"}
		d.diskUsage = nodeinfo.DiskUsage{
			Images:     nodeinfo.DiskUse{Total: 5, Active: 2, Size: 2 << 30, Reclaimable: 1 << 30},
			Containers: nodeinfo.DiskUse{Total: 3, Active: 1, Size: 10 << 20, Reclaimable: 4 << 20},
			Volumes:    nodeinfo.DiskUse{Total: 1, Active: 1, Size: 100 << 20},
			BuildCache: nodeinfo.DiskUse{Total: 7, Size: 300 << 20, Reclaimable: 300 << 20},
		}
	})

	got := s.get("/api/v1/node/docker", withToken(adminToken))

	assertJSON(t, "GET /api/v1/node/docker", got, http.StatusOK, `{
		"version": "27.3.1",
		"api_version": "1.47",
		"min_api_version": "1.24",
		"max_api_version": "1.48",
		"driver": "overlay2",
		"cgroup_version": "2",
		"cgroup_driver": "systemd",
		"root_dir": "/var/lib/docker",
		"warnings": ["No swap limit support"],
		"disk_usage": {
			"images":      {"total": 5, "active": 2, "size": 2147483648, "reclaimable": 1073741824},
			"containers":  {"total": 3, "active": 1, "size": 10485760, "reclaimable": 4194304},
			"volumes":     {"total": 1, "active": 1, "size": 104857600, "reclaimable": 0},
			"build_cache": {"total": 7, "active": 0, "size": 314572800, "reclaimable": 314572800},
			"at": "2026-01-02T03:04:05Z"
		}
	}`)
}

func TestTheDockerEndpointStillAnswersWhenDiskUsageFails(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) {
		d.version = nodeinfo.DockerVersion{Version: "27.3.1", MinAPIVersion: "1.24"}
		d.dfErr = errors.New("docker: /system/df: context deadline exceeded")
	})

	got := s.get("/api/v1/node/docker", withToken(adminToken))

	if got.status != http.StatusOK {
		t.Fatalf("GET /api/v1/node/docker = %d %q, want 200", got.status, got.body)
	}
	if v := field(t, got, "version"); v != "27.3.1" {
		t.Errorf("version = %v, want 27.3.1", v)
	}
	if v := field(t, got, "disk_usage"); v != nil {
		t.Errorf("disk_usage = %v, want none", v)
	}
	if v := field(t, got, "disk_usage_error"); v != "docker: /system/df: context deadline exceeded" {
		t.Errorf("disk_usage_error = %v, want the reason", v)
	}
}

func TestDiskUsageIsSharedBetweenRequestsFor60Seconds(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	at := func() any { return field(t, s.get("/api/v1/node/docker", withToken(adminToken)), "disk_usage.at") }

	first := at()
	s.clock.advance(59 * time.Second)
	if again := at(); again != first || s.docker.diskUsageCalls() != 1 {
		t.Fatalf("59 s later: disk usage at %v after %d system/df calls, want the shared one from %v after 1", again, s.docker.diskUsageCalls(), first)
	}
	s.clock.advance(time.Second)
	if fresh := at(); fresh != "2026-01-02T03:05:05Z" || s.docker.diskUsageCalls() != 2 {
		t.Errorf("60 s later: disk usage at %v after %d system/df calls, want a fresh one after 2", fresh, s.docker.diskUsageCalls())
	}
}

func TestAFailedDiskUsageIsNotShared(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	s.docker.change(func(d *fakeDocker) { d.dfErr = errors.New("docker: /system/df: timeout") })
	s.get("/api/v1/node/docker", withToken(adminToken))
	s.docker.change(func(d *fakeDocker) { d.dfErr = nil })

	got := s.get("/api/v1/node/docker", withToken(adminToken))

	if v := field(t, got, "disk_usage.at"); v != "2026-01-02T03:04:05Z" {
		t.Errorf("disk_usage.at after a failed call = %v, want a fresh one", v)
	}
}

func TestTheEventsEndpointListsRecentEventsNewestFirstWithGapMarkers(t *testing.T) {
	s := newSeam(t)
	at := func(sec int) int64 { return time.Date(2026, 1, 2, 3, 0, sec, 500, time.UTC).UnixNano() }
	event := func(nano int64, action, id string, attrs map[string]string, gap bool) nodeinfo.Event {
		ev := nodeinfo.Event{Action: action, TimeNano: nano, GapBefore: gap}
		ev.Actor.ID = id
		ev.Actor.Attributes = attrs
		return ev
	}
	s.events.set(nodeinfo.EventLog{Events: []nodeinfo.Event{
		event(at(4), "health_status: unhealthy", "c1", map[string]string{"name": "web", "image": "pantalan/web:abc"}, false),
		event(at(3), "die", "c2", map[string]string{"name": "db", "image": "postgres:17", "exitCode": "137"}, false),
		event(at(2), "kill", "c2", map[string]string{"name": "db", "image": "postgres:17", "signal": "9"}, true),
		event(at(1), "start", "c3", map[string]string{"image": "busybox"}, false),
	}})

	got := s.get("/api/v1/node/events", withToken(adminToken))

	assertJSON(t, "GET /api/v1/node/events", got, http.StatusOK, `{"events": [
		{"time": "2026-01-02T03:00:04.0000005Z", "container_id": "c1", "container": "web", "image": "pantalan/web:abc", "action": "health_status", "health": "unhealthy", "gap_before": false},
		{"time": "2026-01-02T03:00:03.0000005Z", "container_id": "c2", "container": "db", "image": "postgres:17", "action": "die", "exit_code": 137, "gap_before": false},
		{"time": "2026-01-02T03:00:02.0000005Z", "container_id": "c2", "container": "db", "image": "postgres:17", "action": "kill", "signal": "9", "gap_before": true},
		{"time": "2026-01-02T03:00:01.0000005Z", "container_id": "c3", "image": "busybox", "action": "start", "gap_before": false}
	]}`)
}

func TestWithDockerUnreachableTheDockerTabsSaySoAndEventsAreKept(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	ev := nodeinfo.Event{Action: "die", TimeNano: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC).UnixNano()}
	ev.Actor.ID = "c1"
	ev.Actor.Attributes = map[string]string{"name": "db", "exitCode": "1"}
	s.events.set(nodeinfo.EventLog{Events: []nodeinfo.Event{ev}, Err: errors.New("docker: event stream ended: EOF")})
	s.docker.change(func(d *fakeDocker) {
		d.down = errors.New("docker: dial unix /var/run/docker.sock: connect: connection refused")
	})

	for _, path := range []string{"/api/v1/node/containers", "/api/v1/node/images", "/api/v1/node/docker"} {
		got := s.get(path, withToken(adminToken))
		assertJSON(t, "GET "+path, got, http.StatusServiceUnavailable,
			`{"error": "Docker unreachable: docker: dial unix /var/run/docker.sock: connect: connection refused"}`)
	}
	got := s.get("/api/v1/node/events", withToken(adminToken))
	assertJSON(t, "GET /api/v1/node/events", got, http.StatusOK, `{
		"events": [{"time": "2026-01-02T03:00:00Z", "container_id": "c1", "container": "db", "action": "die", "exit_code": 1, "gap_before": false}],
		"stream_error": "docker: event stream ended: EOF"
	}`)

	// Once Docker is back, the tabs answer again.
	s.docker.change(func(d *fakeDocker) { d.down = nil })
	if got := s.get("/api/v1/node/containers", withToken(adminToken)); got.status != http.StatusOK {
		t.Errorf("GET /api/v1/node/containers with Docker back = %d %q, want 200", got.status, got.body)
	}
}

var nodeEndpoints = []string{
	"/api/v1/node",
	"/api/v1/node/containers",
	"/api/v1/node/images",
	"/api/v1/node/docker",
	"/api/v1/node/events",
}

func TestEveryNodeEndpointTakesTheAdminTokenOrTheSessionCookieAndNothingElse(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	session := s.signedIn()

	for _, path := range nodeEndpoints {
		for name, tc := range map[string]struct {
			opts []option
			want int
		}{
			"the Admin Token":   {[]option{withToken(adminToken)}, http.StatusOK},
			"a session cookie":  {[]option{withSession(session)}, http.StatusOK},
			"no credential":     {nil, http.StatusUnauthorized},
			"a wrong token":     {[]option{withToken("nope")}, http.StatusUnauthorized},
			"an unknown cookie": {[]option{withSession("NOSUCHSESSION")}, http.StatusUnauthorized},
		} {
			if got := s.get(path, tc.opts...); got.status != tc.want {
				t.Errorf("GET %s with %s = %d %q, want %d", path, name, got.status, got.body, tc.want)
			}
		}
	}
}
