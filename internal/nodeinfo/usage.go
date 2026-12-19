package nodeinfo

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// UsageReader is the service.UsageReader over Docker's Engine API: the
// container list, then one stats read of each running container of an
// App or a Database, through Docker.Stats and its cap on reads in flight;
// and over the host sampler's ring for the Node.
type UsageReader struct {
	Host   interface{ Snapshot() Snapshot }
	Docker interface {
		Summary(ctx context.Context) (DockerSummary, error)
		RunningContainers(ctx context.Context, label, value string) ([]Container, string, error)
		Stats(ctx context.Context, apiVersion string, ids []string) map[string]ContainerStats
	}
}

func (r UsageReader) ReadContainers(ctx context.Context) ([]service.ContainerUsage, error) {
	summary, err := r.Docker.Summary(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range summary.Containers {
		if c.Running() && (c.Labels[domain.AppLabel] != "" || c.Labels[domain.DatabaseLabel] != "") {
			ids = append(ids, c.ID)
		}
	}
	stats := r.Docker.Stats(ctx, summary.APIVersion, ids)
	var out []service.ContainerUsage
	for _, c := range summary.Containers {
		if s, ok := stats[c.ID]; ok {
			out = append(out, containerUsage(c, s))
		}
	}
	return out, nil
}

func (r UsageReader) ReadContainer(ctx context.Context, label, value string) (service.ContainerUsage, bool, error) {
	containers, version, err := r.Docker.RunningContainers(ctx, label, value)
	if err != nil {
		return service.ContainerUsage{}, false, err
	}
	for _, c := range containers {
		if c.Labels[label] != value || !c.Running() {
			continue
		}
		if s, ok := r.Docker.Stats(ctx, version, []string{c.ID})[c.ID]; ok {
			return containerUsage(c, s), true, nil
		}
	}
	return service.ContainerUsage{}, false, nil
}

func containerUsage(c Container, s ContainerStats) service.ContainerUsage {
	u := service.ContainerUsage{
		ID:             c.ID,
		App:            c.Labels[domain.AppLabel],
		Deployment:     c.Labels[domain.DeploymentLabel],
		Database:       c.Labels[domain.DatabaseLabel],
		CPUTotal:       s.CPUTotal,
		SystemCPUTotal: s.SystemCPUTotal,
		CPUs:           s.OnlineCPUs,
		MemoryUsed:     s.MemUsed,
		MemoryLimit:    s.MemLimit,
	}
	if s.HasCPU {
		u.CPU = new(s.CPUPercent / 100)
	}
	return u
}

// ReadNode is the Node's Usage from the samples read from from up to,
// not including, to: their average CPU, their highest memory used, and
// the load and the Node health panel's disks at the last of them.
func (r UsageReader) ReadNode(ctx context.Context, from, to time.Time) (service.NodeUsage, bool) {
	return readNodeUsage(ctx, r.Host.Snapshot(), from, to, r.Docker)
}

func readNodeUsage(ctx context.Context, snap Snapshot, from, to time.Time, docker interface {
	Summary(context.Context) (DockerSummary, error)
}) (service.NodeUsage, bool) {
	var out service.NodeUsage
	var last *Sample
	var cpu float64
	var cpus int
	for _, s := range snap.History {
		if s.At.Before(from) || !s.At.Before(to) {
			continue
		}
		if s.HasCPU {
			cpu += s.CPUPercent / 100
			cpus++
		}
		out.MemoryUsed, out.MemoryTotal = max(out.MemoryUsed, s.Memory.Used()), max(out.MemoryTotal, s.Memory.Total)
		last = &s
	}
	if last == nil {
		return out, false
	}
	if cpus > 0 {
		out.CPU = new(cpu / float64(cpus))
	}
	out.Load = last.Load[0]
	summary, err := docker.Summary(ctx)
	for _, d := range Disks(last.Disk, summary, err) {
		out.Disks = append(out.Disks, service.NodeDisk{Path: d.Path, Total: d.Total, Free: d.Free})
	}
	return out, true
}
