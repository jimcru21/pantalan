package nodeinfo

import (
	"context"

	"github.com/pantalan/pantalan/internal/service"
)

// StatusReading is the Node as service judges its status: the host's
// snapshot, and Docker's summary or why it couldn't be read.
func StatusReading(host Snapshot, docker DockerSummary, dockerErr error) service.NodeReading {
	r := service.NodeReading{DockerErr: dockerErr}
	if latest, ok := host.Latest(); ok {
		r.Sampled, r.HostErr = true, host.Err
		r.MemoryAvailable, r.MemoryTotal = latest.Memory.Available, latest.Memory.Total
		for _, d := range Disks(latest.Disk, docker, dockerErr) {
			r.Disks = append(r.Disks, service.NodeDisk{Path: d.Path, Total: d.Total, Free: d.Free})
		}
	}
	if dockerErr == nil {
		for _, c := range docker.Containers {
			r.Containers = append(r.Containers, service.NodeContainer{Name: c.Name(), State: c.State, Health: c.HealthStatus()})
		}
		r.DockerWarnings = docker.Info.Warnings
	}
	return r
}

// Disks are the filesystems the Node health panel shows: Docker's root
// dir, plus root (/) when that is another filesystem; just root when
// Docker's is unknown.
func Disks(root Disk, docker DockerSummary, dockerErr error) []Disk {
	if dockerErr != nil || docker.RootDiskErr != nil {
		return []Disk{root}
	}
	if docker.RootDisk.SameFilesystem(root) {
		return []Disk{docker.RootDisk}
	}
	return []Disk{docker.RootDisk, root}
}

// StatusReader is the service.NodeReader over the sampler's latest host
// sample and Docker's summary.
type StatusReader struct {
	Host   interface{ Snapshot() Snapshot }
	Docker interface {
		Summary(ctx context.Context) (DockerSummary, error)
	}
}

func (r StatusReader) ReadNode(ctx context.Context) service.NodeReading {
	summary, err := r.Docker.Summary(ctx)
	return StatusReading(r.Host.Snapshot(), summary, err)
}
