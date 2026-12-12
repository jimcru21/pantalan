package nodeinfo

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

// StatusReading is the Node as service judges its status: the host's
// snapshot, and Docker's summary or why it couldn't be read.
func StatusReading(host Snapshot, docker DockerSummary, dockerErr error) service.NodeReading {
	r := service.NodeReading{DockerErr: errString(dockerErr)}
	if latest, ok := host.Latest(); ok {
		r.Sampled, r.HostErr = true, errString(host.Err)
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

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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

// StatusDockerEvery is how often StatusReader reads Docker: each read is
// several Engine API calls, while the host is sampled anyway.
const StatusDockerEvery = time.Minute

// StatusReader is the service.NodeReader over the sampler's latest host
// sample and Docker's summary, read at most once every
// StatusDockerEvery by Now. It is for one goroutine.
type StatusReader struct {
	Host   interface{ Snapshot() Snapshot }
	Docker interface {
		Summary(ctx context.Context) (DockerSummary, error)
	}
	Now func() time.Time

	readAt    time.Time // zero before the first read
	summary   DockerSummary
	dockerErr error
}

func (r *StatusReader) ReadNode(ctx context.Context) service.NodeReading {
	if now := r.Now(); r.readAt.IsZero() || now.Sub(r.readAt) >= StatusDockerEvery {
		r.summary, r.dockerErr = r.Docker.Summary(ctx)
		r.readAt = now
	}
	return StatusReading(r.Host.Snapshot(), r.summary, r.dockerErr)
}
