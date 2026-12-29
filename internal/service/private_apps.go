package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// PrivateRelay is one TCP endpoint on a Project bridge. It has no published
// port. Only the Project, workload ID and port are sent back to Pantalan.
type PrivateRelay struct {
	Project, Endpoint, Alias string
	Port                     int
	CheckEndpoint            bool
}

type PrivateAppStore interface {
	ListApps(context.Context) ([]domain.App, error)
	GetApp(context.Context, string) (domain.App, error)
	ListDatabases(context.Context) ([]domain.Database, error)
	GetDatabase(context.Context, string) (domain.Database, error)
	LiveDeployments(context.Context) ([]domain.Deployment, error)
	LiveDeployment(context.Context, string) (domain.Deployment, error)
	AppNodeInProject(ctx context.Context, node, project string) (bool, error)
}

// PrivateApps keeps Docker DNS for remote workloads on participating Nodes. Local
// endpoints are left to Docker, even while the Dashboard or a Node agent is down.
type PrivateApps struct {
	store PrivateAppStore
	nodes *AppNodes
	log   *slog.Logger

	// Changing Project must not leave a stream open or permit a new one to
	// connect to the App's old loopback address while Docker moves it.
	members sync.Map // App ID -> *privateMembership
}

func NewPrivateApps(store PrivateAppStore, nodes *AppNodes, log *slog.Logger) *PrivateApps {
	return &PrivateApps{store: store, nodes: nodes, log: log}
}

// Run reconciles from persisted assignments and live Deployments, including
// when a Node comes back. An unreachable Node cannot hold up the others.
func (p *PrivateApps) Run(ctx context.Context) {
	ticks := time.NewTicker(5 * time.Second)
	defer ticks.Stop()
	for {
		nodes, err := p.nodes.nodes.List(ctx)
		if err != nil && ctx.Err() == nil {
			p.log.Warn("list App Nodes for private connectivity", "err", err)
		}
		var group sync.WaitGroup
		for _, n := range nodes {
			if !p.nodes.nodes.CanPlaceApp(n) {
				continue
			}
			group.Go(func() {
				call, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				if err := p.prepare(call, n.ID, "", false); err != nil && ctx.Err() == nil {
					p.log.Warn("reconcile private endpoints", "node", n.Name, "err", err)
				}
			})
		}
		group.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
	}
}

// Prepare installs local relays and checks reachable peers before placing a
// workload or changing an App's Project. Only the local Project is reconciled.
func (p *PrivateApps) Prepare(ctx context.Context, node, project string) error {
	if p == nil {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return p.prepare(call, cmp.Or(node, domain.FirstNodeID), project, true)
}

func (p *PrivateApps) refresh(ctx context.Context, node, project string) error {
	if p == nil {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return p.prepare(call, node, project, false)
}

func (p *PrivateApps) prepare(ctx context.Context, node, project string, verify bool) error {
	unlock := p.nodes.lockPrivateBridges(node)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	member := false
	if verify {
		var err error
		member, err = p.store.AppNodeInProject(ctx, node, project)
		if err != nil {
			return err
		}
	}
	want, err := p.relays(ctx, node, project, verify, member)
	if err != nil {
		return err
	}
	_, docker, err := p.nodes.Docker(ctx, node)
	if err != nil {
		return err
	}
	if err := docker.SyncPrivateRelays(ctx, project, want); err != nil {
		return fmt.Errorf("set up private connectivity on App Node %s: %w", node, err)
	}
	return nil
}

func (p *PrivateApps) relays(ctx context.Context, node, project string, verify, member bool) ([]PrivateRelay, error) {
	apps, err := p.store.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	dbs, err := p.store.ListDatabases(ctx)
	if err != nil {
		return nil, err
	}
	live, err := p.store.LiveDeployments(ctx)
	if err != nil {
		return nil, err
	}
	byApp := make(map[string]domain.Deployment, len(live))
	for _, dep := range live {
		byApp[dep.AppID] = dep
	}
	local := map[string]bool{}
	if project != "" {
		local[project] = true
	}
	for _, app := range apps {
		if app.PendingNodeID == node || cmp.Or(app.NodeID, domain.FirstNodeID) == node || (byApp[app.ID].ID != "" && cmp.Or(byApp[app.ID].NodeID, domain.FirstNodeID) == node) {
			local[app.ProjectID] = true
		}
	}
	for _, db := range dbs {
		if db.NodeID == node {
			local[db.ProjectID] = true
		}
	}
	check := func(project, target, container, name string, port int, running bool) (bool, error) {
		if !verify || !running {
			return false, nil
		}
		if !domain.IsFirstNode(target) {
			done, err := p.nodes.nodes.LinkDone(target)
			if err != nil {
				return false, nil
			}
			select {
			case <-done:
				return false, nil
			default:
			}
		}
		if member {
			return true, nil
		}
		err := p.tryPeer(ctx, project, target, container, name, port)
		if errors.Is(err, ErrNotConnected) {
			return false, nil
		}
		return false, err
	}
	var relays []PrivateRelay
	for _, app := range apps {
		if (project != "" && project != app.ProjectID) || !local[app.ProjectID] {
			continue
		}
		target, port := app.NodeID, app.Port
		dep, live := byApp[app.ID]
		if live {
			target, port = dep.NodeID, dep.Port
		}
		if cmp.Or(target, domain.FirstNodeID) != node && port != 0 {
			probe, err := check(app.ProjectID, target, dep.ContainerID, app.Name, port, live && app.RunState != domain.AppStopped)
			if err != nil {
				return nil, err
			}
			relays = append(relays, PrivateRelay{app.ProjectID, app.ID, domain.InternalName(app.Name), port, probe})
		}
	}
	for _, db := range dbs {
		if (project == "" || project == db.ProjectID) && local[db.ProjectID] && db.NodeID != node {
			port := engineOf(db.Engine).port
			probe, err := check(db.ProjectID, db.NodeID, databaseContainerName(db.ID), db.Name, port, db.State == domain.DatabaseRunning)
			if err != nil {
				return nil, err
			}
			relays = append(relays, PrivateRelay{db.ProjectID, db.ID, domain.InternalName(db.Name), port, probe})
		}
	}
	slices.SortFunc(relays, func(a, b PrivateRelay) int { return cmp.Compare(a.Endpoint, b.Endpoint) })
	return relays, nil
}

// Before membership changes, test the target bridge separately; the
// source helper must not be allowed to dial the workload yet.
func (p *PrivateApps) tryPeer(ctx context.Context, project, node, container, name string, port int) error {
	conn, err := p.nodes.streamProject(ctx, project, node, container, port)
	if err != nil {
		return fmt.Errorf("verify the private path to %s: %w", name, err)
	}
	return conn.Close()
}

// Dial resolves a relay request to the current live endpoint, not to an
// address supplied by the caller, a Domain, or a stale Deployment.
func (p *PrivateApps) Dial(ctx context.Context, source, project, endpoint string, port int) (io.ReadWriteCloser, error) {
	initial, err := p.store.GetApp(ctx, endpoint)
	if errors.Is(err, domain.ErrNotFound) {
		db, err := p.store.GetDatabase(ctx, endpoint)
		if err != nil || db.ProjectID != project || db.State != domain.DatabaseRunning ||
			db.NodeID == source || engineOf(db.Engine).port != port {
			return nil, domain.ErrNotFound
		}
		stream, err := p.dial(ctx, source, project, db.NodeID, databaseContainerName(db.ID), port)
		if err != nil {
			return nil, err
		}
		return stream, nil
	}
	if err != nil || initial.ProjectID != project {
		return nil, domain.ErrNotFound
	}
	m := p.membership(endpoint)
	m.mu.Lock()
	defer m.mu.Unlock()
	app, err := p.store.GetApp(ctx, endpoint)
	if err != nil || app.ProjectID != project {
		return nil, domain.ErrNotFound
	}
	dep, err := p.store.LiveDeployment(ctx, endpoint)
	if err != nil || dep.Port != port || cmp.Or(dep.NodeID, domain.FirstNodeID) == source || app.RunState == domain.AppStopped {
		return nil, domain.ErrNotFound
	}
	stream, err := p.dial(ctx, source, project, dep.NodeID, dep.ContainerID, port)
	if err != nil {
		return nil, err
	}
	stream.member = m
	m.streams[stream] = struct{}{}
	return stream, nil
}

func (p *PrivateApps) dial(ctx context.Context, source, project, node, container string, port int) (*privateStream, error) {
	member, err := p.store.AppNodeInProject(ctx, source, project)
	if err != nil || !member {
		return nil, domain.ErrNotFound
	}
	if _, err := p.nodes.Reach(source); err != nil {
		return nil, err
	}
	conn, err := p.nodes.streamProject(ctx, project, node, container, port)
	if err != nil {
		return nil, err
	}
	return &privateStream{ReadWriteCloser: conn}, nil
}

type privateMembership struct {
	mu      sync.Mutex
	streams map[*privateStream]struct{}
}

func (p *PrivateApps) membership(id string) *privateMembership {
	if m, ok := p.members.Load(id); ok {
		return m.(*privateMembership)
	}
	m, _ := p.members.LoadOrStore(id, &privateMembership{streams: make(map[*privateStream]struct{})})
	return m.(*privateMembership)
}

// ChangeMembership blocks new relay dials during the bridge change and
// disconnects those that were authorized under the old membership.
func (p *PrivateApps) ChangeMembership(id string, change func() error) error {
	if p == nil {
		return change()
	}
	m := p.membership(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	for stream := range m.streams {
		_ = stream.ReadWriteCloser.Close()
	}
	return change()
}

type privateStream struct {
	io.ReadWriteCloser
	member *privateMembership
}

func (s *privateStream) CloseWrite() error {
	return s.ReadWriteCloser.(interface{ CloseWrite() error }).CloseWrite()
}

func (s *privateStream) Close() error {
	err := s.ReadWriteCloser.Close()
	if s.member != nil {
		s.member.mu.Lock()
		delete(s.member.streams, s)
		s.member.mu.Unlock()
	}
	return err
}
