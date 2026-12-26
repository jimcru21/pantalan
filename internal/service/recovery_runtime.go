package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

// startRecoveryDatabase deliberately doesn't use relaunch: the latter may
// replace a labelled container and wipe the volume of a failed first start.
func (s *DatabaseService) startRecoveryDatabase(ctx context.Context, db domain.Database) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	node, docker, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return err
	}
	if _, err := docker.Runtime.ContainerStatus(ctx, databaseContainerName(db.ID)); !errors.Is(err, domain.ErrNotFound) {
		return recoveryBlocked("cannot confirm that the Database container is absent")
	}
	release, err := s.deps.Turns.DatabaseWork(node)
	if err != nil {
		return err
	}
	defer release()
	if err := s.prepareDatabaseStart(ctx, docker.Runtime, db); err != nil {
		return err
	}
	if err := ensureDatabaseNetworks(ctx, docker.Runtime, db.ProjectID); err != nil {
		return err
	}
	if _, err := s.record(ctx, db, domain.DatabaseStarting); err != nil {
		return err
	}
	if _, err := docker.Runtime.Start(ctx, DatabaseContainer(db)); err != nil {
		s.setState(context.WithoutCancel(ctx), db, domain.DatabaseFailed, "The recovery start did not complete; inspect the Database before retrying.")
		return fmt.Errorf("start recovered Database: %w", err)
	}
	// The Admin inspects the result and explicitly adopts the resulting ID.
	// Never retry a start that was interrupted with a container left behind.
	return nil
}

func (s *DatabaseService) adoptRecoveryDatabase(ctx context.Context, db domain.Database, id string) error {
	rt, err := s.runtimeOf(ctx, db)
	if err != nil {
		return err
	}
	code, _, err := rt.Exec(ctx, id, DatabaseHealthCheck(db))
	if err != nil || code != 0 {
		return recoveryBlocked("the observed Database did not pass its health check")
	}
	_, err = s.record(ctx, db, domain.DatabaseRunning)
	return err
}

// setRecoveryRoutes publishes only a freshly verified table, never saved
// upstreams. On an added Node this replaces the entire table and is only
// reached with explicit Node-specific approval.
func (s *Serving) setRecoveryRoutes(ctx context.Context, node string, routes map[string]domain.Deployment) error {
	n, err := s.deps.AppNodes.Reach(node)
	if err != nil {
		return err
	}
	apps, err := s.deps.Apps.ListApps(ctx)
	if err != nil {
		return err
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	for id, live := range s.routesOnLocked(node) {
		if _, ok := routes[id]; !ok && live.node == node {
			s.set(id, liveRoute{})
		}
	}
	for _, app := range apps {
		if dep, ok := routes[app.ID]; ok {
			s.set(app.ID, liveAt(dep))
			s.apps[app.ID] = app
		}
	}
	if domain.IsFirstNode(node) {
		s.handOver(ctx, node)
		return nil
	}
	return n.ServeDomains(ctx, s.table(ctx, node))
}

// routesOnLocked is used when replacing a verified table and does not advance
// the version of outstanding Docker reads. The caller holds changing.
func (s *Serving) routesOnLocked(node string) map[string]liveRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	routes := make(map[string]liveRoute)
	for id, live := range s.live {
		if live.node == node {
			routes[id] = live
		}
	}
	return routes
}
