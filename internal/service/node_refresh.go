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

// wholeGate is the weight of a Node's gate: a build on the Build Node, or
// a Deployment or Database work that uses an added App Node's Docker,
// takes one share of it, a Node refresh all of them. The gate is first
// come, first served, so a build or Deployment that arrives while a Node
// refresh waits waits behind it, and Database work is refused (tryShare).
const wholeGate = math.MaxInt32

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
// back on it, holding the Node's whole gate.
func (s *NodeService) refresh(ctx context.Context, id string) (string, error) {
	n, err := s.nodes.GetNode(ctx, id)
	if err != nil {
		return "", err
	}
	var version string
	err = s.holdingGate(ctx, id, func() error {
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
	return s.holdingGate(ctx, id, func() error {
		return s.pinned.Replace(ctx) // a no-op when another build's replaced them meanwhile
	})
}

// holdingGate runs f holding Node id's whole gate: once the builds,
// Deployments and Database work holding a share have ended, holding or
// refusing new ones until f has.
func (s *NodeService) holdingGate(ctx context.Context, id string, f func() error) error {
	gate := s.gate(id)
	if err := gate.Acquire(ctx, wholeGate); err != nil {
		return err
	}
	defer gate.Release(wholeGate)
	return f()
}

// takeShare takes a share of the gate of Node id, what, for one build or
// Deployment, first waiting out a Node refresh or a replacement of its
// pinned containers, which it says in logs. done gives the share back.
func (s *NodeService) takeShare(ctx context.Context, id, what string, logs io.Writer) (done func(), err error) {
	gate := s.gate(id)
	if !gate.TryAcquire(1) {
		fmt.Fprintf(logs, "==> waiting for %s to be brought up to date\n", what)
		if err := gate.Acquire(ctx, 1); err != nil {
			return nil, err
		}
	}
	return func() { gate.Release(1) }, nil
}

// errNodeRefreshing refuses Database work on an added App Node while a Node
// refresh of it runs or waits to; tryShare says which Node.
var errNodeRefreshing = fmt.Errorf("%w: a Node refresh is under way", domain.ErrConflict)

// tryShare takes a share of the gate of App Node n for Database work, as
// takeShare does for a Deployment, but never waits: it returns
// errNodeRefreshing while a Node refresh of n runs or waits to. The Node
// Pantalan is installed on is never refreshed, so it has no shares.
func (s *NodeService) tryShare(n domain.Node) (done func(), err error) {
	if !n.Added() {
		return func() {}, nil
	}
	gate := s.gate(n.ID)
	if !gate.TryAcquire(1) {
		return nil, fmt.Errorf("%w: Docker on the App Node %s is being brought up to date; try again once that has ended", errNodeRefreshing, n.Name)
	}
	return func() { gate.Release(1) }, nil
}

// gate is Node id's gate; see wholeGate.
func (s *NodeService) gate(id string) *semaphore.Weighted {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[id]
	if !ok {
		g = semaphore.NewWeighted(wholeGate)
		s.gates[id] = g
	}
	return g
}
