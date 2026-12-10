package service

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The Node's status: its level and the reasons for it, decided here, not
// in the browser, for both GET /api/v1/node and WatchNodeStatus.

// NodeLevel is the Node status's colour.
type NodeLevel string

const (
	NodeOK   NodeLevel = "ok"   // green
	NodeWarn NodeLevel = "warn" // amber: a disk or memory under 10 % free, a container in trouble, a Docker warning, or a failed host read
	NodeDown NodeLevel = "down" // red: Docker is unreachable
	NodeOff  NodeLevel = "off"  // grey: no host reading yet
)

// NodeStatus is the Node's level and its reasons, one line each: what is
// wrong, or "Healthy".
type NodeStatus struct {
	Level   NodeLevel
	Reasons []string
}

// NodeReading is the Node as its status is judged: the host's latest
// sample and Docker.
type NodeReading struct {
	// Sampled is false until the host has a sample; the host's fields
	// are then empty.
	Sampled bool
	// HostErr is why the latest host read failed: the sample is older.
	HostErr error
	// Disks are the filesystems the Node health panel shows.
	Disks                        []NodeDisk
	MemoryAvailable, MemoryTotal uint64
	// DockerErr is why Docker couldn't be read; the Docker fields are
	// then empty.
	DockerErr      error
	Containers     []NodeContainer
	DockerWarnings []string
}

// NodeDisk is one filesystem, in bytes.
type NodeDisk struct {
	Path        string
	Total, Free uint64
}

// NodeContainer is one container, running or not.
type NodeContainer struct {
	Name, State string
	// Health is "healthy", "unhealthy", "starting", or "" for a container
	// without a health check.
	Health string
}

// Status is the Node's status as r reads it: grey until the host has a
// sample; amber when a disk the panel shows or memory runs under 10 %
// free, when the latest host read failed, for a container that is
// unhealthy or restarting and for each warning Docker reports; red,
// first, when Docker is unreachable. The thresholds are fixed in v1.
func (r NodeReading) Status() NodeStatus {
	if !r.Sampled {
		return NodeStatus{Level: NodeOff, Reasons: []string{"No Node information yet"}}
	}
	st := NodeStatus{Level: NodeOK}
	if r.HostErr != nil {
		st.warn("Can't read the Node, so this is older data: " + r.HostErr.Error())
	}
	for _, disk := range r.Disks {
		if underTenth(disk.Free, disk.Total) {
			st.warn("Disk " + disk.Path + " has under 10% free")
		}
	}
	if underTenth(r.MemoryAvailable, r.MemoryTotal) {
		st.warn("Memory has under 10% available")
	}
	if r.DockerErr != nil {
		st.Level = NodeDown
		st.Reasons = append([]string{"Docker unreachable: " + r.DockerErr.Error()}, st.Reasons...)
	}
	for _, c := range r.Containers {
		if trouble := ContainerTrouble(c.State, c.Health); trouble != "" {
			st.warn("Container " + c.Name + " is " + trouble)
		}
	}
	for _, w := range r.DockerWarnings {
		st.warn("Docker: " + w)
	}
	if len(st.Reasons) == 0 {
		st.Reasons = []string{"Healthy"}
	}
	return st
}

// warn turns the status amber for reason, unless it is red.
func (s *NodeStatus) warn(reason string) {
	if s.Level != NodeDown {
		s.Level = NodeWarn
	}
	s.Reasons = append(s.Reasons, reason)
}

// ContainerTrouble is what is wrong with a container in Docker's state
// and of health, "restarting" or "unhealthy", or "" when nothing is.
func ContainerTrouble(state, health string) string {
	switch {
	case state == "restarting":
		return "restarting"
	case health == "unhealthy":
		return "unhealthy"
	}
	return ""
}

// underTenth reports part < 10 % of whole, in integers so that exactly
// 10 % is not under.
func underTenth(part, whole uint64) bool { return part*10 < whole }

// worseLevels rank the levels a Node's status gets worse through; grey,
// no information yet, isn't one.
var worseLevels = map[NodeLevel]int{NodeOK: 0, NodeWarn: 1, NodeDown: 2}

type NodeWatchDeps struct {
	Node          NodeReader
	Notifications *NotificationService
	// Hostname names the Node in its Notifications.
	Hostname string
	Log      *slog.Logger
}

// WatchNodeStatus checks the Node's status at once, then on each tick,
// until ctx ends, and records a Notification each time its level gets
// worse than at the check before, starting from ok.
func WatchNodeStatus(ctx context.Context, deps NodeWatchDeps, ticks <-chan time.Time) {
	last := NodeOK
	for {
		st := deps.Node.ReadNode(ctx).Status()
		if rank, ok := worseLevels[st.Level]; ok {
			if rank > worseLevels[last] {
				notifyNodeWorse(ctx, deps, st)
			}
			last = st.Level
		}
		select {
		case <-ticks:
		case <-ctx.Done():
			return
		}
	}
}

// notifyNodeWorse records the Notification of the Node's status st,
// worse than before.
func notifyNodeWorse(ctx context.Context, deps NodeWatchDeps, st NodeStatus) {
	what := "a warning"
	if st.Level == NodeDown {
		what = "a problem"
	}
	subject := domain.NotificationSubject{ID: "node", Name: deps.Hostname}
	message := deps.Hostname + " has " + what + ": " + strings.Join(st.Reasons, "; ")
	if err := deps.Notifications.Notify(ctx, domain.NotificationNodeStatusWorse, subject, message); err != nil {
		deps.Log.Error("notify of a worse node status", "err", err)
	}
}
