package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// PrivateRelay is one TCP endpoint on a Project bridge. It has no published
// port. Only the Project, workload ID and port are sent back to Pantalan.
type PrivateRelay struct {
	Project, Endpoint, Alias string
	Port                     int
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
	local sync.Map // Node ID -> *privateRelayState

	// Changing Project must not leave a stream open or permit a new one to
	// connect to the App's old loopback address while Docker moves it.
	members sync.Map // App ID -> *privateMembership
}

type privateRelayState struct {
	mu      sync.Mutex
	applied []PrivateRelay
	known   bool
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
				if err := p.prepare(call, n.ID, ""); err != nil && ctx.Err() == nil {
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

// Prepare makes private peers available before placing a workload or changing
// an App's Project. Only the local Project is reconciled.
func (p *PrivateApps) Prepare(ctx context.Context, node, project string) error {
	if p == nil {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return p.prepare(call, cmp.Or(node, domain.FirstNodeID), project)
}

func (p *PrivateApps) prepare(ctx context.Context, node, project string) error {
	state, ok := p.local.Load(node)
	if !ok {
		state, _ = p.local.LoadOrStore(node, new(privateRelayState))
	}
	s := state.(*privateRelayState)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	want, err := p.relays(ctx, node, project)
	if err != nil {
		return err
	}
	if project == "" && s.known && slices.Equal(s.applied, want) {
		return nil
	}
	_, docker, err := p.nodes.Docker(ctx, node)
	if err != nil {
		return err
	}
	if err := docker.SyncPrivateRelays(ctx, project, want); err != nil {
		s.known = false
		return fmt.Errorf("set up private connectivity on App Node %s: %w", node, err)
	}
	s.known, s.applied = project == "", want
	return nil
}

func (p *PrivateApps) relays(ctx context.Context, node, project string) ([]PrivateRelay, error) {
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
	var relays []PrivateRelay
	for _, app := range apps {
		if (project != "" && project != app.ProjectID) || !local[app.ProjectID] {
			continue
		}
		target, port := app.NodeID, app.Port
		if dep, ok := byApp[app.ID]; ok {
			target, port = dep.NodeID, dep.Port
		}
		if cmp.Or(target, domain.FirstNodeID) != node && port != 0 {
			relays = append(relays, PrivateRelay{app.ProjectID, app.ID, domain.InternalName(app.Name), port})
		}
	}
	for _, db := range dbs {
		if (project == "" || project == db.ProjectID) && local[db.ProjectID] && db.NodeID != node {
			relays = append(relays, PrivateRelay{db.ProjectID, db.ID, domain.InternalName(db.Name), engineOf(db.Engine).port})
		}
	}
	slices.SortFunc(relays, func(a, b PrivateRelay) int { return cmp.Compare(a.Endpoint, b.Endpoint) })
	return relays, nil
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
	return streamPrivateProject(ctx, p.nodes, project, node, container, port)
}

func streamPrivateProject(ctx context.Context, nodes *AppNodes, project, node, container string, port int) (*privateStream, error) {
	target, err := nodes.Reach(node)
	if err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(2*nodeReadTimeout, cancel)
	conn, err := target.StreamProject(dialCtx, project, container, port)
	timer.Stop()
	if err != nil {
		cancel()
		return nil, err
	}
	return &privateStream{ReadWriteCloser: conn, cancel: cancel}, nil
}

// ProjectBridge finds a running container's own address on a Project bridge.
type ProjectBridge interface {
	ProjectAddress(ctx context.Context, container, network string) (device string, ip netip.Addr, err error)
}

// DialProjectBridge cannot reuse a published port or leave the Project's
// bridge even if the container or bridge goes away during the dial.
func DialProjectBridge(ctx context.Context, bridge ProjectBridge, project, container string, port int) (io.ReadWriteCloser, error) {
	if port < 1 || port > 65535 {
		return nil, domain.ErrNotFound
	}
	device, ip, err := bridge.ProjectAddress(ctx, container, networkName(project))
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: nodeReadTimeout, Control: func(_, _ string, raw syscall.RawConn) error {
		var bind error
		if err := raw.Control(func(fd uintptr) {
			bind = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
		}); err != nil {
			return err
		}
		return bind
	}}
	return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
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
		stream.cancel()
		_ = stream.ReadWriteCloser.Close()
	}
	return change()
}

type privateStream struct {
	io.ReadWriteCloser
	member *privateMembership
	cancel context.CancelFunc
}

func (s *privateStream) CloseWrite() error {
	return s.ReadWriteCloser.(interface{ CloseWrite() error }).CloseWrite()
}

func (s *privateStream) Close() error {
	s.cancel()
	err := s.ReadWriteCloser.Close()
	if s.member != nil {
		s.member.mu.Lock()
		delete(s.member.streams, s)
		s.member.mu.Unlock()
	}
	return err
}
