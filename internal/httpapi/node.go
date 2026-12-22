package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// The Node overview reads the Node straight from package nodeinfo, not
// through the service layer: it is read-only and holds no rules about
// Apps (ADR 0003). Its one rule, the Node's status, is service's
// (NodeReading.Status), which the background check shares. These are the
// small interfaces it reads through; cmd/pantalan wires the nodeinfo
// implementations in.

// NodeHost is the Node's host health; nodeinfo.Sampler provides it.
type NodeHost interface {
	Snapshot() nodeinfo.Snapshot
}

// NodeDocker is the Node's Docker, read through the Engine API;
// nodeinfo.Docker provides it.
type NodeDocker interface {
	// Summary is an error when Docker is unreachable.
	Summary(ctx context.Context) (nodeinfo.DockerSummary, error)
	// Stats are the running containers' CPU and memory, by ID, through
	// the API version a Summary negotiated.
	Stats(ctx context.Context, apiVersion string, ids []string) map[string]nodeinfo.ContainerStats
	Images(ctx context.Context, apiVersion string) ([]nodeinfo.Image, error)
	ReadLocalImages(context.Context) (service.DockerInventory, error)
	Version(ctx context.Context, apiVersion string) (nodeinfo.DockerVersion, error)
	// DiskUsage is system/df, which is slow; the handler shares its
	// answer between requests for diskUsageTTL.
	DiskUsage(ctx context.Context, apiVersion string) (nodeinfo.DiskUsage, error)
}

// NodeEvents is Docker's recent container events; nodeinfo.EventStream
// provides it.
type NodeEvents interface {
	Recent() nodeinfo.EventLog
}

// NodePublicIP is the Node's Public IP; package publicip provides it.
type NodePublicIP interface {
	// IP is the Public IP, or "" while it is unknown. It never blocks.
	IP() string
}

// nodeRead is what one request reads of the Node: the sampler's snapshot
// and a Docker summary.
type nodeRead struct {
	host   nodeinfo.Snapshot
	docker nodeinfo.DockerSummary
	// dockerErr is why Docker couldn't be read: it is unreachable.
	dockerErr error
}

type dockerSummaryPolicy uint8

const (
	freshDockerSummary dockerSummaryPolicy = iota
	reuseDockerSummary
)

func (h *handler) readNode(ctx context.Context, policy dockerSummaryPolicy) nodeRead {
	var n nodeRead
	if h.deps.Host != nil {
		n.host = h.deps.Host.Snapshot()
	}
	switch {
	case h.deps.Docker == nil:
		n.dockerErr = errors.New("no Docker configured")
	case policy == reuseDockerSummary:
		n.docker, n.dockerErr = h.dockerSummary.get(ctx, h.deps.Docker, h.deps.Now)
	default:
		n.docker, n.dockerErr = h.deps.Docker.Summary(ctx)
	}
	return n
}

// sharedDockerSummary belongs to one handler's local Node. Only a
// successful read satisfies waiters; a failure lets one try again.
type sharedDockerSummary struct {
	mu      sync.Mutex
	pending chan struct{}
	last    nodeinfo.DockerSummary
	expires time.Time
}

func (s *sharedDockerSummary) get(ctx context.Context, docker NodeDocker, now func() time.Time) (nodeinfo.DockerSummary, error) {
	for {
		s.mu.Lock()
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nodeinfo.DockerSummary{}, err
		}
		if now().Before(s.expires) {
			last := s.last
			s.mu.Unlock()
			return last, nil
		}
		if pending := s.pending; pending != nil {
			s.mu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return nodeinfo.DockerSummary{}, ctx.Err()
			}
		}

		s.pending = make(chan struct{})
		s.mu.Unlock()
		summary, err := docker.Summary(ctx)
		s.mu.Lock()
		if err == nil {
			s.last = summary
			s.expires = now().Add(time.Second)
		} else {
			s.last = nodeinfo.DockerSummary{}
			s.expires = time.Time{}
		}
		close(s.pending)
		s.pending = nil
		s.mu.Unlock()
		return summary, err
	}
}

// status is the Node's status as n reads it, by service's rule.
func (n nodeRead) status() NodeStatus {
	return nodeStatus(nodeinfo.StatusReading(n.host, n.docker, n.dockerErr).Status())
}

func nodeStatus(st service.NodeStatus) NodeStatus {
	status := NodeStatus{Level: StatusLevel(st.Level), Reasons: st.Reasons}
	if len(st.ReasonDetails) != 0 {
		status.ReasonDetails = make([]NodeReason, len(st.ReasonDetails))
		for i, reason := range st.ReasonDetails {
			status.ReasonDetails[i] = NodeReason{
				Kind: string(reason.Kind), Level: StatusLevel(reason.Level), Message: reason.Message, Resource: reason.Resource,
			}
		}
	}
	return status
}

func (h *handler) node(w http.ResponseWriter, r *http.Request) {
	first, err := h.deps.Nodes.Get(r.Context(), domain.FirstNodeID)
	if err != nil {
		h.writeError(w, err)
		return
	}
	n := h.readNode(r.Context(), reuseDockerSummary)
	out := Node{
		Name:   first.Name,
		IP:     localIP(r),
		Arch:   runtime.GOARCH,
		Status: n.status(),
		Docker: dockerTile(n),
	}
	if h.deps.PublicIP != nil {
		out.PublicIP = h.deps.PublicIP.IP()
	}
	out.Host, out.HostError = n.hostInfo()
	h.writeJSON(w, http.StatusOK, out)
}

// hostInfo is the host's latest reading and its recent history, missing until
// the sampler has one, and why the latest read failed, if it did.
func (n nodeRead) hostInfo() (_ *NodeHostInfo, hostErr string) {
	snap := n.host
	if snap.Err != nil {
		hostErr = snap.Err.Error()
	}
	latest, ok := snap.Latest()
	if !ok {
		return nil, hostErr
	}
	disks := nodeinfo.Disks(latest.Disk, n.docker, n.dockerErr)
	host := &NodeHostInfo{
		Hostname:      latest.Hostname,
		OS:            latest.OS,
		UptimeSeconds: int64(latest.Uptime / time.Second),
		Load:          latest.Load,
		CPU:           CPUTile{History: []float64{}},
		Disks:         []DiskTile{},
	}
	if latest.HasCPU {
		r := latest.CPUPercent / 100
		host.CPU.Ratio = &r
	}
	mem := latest.Memory
	host.Memory = MemoryTile{
		Total:     mem.Total,
		Available: mem.Available,
		Used:      mem.Used(),
		SwapTotal: mem.SwapTotal,
		SwapUsed:  mem.SwapUsed(),
		History:   []float64{},
	}
	if snap.PantalanErr != nil {
		host.PantalanError = snap.PantalanErr.Error()
	}
	if latest.HasPantalan {
		host.Pantalan = &PantalanTile{MemoryUsed: latest.Pantalan.MemoryUsed, MemoryHistory: []*uint64{}, CPUHistory: []*float64{}}
		if latest.HasPantalanCPU {
			r := latest.PantalanCPUPercent / 100
			host.Pantalan.CPURatio = &r
		}
	}
	for _, s := range snap.History {
		if s.HasCPU {
			host.CPU.History = append(host.CPU.History, s.CPUPercent/100)
		}
		host.Memory.History = append(host.Memory.History, ratio(s.Memory.Used(), s.Memory.Total))
		// Pantalan's histories keep step with the Node's, entry for entry.
		if p := host.Pantalan; p != nil {
			p.MemoryHistory = append(p.MemoryHistory, orNull(s.Pantalan.MemoryUsed, s.HasPantalan))
			if s.HasCPU {
				p.CPUHistory = append(p.CPUHistory, orNull(s.PantalanCPUPercent/100, s.HasPantalanCPU))
			}
		}
	}
	for _, d := range disks {
		host.Disks = append(host.Disks, DiskTile{Path: d.Path, Total: d.Total, Free: d.Free})
	}
	return host, hostErr
}

func dockerTile(n nodeRead) DockerTile {
	if n.dockerErr != nil {
		return DockerTile{Error: n.dockerErr.Error()}
	}
	counts := &ContainerCounts{Total: len(n.docker.Containers)}
	for _, c := range n.docker.Containers {
		if c.Running() {
			counts.Running++
		}
		if c.HealthStatus() == "unhealthy" {
			counts.Unhealthy++
		}
	}
	return DockerTile{Reachable: true, Version: n.docker.Info.ServerVersion, Containers: counts}
}

// orNull is v, or nil (null in JSON) when the sample has no such reading.
func orNull[T any](v T, ok bool) *T {
	if !ok {
		return nil
	}
	return &v
}

// ratio is part as a share of whole, 0 when whole is.
func ratio(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

// localIP is the Node address this request came in on.
func localIP(r *http.Request) string {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}
