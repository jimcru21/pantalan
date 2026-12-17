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
// of it, a Node refresh all of them. The gate is first come, first
// served, so a build that arrives while a Node refresh waits waits behind
// it.
const allBuilds = math.MaxInt32

// refreshTimeout bounds one Node's refresh.
const refreshTimeout = 30 * time.Minute

// RunRefreshes runs a Node refresh of each added Node on each tick, and
// of the Build Node each time the Admin starts one (Refresh), until ctx
// ends. Each records when it ran, the version Docker then reports and,
// when it failed, why, and notifies no one.
func (s *NodeService) RunRefreshes(ctx context.Context, ticks <-chan time.Time, now func() time.Time, log *slog.Logger) {
	for {
		select {
		case <-ticks:
			s.refreshAll(ctx, now, log)
		case id := <-s.refreshes:
			s.refreshAndRecord(ctx, id, now, log)
		case <-ctx.Done():
			return
		}
	}
}

// refreshAll refreshes each added Node whose Node agent is connected,
// one Node at a time, but one already being refreshed. The first Node is
// never refreshed.
func (s *NodeService) refreshAll(ctx context.Context, now func() time.Time, log *slog.Logger) {
	nodes, err := s.nodes.ListNodes(ctx)
	if err != nil {
		log.Error("list the Nodes for their refresh", "err", err)
		return
	}
	for _, n := range nodes {
		if !n.Added() || n.State != domain.NodeReady || !s.Connected(n.ID) || !s.markRefreshing(n.ID) {
			continue
		}
		s.refreshAndRecord(ctx, n.ID, now, log)
		if ctx.Err() != nil {
			return
		}
	}
}

// Refresh starts a Node refresh of the Build Node id, which the Admin
// asked for, and returns before it runs. It is refused, saying why, for
// any other Node, one not ready, one whose Node agent isn't connected
// and one already being refreshed.
func (s *NodeService) Refresh(ctx context.Context, id string) error {
	n, err := s.nodes.GetNode(ctx, id)
	switch {
	case err != nil:
		return err
	case !n.Added() || n.Role != domain.NodeRoleBuild:
		return fmt.Errorf("%w: only the Build Node can be refreshed now; added App Nodes are refreshed once a day on their own", domain.ErrConflict)
	case n.State != domain.NodeReady:
		return fmt.Errorf("%w: %s isn't ready: its setup hasn't ended", domain.ErrConflict, n.Name)
	case !s.Connected(id):
		return fmt.Errorf("%w: %s can't be refreshed: %w", domain.ErrConflict, n.Name, ErrNotConnected)
	case !s.markRefreshing(id):
		return fmt.Errorf("%w: %s is already being refreshed", domain.ErrConflict, n.Name)
	}
	select {
	case s.refreshes <- id:
		return nil
	default: // shortcut: one refresh may wait at a time, as there is one Build Node
		s.doneRefreshing(id)
		return fmt.Errorf("%w: another Node refresh is waiting to run; try again once it has", domain.ErrConflict)
	}
}

// Refreshing says whether a Node refresh of Node id runs or waits to.
func (s *NodeService) Refreshing(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshing[id]
}

// markRefreshing marks Node id as being refreshed, unless it already is.
func (s *NodeService) markRefreshing(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshing[id] {
		return false
	}
	s.refreshing[id] = true
	return true
}

func (s *NodeService) doneRefreshing(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refreshing, id)
}

// refreshAndRecord refreshes Node id, marked as being refreshed, and
// records how it went.
func (s *NodeService) refreshAndRecord(ctx context.Context, id string, now func() time.Time, log *slog.Logger) {
	defer s.doneRefreshing(id)
	version, err := s.refresh(ctx, id)
	if ctx.Err() != nil {
		return
	}
	failure := ""
	if err != nil {
		failure = err.Error()
		log.Warn("a Node refresh failed", "node", id, "err", err)
	}
	if err := s.nodes.SetNodeRefresh(ctx, id, now(), version, failure); err != nil {
		log.Error("record a Node refresh", "node", id, "err", err)
	}
}

// refresh upgrades Docker's packages on Node id and, on the Build Node,
// then puts its pinned containers that run another image than their pin
// back on it, once its builds have ended, holding new ones until it has.
func (s *NodeService) refresh(ctx context.Context, id string) (string, error) {
	n, err := s.nodes.GetNode(ctx, id)
	if err != nil {
		return "", err
	}
	var version string
	err = s.holdingBuilds(ctx, id, func() error {
		link, err := s.link(id)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
		defer cancel()
		if version, err = link.Refresh(ctx); err != nil || n.Role != domain.NodeRoleBuild || s.pinned == nil {
			return err
		}
		if err := s.pinned.Replace(ctx); err != nil {
			return fmt.Errorf("bringing BuildKit and the registry to Pantalan's versions: %w", err)
		}
		return nil
	})
	return version, err
}

// toPins puts Node id's pinned containers that run another image than
// their pin back on it, having called replacing, once its builds have
// ended, holding new ones until it has.
func (s *NodeService) toPins(ctx context.Context, id string, replacing func()) error {
	stale, err := s.pinned.Stale(ctx)
	if err != nil || !stale {
		return err
	}
	replacing()
	return s.holdingBuilds(ctx, id, func() error {
		return s.pinned.Replace(ctx) // a no-op when another build's replaced them meanwhile
	})
}

// holdingBuilds runs f holding Node id's whole build gate: once its
// builds have ended, holding new ones until f has.
func (s *NodeService) holdingBuilds(ctx context.Context, id string, f func() error) error {
	builds := s.builds(id)
	if err := builds.Acquire(ctx, allBuilds); err != nil {
		return err
	}
	defer builds.Release(allBuilds)
	return f()
}

// startBuild takes a share of Node id's builds for one build, first
// waiting out a Node refresh or a replacement of its pinned containers,
// which it says in logs. done gives the share back.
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
