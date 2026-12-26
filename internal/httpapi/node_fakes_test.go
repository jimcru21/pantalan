package httpapi_test

import (
	"context"
	"sync"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// The Node information sources the overview reads through: the host
// sampler, Docker's Engine API and Docker's event ring. Each holds what
// a test set on it and answers with that.

// fakeHost is the host sampler; set its snapshot with set.
type fakeHost struct {
	mu   sync.Mutex
	snap nodeinfo.Snapshot
}

func (h *fakeHost) set(snap nodeinfo.Snapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.snap = snap
}

// Run samples nothing: a test sets the snapshot.
func (h *fakeHost) Run(ctx context.Context, _ <-chan time.Time) { <-ctx.Done() }

func (h *fakeHost) Snapshot() nodeinfo.Snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snap
}

// fakePublicIP is the Public IP resolver; set ip, or leave it "" for
// unknown.
type fakePublicIP struct {
	mu         sync.Mutex
	ip         string
	beforeRead func()
}

func (p *fakePublicIP) set(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ip = ip
}

func (p *fakePublicIP) IP() string {
	p.mu.Lock()
	ip, before := p.ip, p.beforeRead
	p.mu.Unlock()
	if before != nil {
		before()
	}
	return ip
}

// fakeDocker is Docker's Engine API. While down is set, every call
// fails with it, as an unreachable daemon does. DiskUsage answers with
// diskUsage stamped with the seam clock's time, and counts its calls.
type fakeDocker struct {
	clock *fakeClock

	mu        sync.Mutex
	down      error
	listErr   error
	summary   nodeinfo.DockerSummary
	stats     map[string]nodeinfo.ContainerStats
	images    []nodeinfo.Image
	version   nodeinfo.DockerVersion
	diskUsage nodeinfo.DiskUsage
	dfErr     error
	dfCalls   int
	// summaries counts the Summary reads, each several Engine API calls.
	summaries int
}

func (d *fakeDocker) change(f func(*fakeDocker)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

func (d *fakeDocker) Summary(context.Context) (nodeinfo.DockerSummary, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.summaries++
	if d.down != nil {
		return nodeinfo.DockerSummary{}, d.down
	}
	return d.summary, nil
}

func (d *fakeDocker) FirewallInfo(context.Context) (string, []domain.PublishedContainer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down != nil {
		return "", nil, d.down
	}
	if d.listErr != nil {
		return d.summary.Info.FirewallBackend.Driver, nil, d.listErr
	}
	return d.summary.Info.FirewallBackend.Driver, d.summary.PublishedPorts(), nil
}

func (d *fakeDocker) RunningContainers(_ context.Context, label, value string) ([]nodeinfo.Container, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down != nil {
		return nil, "", d.down
	}
	if d.listErr != nil {
		return nil, "", d.listErr
	}
	var out []nodeinfo.Container
	for _, c := range d.summary.Containers {
		if c.Running() && c.Labels[label] == value {
			out = append(out, c)
		}
	}
	return out, d.summary.APIVersion, nil
}

func (d *fakeDocker) summaryReads() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.summaries
}

func (d *fakeDocker) Stats(_ context.Context, _ string, ids []string) map[string]nodeinfo.ContainerStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]nodeinfo.ContainerStats{}
	for _, id := range ids {
		if s, ok := d.stats[id]; ok {
			out[id] = s
		}
	}
	return out
}

func (d *fakeDocker) Images(context.Context, string) ([]nodeinfo.Image, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down != nil {
		return nil, d.down
	}
	return d.images, nil
}

func (d *fakeDocker) ReadLocalImages(context.Context) (service.DockerInventory, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down != nil {
		return service.DockerInventory{}, d.down
	}
	if d.listErr != nil {
		return service.DockerInventory{}, d.listErr
	}
	out := service.DockerInventory{Used: map[string]bool{}, ContainerImages: map[string]string{}}
	for _, image := range d.images {
		out.Images = append(out.Images, service.DockerImage{ID: image.ID, RepoTags: image.RepoTags, RepoDigests: image.RepoDigests, Size: image.Size})
	}
	for _, c := range d.summary.Containers {
		out.Used[c.ImageID] = true
		out.ContainerImages[c.ID] = c.ImageID
	}
	return out, nil
}

func (d *fakeDocker) ContainerImageID(_ context.Context, container string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.summary.Containers {
		if c.ID == container {
			return c.ImageID, nil
		}
	}
	return "", domain.ErrNotFound
}

func (d *fakeDocker) RemoveLocalImage(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, image := range d.images {
		if image.ID == id {
			d.images = append(d.images[:i], d.images[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (d *fakeDocker) Version(context.Context, string) (nodeinfo.DockerVersion, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down != nil {
		return nodeinfo.DockerVersion{}, d.down
	}
	return d.version, nil
}

func (d *fakeDocker) DiskUsage(context.Context, string) (nodeinfo.DiskUsage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dfCalls++
	if d.down != nil {
		return nodeinfo.DiskUsage{}, d.down
	}
	if d.dfErr != nil {
		return nodeinfo.DiskUsage{}, d.dfErr
	}
	du := d.diskUsage
	du.At = d.clock.Now()
	return du, nil
}

func (d *fakeDocker) diskUsageCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dfCalls
}

// fakeEvents is Docker's recent container events, and its event stream:
// send reports one event to the subscriber.
type fakeEvents struct {
	mu         sync.Mutex
	log        nodeinfo.EventLog
	subscriber func(service.ContainerEvent)
}

func (e *fakeEvents) Subscribe(f func(service.ContainerEvent)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.subscriber = f
}

// send has Docker report ev, and returns once the subscriber has heard
// it.
func (e *fakeEvents) send(ev nodeinfo.Event) {
	e.mu.Lock()
	f := e.subscriber
	e.mu.Unlock()
	if f != nil {
		f(ev.Container())
	}
}

func (e *fakeEvents) set(log nodeinfo.EventLog) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = log
}

// Run follows nothing: a test sets the events.
func (e *fakeEvents) Run(ctx context.Context, _ func(time.Duration) <-chan time.Time) { <-ctx.Done() }

func (e *fakeEvents) Recent() nodeinfo.EventLog {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.log
}

// fsid is a statfs filesystem ID; disks with the same one are the same
// filesystem.
func fsid(n int32) syscall.Fsid { return syscall.Fsid{X__val: [2]int32{n, 0}} }
