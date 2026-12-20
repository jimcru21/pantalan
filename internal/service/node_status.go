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
	// NodeSettingUp is an added Node whose setup is running (violet).
	NodeSettingUp NodeLevel = "setting_up"
	// NodeUnreachable is an added Node whose Node agent isn't
	// connected: the worst.
	NodeUnreachable NodeLevel = "unreachable"
)

// NodeStatus is the Node's level and its reasons, one line each: what is
// wrong, or "Healthy".
type NodeStatus struct {
	Level         NodeLevel
	Reasons       []string
	ReasonDetails []NodeReason
}

type NodeReasonKind string

const (
	NodeReasonHostRead          NodeReasonKind = "host_read"
	NodeReasonDisk              NodeReasonKind = "disk"
	NodeReasonMemory            NodeReasonKind = "memory"
	NodeReasonDockerUnreachable NodeReasonKind = "docker_unreachable"
	NodeReasonContainer         NodeReasonKind = "container"
	NodeReasonDockerWarning     NodeReasonKind = "docker_warning"
)

// NodeReason carries the severity and identity of one actionable problem.
type NodeReason struct {
	Kind     NodeReasonKind
	Level    NodeLevel
	Message  string
	Resource string // filesystem path or container name
}

// NodeReading is the Node as its status is judged: the host's latest
// sample and Docker.
type NodeReading struct {
	// Sampled is false until the host has a sample; the host's fields
	// are then empty.
	Sampled bool
	// HostErr is why the latest host read failed: the sample is older.
	HostErr string
	// Disks are the filesystems the Node health panel shows.
	Disks                        []NodeDisk
	MemoryAvailable, MemoryTotal uint64
	// DockerErr is why Docker couldn't be read; the Docker fields are
	// then empty.
	DockerErr      string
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

// Status is the Node's status as r reads it: grey while waiting for the
// first host sample unless a read fails; amber when a displayed disk or
// memory runs under 10 % free, when the latest host read failed, when a
// container is unhealthy or restarting and for each warning Docker reports; red,
// first, when Docker is unreachable. The thresholds are fixed in v1.
func (r NodeReading) Status() NodeStatus {
	if !r.Sampled && r.HostErr == "" && r.DockerErr == "" {
		return NodeStatus{Level: NodeOff, Reasons: []string{"No Node information yet"}}
	}
	st := NodeStatus{Level: NodeOK}
	if r.DockerErr != "" {
		st.addReason(NodeDown, NodeReasonDockerUnreachable, "Docker unreachable: "+r.DockerErr, "")
	}
	if r.HostErr != "" {
		message := "Can't read the Node: "
		if r.Sampled {
			message = "Can't read the Node, so this is older data: "
		}
		st.addReason(NodeWarn, NodeReasonHostRead, message+r.HostErr, "")
	}
	for _, disk := range r.Disks {
		if underTenth(disk.Free, disk.Total) {
			st.addReason(NodeWarn, NodeReasonDisk, "Disk "+disk.Path+" has under 10% free", disk.Path)
		}
	}
	if underTenth(r.MemoryAvailable, r.MemoryTotal) {
		st.addReason(NodeWarn, NodeReasonMemory, "Memory has under 10% available", "")
	}
	for _, c := range r.Containers {
		if trouble := ContainerTrouble(c.State, c.Health); trouble != "" {
			st.addReason(NodeWarn, NodeReasonContainer, "Container "+c.Name+" is "+trouble, c.Name)
		}
	}
	for _, w := range r.DockerWarnings {
		st.addReason(NodeWarn, NodeReasonDockerWarning, "Docker: "+w, "")
	}
	if len(st.Reasons) == 0 {
		st.Reasons = []string{"Healthy"}
	}
	return st
}

func (s *NodeStatus) addReason(level NodeLevel, kind NodeReasonKind, message, resource string) {
	if s.Level != NodeDown {
		s.Level = level
	}
	s.Reasons = append(s.Reasons, message)
	s.ReasonDetails = append(s.ReasonDetails, NodeReason{Kind: kind, Level: level, Message: message, Resource: resource})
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
var worseLevels = map[NodeLevel]int{NodeOK: 0, NodeWarn: 1, NodeDown: 2, NodeUnreachable: 3}

type NodeWatchDeps struct {
	Node NodeReader
	// Nodes has the added Nodes, read through their Node agents.
	Nodes         *NodeService
	Notifications *NotificationService
	Log           *slog.Logger
	Now           func() time.Time
}

// nodeReconnectGrace is how long an added Node's Node agent has to
// connect again, after Pantalan or the Node agent restarted, before the
// Node counts as can't be reached.
const nodeReconnectGrace = 2 * time.Minute

// WatchNodeStatus checks every Node's status at once, then on each
// tick, until ctx ends. It records a Notification each time a Node's
// level gets worse than at the check before, starting from ok. An added
// Node counts as can't be reached only once it has been for
// nodeReconnectGrace, and notifies again while it stays so, at most
// once an hour for each level.
func WatchNodeStatus(ctx context.Context, deps NodeWatchDeps, ticks <-chan time.Time) {
	last := NodeOK
	added := map[string]addedNodeCheck{}
	for {
		st := deps.Node.ReadNode(ctx).Status()
		if rank, ok := worseLevels[st.Level]; ok {
			if rank > worseLevels[last] {
				notifyFirstNodeWorse(ctx, deps, st)
			}
			last = st.Level
		}
		added = checkAddedNodes(ctx, deps, added)
		select {
		case <-ticks:
		case <-ctx.Done():
			return
		}
	}
}

// addedNodeCheck is what the checks before saw of an added Node: its
// level, and since when it can't be reached (zero while it can).
type addedNodeCheck struct {
	level            NodeLevel
	unreachableSince time.Time
}

// checkAddedNodes checks each added Node against what the check before
// saw of it, before, and returns what this one saw.
func checkAddedNodes(ctx context.Context, deps NodeWatchDeps, before map[string]addedNodeCheck) map[string]addedNodeCheck {
	nodes, err := deps.Nodes.List(ctx)
	if err != nil {
		deps.Log.Error("list the nodes to check their status", "err", err)
		return before
	}
	now := deps.Now()
	seen := map[string]addedNodeCheck{}
	for _, n := range nodes {
		if !n.Added() {
			continue
		}
		st, _ := deps.Nodes.Status(ctx, n)
		was := before[n.ID] // ok before its first check
		rank, ok := worseLevels[st.Level]
		if !ok {
			seen[n.ID] = was // grey: no information, or still being set up
			continue
		}
		if st.Level == NodeUnreachable {
			if was.unreachableSince.IsZero() {
				was.unreachableSince = now
			}
			if now.Sub(was.unreachableSince) < nodeReconnectGrace {
				seen[n.ID] = was // its Node agent may be connecting again
				continue
			}
		}
		// Only can't be reached, a Node switched off, is worth repeating.
		if rank > worseLevels[was.level] || st.Level == NodeUnreachable {
			notifyNodeWorse(ctx, deps, domain.NotificationSubject{ID: n.ID, Name: n.Name}, st)
		}
		seen[n.ID] = addedNodeCheck{level: st.Level}
		if st.Level == NodeUnreachable {
			seen[n.ID] = addedNodeCheck{level: st.Level, unreachableSince: was.unreachableSince}
		}
	}
	return seen
}

// notifyFirstNodeWorse records the Notification of the first Node's
// status st, worse than before, under the name it has now.
func notifyFirstNodeWorse(ctx context.Context, deps NodeWatchDeps, st NodeStatus) {
	n, err := deps.Nodes.Get(ctx, domain.FirstNodeID)
	if err != nil {
		deps.Log.Error("read the Node's name to notify of its status", "err", err)
		return
	}
	notifyNodeWorse(ctx, deps, domain.NotificationSubject{ID: n.ID, Name: n.Name}, st)
}

// notifyNodeWorse records the Notification of the Node subject's status
// st, worse than before: the first Node's each time, an added Node's at
// most once an hour for each level.
func notifyNodeWorse(ctx context.Context, deps NodeWatchDeps, subject domain.NotificationSubject, st NodeStatus) {
	var message string
	switch st.Level {
	case NodeUnreachable:
		message = subject.Name + " can't be reached: "
	case NodeDown:
		message = subject.Name + " has a problem: "
	default:
		message = subject.Name + " has a warning: "
	}
	message += strings.Join(st.Reasons, "; ")
	var err error
	if subject.ID == domain.FirstNodeID {
		err = deps.Notifications.Notify(ctx, domain.NotificationNodeStatusWorse, subject, message)
	} else {
		err = deps.Notifications.NotifyFailure(ctx, domain.NotificationNodeStatusWorse, subject, string(st.Level), message)
	}
	if err != nil {
		deps.Log.Error("notify of a worse node status", "node", subject.ID, "err", err)
	}
}
