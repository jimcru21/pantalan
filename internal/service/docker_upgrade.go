package service

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/pantalan/pantalan/internal/domain"
)

// allBuilds is the weight of a Node's build gate: a build takes one share
// of it, Docker's upgrade all of them. The gate is first come, first
// served, so a build that arrives while an upgrade waits waits behind it.
const allBuilds = math.MaxInt32

// dockerUpgradeTimeout bounds one Node's upgrade of Docker's packages.
const dockerUpgradeTimeout = 30 * time.Minute

// UpgradeDocker upgrades Docker's packages on each added Node whose Node
// agent is connected, one Node at a time, and records when each ran, the
// version Docker then reports and, when it failed, why. Each waits until
// the builds running on its Node have ended, and holds new ones until it
// has ended. It notifies no one. The first Node's Docker is never
// upgraded.
func (s *NodeService) UpgradeDocker(ctx context.Context, now func() time.Time, log *slog.Logger) {
	nodes, err := s.nodes.ListNodes(ctx)
	if err != nil {
		log.Error("list the Nodes for Docker's upgrade", "err", err)
		return
	}
	for _, n := range nodes {
		if !n.Added() || n.State != domain.NodeReady || !s.Connected(n.ID) {
			continue
		}
		version, err := s.upgradeDocker(ctx, n.ID)
		if ctx.Err() != nil {
			return
		}
		failure := ""
		if err != nil {
			failure = err.Error()
			log.Warn("Docker's upgrade failed", "node", n.Name, "err", err)
		}
		if err := s.nodes.SetNodeDockerUpgrade(ctx, n.ID, now(), version, failure); err != nil {
			log.Error("record Docker's upgrade", "node", n.Name, "err", err)
		}
	}
}

// upgradeDocker upgrades Docker's packages on Node id once its builds
// have ended, holding new ones until it has.
func (s *NodeService) upgradeDocker(ctx context.Context, id string) (string, error) {
	builds := s.builds(id)
	if err := builds.Acquire(ctx, allBuilds); err != nil {
		return "", err
	}
	defer builds.Release(allBuilds)
	link, err := s.link(id)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, dockerUpgradeTimeout)
	defer cancel()
	return link.UpgradeDocker(ctx)
}

// toPins puts Node id's pinned containers that run another image than
// their pin back on it, having called replacing, once its builds have
// ended, holding new ones until it has.
func (s *NodeService) toPins(ctx context.Context, id string, pinned PinnedContainers, replacing func()) error {
	stale, err := pinned.Stale(ctx)
	if err != nil || !stale {
		return err
	}
	replacing()
	builds := s.builds(id)
	if err := builds.Acquire(ctx, allBuilds); err != nil {
		return err
	}
	defer builds.Release(allBuilds)
	return pinned.Replace(ctx) // a no-op when another build's replaced them meanwhile
}

// startBuild takes a share of Node id's builds for one build, first
// waiting out an upgrade of its Docker or a replacement of its pinned
// containers, which it says in logs. done gives
// the share back.
func (s *NodeService) startBuild(ctx context.Context, id string, logs io.Writer) (done func(), err error) {
	builds := s.builds(id)
	if !builds.TryAcquire(1) {
		fmt.Fprintln(logs, "==> waiting for the Build Node to be brought up to date")
		if err := builds.Acquire(ctx, 1); err != nil {
			return nil, err
		}
	}
	return func() { builds.Release(1) }, nil
}

// builds is Node id's build gate.
func (s *NodeService) builds(id string) *semaphore.Weighted {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[id]
	if !ok {
		g = semaphore.NewWeighted(allBuilds)
		s.gates[id] = g
	}
	return g
}
