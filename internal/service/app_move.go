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
		_, err := d.again(ctx, live, node)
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

func (d *Deployer) cutOverMove(ctx context.Context, rt Runtime, app domain.App, dep *domain.Deployment, previous domain.Deployment, network string) ([]string, domain.App, error) {
	d.cutoverMoves.Store(app.ID, struct{}{})
	defer d.cutoverMoves.Delete(app.ID)
	before := cmp.Or(previous.NodeID, domain.FirstNodeID)
	release := d.deps.Nodes.keepMoveSource(before)
	defer release()
	serving := d.deps.Serving
	updated, origins, err := serving.publishMove(ctx, app.ID, dep.NodeID, func(ctx context.Context, dest AppNode, current domain.App) error {
		if err := rt.Disconnect(ctx, network, dep.ContainerID); err != nil {
			return fmt.Errorf("detach the candidate's temporary Internal name: %w", err)
		}
		if err := rt.Connect(ctx, network, dep.ContainerID, domain.InternalName(current.Name)); err != nil {
			return fmt.Errorf("publish the App's Internal name on the destination: %w", err)
		}
		upstream, err := rt.Upstream(ctx, dep.ContainerID, dep.Port)
		if err != nil {
			return err
		}
		live := *dep
		finished := d.now().UTC()
		live.Upstream, live.Status, live.FinishedAt = upstream, domain.DeploymentLive, &finished
		// If routing to the candidate fails, neither assignment nor live
		// Deployment changes. The old proxy table stays in service.
		table := serving.table(ctx, live.NodeID)
		table = slices.DeleteFunc(table, func(entry NodeDomain) bool { return entry.AppID == app.ID })
		if err := dest.ServeDomains(ctx, appendAppDomains(table, current, liveAt(live))); err != nil {
			serving.handOver(context.WithoutCancel(ctx), live.NodeID)
			return fmt.Errorf("route the App on the destination: %w", err)
		}
		if err := d.deps.Deployments.CommitAppMove(context.WithoutCancel(ctx), live, previous.ID); err != nil {
			serving.handOver(context.WithoutCancel(ctx), live.NodeID)
			return fmt.Errorf("commit the App Node move: %w", err)
		}
		*dep = live
		if before != live.NodeID {
			serving.retiring[app.ID] = liveAt(previous)
		}
		serving.set(app.ID, liveAt(live))
		return nil
	})
	if err != nil {
		return nil, app, err
	}
	ctx = context.WithoutCancel(ctx)
	for _, node := range []string{dep.NodeID, before} {
		if err := d.deps.Private.Prepare(ctx, node, updated.ProjectID); err != nil {
			d.deps.Log.Warn("refresh private endpoints after App Node move", "node", node, "app", app.ID, "err", err)
		}
	}
	serving.finishMove(ctx, updated, before, origins)
	d.removeRetiredContainer(ctx, previous)
	var hostnames []string
	for _, dom := range updated.Domains {
		if dom.Enabled && dom.Serves() {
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
	if err := publish(ctx, dest, app); err != nil {
		return app, nil, err
	}
	app.NodeID, app.PendingNodeID = node, ""
	s.readApps(ctx, app)
	for hostname, expires := range origins {
		s.certs.adoptOrigin(hostname, node, expires)
	}
	return app, origins, nil
}

func (s *Serving) finishMove(ctx context.Context, app domain.App, before string, origins map[string]time.Time) {
	// Leave the old proxy table in place while the DNS writes are in progress.
	s.dns.Switch(ctx, app.Domains)
	for hostname := range origins {
		s.dns.SwitchDomain(ctx, hostname)
	}
	s.changing.Lock()
	delete(s.retiring, app.ID)
	if before != app.NodeID {
		s.handOver(ctx, before)
	}
	if current, err := s.deps.Apps.GetApp(ctx, app.ID); err == nil {
		for _, dom := range current.Domains {
			s.certs.Track(ctx, current, dom)
		}
	}
	s.changing.Unlock()
	if before != app.NodeID {
		for hostname := range origins {
			s.certs.revokeOn(ctx, before, hostname)
		}
	}
}
