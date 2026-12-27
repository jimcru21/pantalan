package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var errNodeMovePending = fmt.Errorf("%w: wait for the App Node move to finish", domain.ErrConflict)

// MoveApp assigns an undeployed App directly, or queues its live revision on
// the destination. A queued move owns the placement until it ends.
func (d *Deployer) MoveApp(ctx context.Context, appID, node string) (queued bool, err error) {
	d.starting.Lock()
	defer d.starting.Unlock()
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return false, err
	}
	d.volumes.Lock()
	defer d.volumes.Unlock()

	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return false, err
	}
	if node == "" {
		return false, domain.InvalidField("node_id", "choose a destination App Node")
	}
	if _, err := d.deps.Nodes.SelectAppNode(ctx, node); err != nil {
		return false, err
	}
	if slices.Contains(app.FencedVolumeNodes, node) {
		return false, ErrVolumeSourceFenced
	}
	if node == cmp.Or(app.NodeID, domain.FirstNodeID) {
		return false, domain.InvalidField("node_id", "the App is already assigned to this Node")
	}
	if len(app.Volumes) != 0 {
		return false, domain.ConflictingField("node_id", "an App with Volumes cannot move to another Node")
	}
	if err := d.notInFlight(ctx, app); err != nil {
		return false, err
	}
	live, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	switch {
	case err == nil:
		_, err := d.again(ctx, live, node, app.HealthCheck())
		return err == nil, err
	case !errors.Is(err, domain.ErrNotFound):
		return false, err
	}

	rt, err := d.runtimeOn(ctx, node)
	if err == nil {
		_, err = d.ensureNetwork(ctx, rt, app.ProjectID)
	}
	if err == nil {
		err = d.deps.Private.Prepare(ctx, node, app.ProjectID)
	}
	if err != nil {
		return false, domain.ConflictingField("node_id", fmt.Sprintf("prepare the Project's private connectivity: %v", err))
	}
	return false, d.deps.Serving.ChangeAssignment(ctx, app, node)
}

func (d *Deployer) cutOverMove(ctx context.Context, rt Runtime, app domain.App, dep *domain.Deployment, previous domain.Deployment) ([]string, domain.App, error) {
	d.cutoverMoves.Store(app.ID, struct{}{})
	defer d.cutoverMoves.Delete(app.ID)
	before := cmp.Or(previous.NodeID, domain.FirstNodeID)
	release := d.deps.Nodes.keepMoveSource(before)
	defer release()
	serving := d.deps.Serving
	// A Start or Stop may still act on the old live revision during the build,
	// but not between reading its state and making the candidate live.
	d.starting.Lock()
	updated, origins, err := serving.publishMove(ctx, app.ID, dep.NodeID, func(ctx context.Context, dest AppNode, current domain.App) error {
		if current.RunState == domain.AppStopped {
			if err := rt.Stop(ctx, dep.ContainerID); err != nil {
				return fmt.Errorf("keep the moved App stopped: %w", err)
			}
		}
		live := *dep
		finished := d.now().UTC()
		live.Status, live.FinishedAt = domain.DeploymentLive, &finished
		hosts := make([]string, 0, len(current.Domains))
		for _, dom := range current.Domains {
			if before != live.NodeID && dom.Enabled && !dom.ManualDNSRecord && serving.dns.manages(dom.Hostname) {
				hosts = append(hosts, dom.Hostname)
			}
		}
		// If routing to the candidate fails, neither assignment nor live
		// Deployment changes. The old proxy table stays in service.
		table := serving.table(ctx, live.NodeID)
		table = slices.DeleteFunc(table, func(entry NodeDomain) bool { return entry.AppID == app.ID })
		table = appendAppDomains(table, current, liveAt(live))
		var err error
		if current.IPBans {
			// Resume detection on the source if it is still serving, including on rollback.
			defer serving.handOver(context.WithoutCancel(ctx), before)
			err = serving.prepareAppBanMove(ctx, current, before, live.NodeID, dest, table)
		} else {
			err = dest.ServeDomains(ctx, table)
		}
		if err != nil {
			serving.handOver(context.WithoutCancel(ctx), live.NodeID)
			return fmt.Errorf("route the App on the destination: %w", err)
		}
		if err := d.deps.Deployments.CommitAppMove(context.WithoutCancel(ctx), live, previous.ID, hosts); err != nil {
			serving.handOver(context.WithoutCancel(ctx), live.NodeID)
			return fmt.Errorf("commit the App Node move: %w", err)
		}
		*dep = live
		retirement := &moveRetirement{previous: previous, hosts: hosts}
		if source, ok := serving.route(app.ID); ok && source.deploymentID == previous.ID {
			retirement.previous.Upstream = source.upstream
			retirement.update = source.update
		}
		serving.retiring[app.ID] = retirement
		serving.set(app.ID, liveAt(live))
		return nil
	})
	d.starting.Unlock()
	if err != nil {
		return nil, app, err
	}
	ctx = context.WithoutCancel(ctx)
	d.finishMove(ctx, updated.ID, origins)
	var hostnames []string
	for _, dom := range updated.Domains {
		if updated.RunState != domain.AppStopped && dom.Enabled && dom.Serves() {
			hostnames = append(hostnames, dom.Hostname)
		}
	}
	return hostnames, updated, nil
}

// publishMove keeps Domain edits from racing destination preparation. The
// previous route and Certificate still serve while Origin CA signs.
func (s *Serving) publishMove(ctx context.Context, appID, node string, publish func(context.Context, AppNode, domain.App) error) (domain.App, map[string]time.Time, error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	app, err := s.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return app, nil, err
	}
	dest, err := s.deps.AppNodes.Reach(node)
	if err != nil {
		return app, nil, err
	}
	var origins map[string]time.Time
	for _, dom := range app.Domains {
		if !waitsForCertificate(dom) {
			continue
		}
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		expires, err := s.certs.prepareOrigin(call, dest, dom.Hostname)
		cancel()
		if err != nil {
			return app, nil, fmt.Errorf("prepare the Cloudflare Origin CA Certificate for %s on the destination: %w", dom.Hostname, err)
		}
		if origins == nil {
			origins = make(map[string]time.Time)
		}
		origins[dom.Hostname] = expires
	}
	before := s.Node(ctx, app)
	if err := publish(ctx, dest, app); err != nil {
		return app, nil, err
	}
	app.NodeID, app.PendingNodeID = node, ""
	ctx = context.WithoutCancel(ctx) // The cutover is committed.
	s.readApps(ctx, app)
	_ = s.syncHTTPAccessApps(ctx, before, s.deps.AppNodes.adapter(before))
	_ = s.syncHTTPAccessApps(ctx, node, dest)
	for hostname, expires := range origins {
		s.certs.adoptOrigin(hostname, node, expires)
	}
	return app, origins, nil
}

type moveRetirement struct {
	previous domain.Deployment
	update   upstreamUpdate
	hosts    []string // still need the old proxy
	ready    bool     // the destination has its canonical Internal name
}

func (d *Deployer) finishMove(ctx context.Context, id string, origins map[string]time.Time) {
	s := d.deps.Serving
	d.starting.Lock()
	s.changing.Lock()
	unlock := func() {
		s.changing.Unlock()
		d.starting.Unlock()
	}
	r := s.retiring[id]
	if r == nil {
		unlock()
		return
	}
	if r.ready {
		s.removeMoveSource(ctx, id, r)
		unlock()
		return
	}
	app, err := d.deps.Apps.GetApp(ctx, id)
	if err != nil {
		unlock()
		d.deps.Log.Warn("read the moved App", "app", id, "err", err)
		return
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, id)
	if err == nil {
		err = d.moveAliases(ctx, app, dep, r)
	}
	if err != nil {
		unlock()
		d.deps.Log.Warn("finish App Node move", "app", id, "err", err)
		return
	}
	r.ready = true
	before := liveAt(r.previous).node
	s.handOver(ctx, dep.NodeID)
	s.handOver(ctx, before)
	s.removeMoveSource(ctx, id, r)
	for _, dom := range app.Domains {
		s.certs.Track(ctx, app, dom)
	}
	unlock()

	if before != dep.NodeID {
		if err := d.deps.Private.refresh(ctx, before, app.ProjectID); err != nil {
			d.deps.Log.Warn("refresh private endpoints on the source App Node", "app", id, "err", err)
		}
	}
	s.dns.Switch(ctx, app.Domains)
	for _, dom := range app.Domains {
		if !waitsForCertificate(dom) {
			continue
		}
		if s.certs.servesOn(dep.NodeID, dom.Hostname) {
			s.dns.SwitchDomain(ctx, dom.Hostname)
		}
		if _, prepared := origins[dom.Hostname]; prepared && !s.holdsDomain(id, dom.Hostname) {
			s.certs.revokeOn(ctx, before, dom.Hostname)
		}
	}
}

func (d *Deployer) moveAliases(ctx context.Context, app domain.App, dep domain.Deployment, r *moveRetirement) error {
	// The candidate keeps its temporary alias until the proxy accepted it
	// and the transaction committed. Remove the destination relay first.
	if err := d.deps.Private.refresh(ctx, dep.NodeID, app.ProjectID); err != nil {
		return err
	}
	rt, err := d.runtimeOn(ctx, dep.NodeID)
	if err != nil {
		return err
	}
	bridge := networkName(app.ProjectID)
	if err := rt.SetNetworkAlias(ctx, bridge, dep.ContainerID, domain.InternalName(app.Name)); err != nil {
		return err
	}
	if app.RunState != domain.AppStopped {
		upstream, err := rt.Upstream(ctx, dep.ContainerID, dep.Port)
		if err != nil {
			return err
		}
		if upstream != dep.Upstream {
			dep.Upstream = upstream
			if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
				return err
			}
		}
		d.deps.Serving.set(app.ID, liveAt(dep))
	}
	if len(r.hosts) > 0 && app.RunState != domain.AppStopped {
		old := &r.previous
		rt, err := d.runtimeOn(ctx, old.NodeID)
		if err != nil {
			return err
		}
		if err := rt.SetNetworkAlias(ctx, bridge, old.ContainerID, containerName(app.ID, old.ID)+"-retiring"); err != nil {
			return err
		}
		upstream, err := rt.Upstream(ctx, old.ContainerID, old.Port)
		if err != nil {
			return err
		}
		r.update.version = d.deps.Serving.nextRouteVersion()
		if old.Upstream != upstream {
			old.Upstream = upstream
			r.update.dirty = true
		}
	}
	return nil
}

func (s *Serving) hasRetirement(id string) bool {
	s.changing.Lock()
	defer s.changing.Unlock()
	return s.retiring[id] != nil
}

func (s *Serving) holdsDomain(id, hostname string) bool {
	s.changing.Lock()
	defer s.changing.Unlock()
	r := s.retiring[id]
	return r != nil && slices.Contains(r.hosts, hostname)
}

// dnsSettled releases only the Domain whose record is no longer ours to
// switch or already points to the destination.
func (s *Serving) dnsSettled(ctx context.Context, hostname, node string) {
	s.changing.Lock()
	for id, r := range s.retiring {
		if slices.Contains(r.hosts, hostname) && (node == "" || s.Node(ctx, s.apps[id]) == node) {
			dom, _ := domain.FindDomain(s.apps[id].Domains, hostname)
			before := liveAt(r.previous).node
			s.releaseMoveDomains(ctx, id, r, func(name string) bool { return name == hostname })
			s.changing.Unlock()
			if !s.holdsDomain(id, hostname) && isOriginCA(dom) {
				s.certs.revokeOn(ctx, before, hostname)
			}
			return
		}
	}
	s.changing.Unlock()
}

func (s *Serving) releaseMoveDomains(ctx context.Context, id string, r *moveRetirement, drop func(string) bool) {
	hosts := slices.DeleteFunc(append([]string{}, r.hosts...), drop)
	if len(hosts) == len(r.hosts) {
		return
	}
	source := liveAt(r.previous).node
	if app := s.apps[id]; app.IPBans && len(hosts) == 0 {
		if err := s.recordBanRetirement(ctx, app, source); err != nil {
			s.deps.Log.Warn("record retiring App IP ban source", "app", id, "err", err)
			return
		}
	}
	if err := s.deps.Deployments.SaveMoveRetirement(ctx, r.previous.ID, hosts); err != nil {
		s.deps.Log.Warn("record DNS cutover", "app", id, "err", err)
		return
	}
	r.hosts = hosts
	s.handOver(ctx, source)
	if app := s.apps[id]; app.IPBans && len(hosts) == 0 {
		s.handOver(ctx, s.Node(ctx, app))
	}
	s.removeMoveSource(ctx, id, r)
}

// removeMoveSource is retried when Docker is unavailable.
func (s *Serving) removeMoveSource(ctx context.Context, id string, r *moveRetirement) {
	if !r.ready || len(r.hosts) != 0 {
		return
	}
	_, docker, err := s.deps.AppNodes.Docker(ctx, r.previous.NodeID)
	if err == nil {
		err = docker.Runtime.Remove(ctx, r.previous.ContainerID)
	}
	if err == nil {
		err = s.deps.Deployments.SaveMoveRetirement(ctx, r.previous.ID, nil)
	}
	if err != nil {
		s.deps.Log.Warn("retire the previous App Node container", "app", id, "err", err)
		return
	}
	delete(s.retiring, id)
}

func (d *Deployer) RunMoveRetirements(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s := d.deps.Serving
			s.changing.Lock()
			ids := make([]string, 0, len(s.retiring))
			for id := range s.retiring {
				ids = append(ids, id)
			}
			s.changing.Unlock()
			for _, id := range ids {
				call, cancel := context.WithTimeout(ctx, 15*time.Second)
				d.finishMove(call, id, nil)
				cancel()
			}
		}
	}
}
