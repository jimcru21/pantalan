package nodeinfo

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/dockerengine"
)

// Docker reads the Node's Docker through the Engine API on its unix
// socket, with net/http and no SDK. Container lifecycle for deployments
// stays on the docker CLI (internal/runtime/docker).
type Docker struct {
	statfs func(path string, buf *syscall.Statfs_t) error
	now    func() time.Time
	engine *dockerengine.Client
	// statsSlots holds one token per stats request in flight, across all
	// callers: at most MaxStatsInFlight.
	statsSlots chan struct{}

	mu sync.Mutex
	// prevCPU is each running container's previous CPU sample, which
	// the next one's CPU % is a delta against.
	prevCPU map[string]cpuSample
}

// NewDocker reads the Engine API on socket. statfs is syscall.Statfs and
// now is time.Now, or fakes in tests; nil means the real ones.
func NewDocker(socket string, statfs func(path string, buf *syscall.Statfs_t) error, now func() time.Time) *Docker {
	if statfs == nil {
		statfs = syscall.Statfs
	}
	if now == nil {
		now = time.Now
	}
	return &Docker{
		statfs:     statfs,
		now:        now,
		statsSlots: make(chan struct{}, MaxStatsInFlight),
		prevCPU:    map[string]cpuSample{},
		engine:     dockerengine.OnSocket(socket),
	}
}

// DockerSummary is Docker as the top bar and the Node health panel show it.
type DockerSummary struct {
	// APIVersion is the version requests use: the daemon's, capped at
	// dockerengine.MaxAPIVersion. DaemonAPIVersion is the one /_ping reported.
	APIVersion, DaemonAPIVersion string
	Info                         DockerInfo
	Containers                   []Container // every container, running or not
	// RootDisk is the filesystem holding Info.DockerRootDir, unless
	// RootDiskErr says why it couldn't be read.
	RootDisk    Disk
	RootDiskErr error
}

// DockerInfo is the part of GET /info the Dashboard shows.
type DockerInfo struct {
	ServerVersion   string
	DockerRootDir   string
	Driver          string // storage driver
	CgroupVersion   string
	CgroupDriver    string
	Warnings        []string
	SecurityOptions []string
	Swarm           struct{ LocalNodeState string }
	// FirewallBackend's Driver is "nftables" when Docker doesn't use
	// iptables; empty before API 1.49.
	FirewallBackend struct{ Driver string }
}

// Container is one entry of GET /containers/json.
type Container struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	ImageID string
	Created int64 // Unix seconds
	State   string
	Status  string // Docker's own text: "Up 2 hours (healthy)"
	Labels  map[string]string
	Ports   []Port
	// Health is set from API 1.52 on; HealthStatus falls back to Status
	// before that.
	Health *struct{ Status string }
}

// Port is one of a container's ports, published or not.
type Port struct {
	IP          string
	PrivatePort int
	PublicPort  int
	Type        string
}

// Name is the container's name without Docker's leading slash.
func (c Container) Name() string {
	if len(c.Names) == 0 {
		return c.ID
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

// Running reports whether the container is running.
func (c Container) Running() bool { return c.State == "running" }

// HealthStatus is "healthy", "unhealthy", "starting", or "" for a
// container without a health check.
func (c Container) HealthStatus() string {
	if c.Health != nil && c.Health.Status != "none" {
		return c.Health.Status
	}
	switch {
	case strings.HasSuffix(c.Status, "(unhealthy)"):
		return "unhealthy"
	case strings.HasSuffix(c.Status, "(healthy)"):
		return "healthy"
	case strings.HasSuffix(c.Status, "(health: starting)"):
		return "starting"
	}
	return ""
}

// Summary pings Docker, negotiating the API version, then reads its info
// and container list, and statfs on its root dir. Any error means Docker
// is unreachable or not answering, and the summary is empty.
func (d *Docker) Summary(ctx context.Context) (DockerSummary, error) {
	s, err := d.summary(ctx)
	if err != nil {
		return DockerSummary{}, err
	}
	if s.Info.DockerRootDir != "" {
		s.RootDisk, s.RootDiskErr = readDisk(d.statfs, s.Info.DockerRootDir)
	} else {
		s.RootDiskErr = errors.New("docker reports no DockerRootDir")
	}
	return s, nil
}

func (d *Docker) summary(ctx context.Context) (DockerSummary, error) {
	var s DockerSummary
	var err error
	if s.APIVersion, s.DaemonAPIVersion, err = d.engine.Ping(ctx); err != nil {
		return DockerSummary{}, err
	}
	if err := d.engine.Get(ctx, s.APIVersion, "/info", nil, &s.Info); err != nil {
		return DockerSummary{}, err
	}
	err = d.engine.Get(ctx, s.APIVersion, "/containers/json", url.Values{"all": {"1"}}, &s.Containers)
	return s, err
}

// RunningContainers lists the running containers with the given label value.
func (d *Docker) RunningContainers(ctx context.Context, label, value string) ([]Container, string, error) {
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return nil, "", err
	}
	filters, _ := json.Marshal(map[string][]string{
		"label": {label + "=" + value}, "status": {"running"},
	})
	var containers []Container
	err = d.engine.Get(ctx, version, "/containers/json", url.Values{"filters": {string(filters)}}, &containers)
	return containers, version, err
}

// Image is one entry of GET /images/json.
type Image struct {
	ID          string `json:"Id"`
	RepoTags    []string
	RepoDigests []string
	Size        int64
	Created     int64 // Unix seconds
}

// Images lists the images, through the apiVersion a Summary negotiated.
func (d *Docker) Images(ctx context.Context, apiVersion string) ([]Image, error) {
	var images []Image
	if err := d.engine.Get(ctx, apiVersion, "/images/json", nil, &images); err != nil {
		return nil, err
	}
	return images, nil
}
