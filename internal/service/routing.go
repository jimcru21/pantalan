package service

import (
	"context"
	"fmt"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// An added App Node's Node agent serves the Domains of the Apps live on
// it with a proxy of its own, and gets their Certificates there (ADR
// 0006). Pantalan sends it all of them at once, on each change and each
// time it connects: the Node agent keeps them in memory only.

// domainRouting is the Deployer's routing of the Apps' Domains.
type domainRouting struct {
	// routing is held while routes change along with the App's Domains
	// they are read for: at go-live, at recovery, when the Domains
	// change and when the App is deleted. So a go-live never routes a
	// Domain that was just removed.
	routing sync.Mutex
	// serving is, by App ID, where the App's Domains route to: its live
	// Deployment's upstream, on its App Node. Guarded by routing.
	serving map[string]liveRoute
}

// goLive routes each of the App's Domains that's on to dep's upstream,
// by the proxy of dep's App Node, and stops routing anything to the
// previous live Deployment's upstream (none when it has none), and
// returns the serving hostnames it routed and the App as it read it. The Domains are read again here, because they may have
// changed while the Deployment built. A Domain moving to another App
// Node stops being served by the one before, and its DNS record switches.
func (d *Deployer) goLive(ctx context.Context, app domain.App, dep, previous domain.Deployment) ([]string, domain.App) {
	d.routing.Lock()
	defer d.routing.Unlock()
	if current, err := d.deps.Apps.GetApp(ctx, app.ID); err == nil {
		app = current
	} else {
		d.deps.Log.Warn("read app domains at go-live", "app", app.ID, "err", err)
	}
	if previous.Upstream != "" && domain.IsFirstNode(previous.NodeID) && (!domain.IsFirstNode(dep.NodeID) || previous.Upstream != dep.Upstream) {
		d.deps.Router.RemoveRoutesTo(previous.Upstream)
	}
	before, wasServing := d.serving[app.ID]
	now := liveRoute{node: dep.NodeID, upstream: dep.Upstream}
	if wasServing && domain.IsFirstNode(before.node) && !domain.IsFirstNode(now.node) {
		for _, dom := range app.Domains {
			d.deps.Router.RemoveRoute(dom.Hostname)
		}
	}
	var hostnames []string
	if domain.IsFirstNode(now.node) {
		hostnames = d.serve(app, dep.Upstream)
	} else {
		d.serving[app.ID] = now
		d.pushDomains(ctx, now.node)
		for _, dom := range app.Domains {
			if dom.Enabled && dom.Serves() {
				hostnames = append(hostnames, dom.Hostname)
			}
		}
	}
	if wasServing && !domain.IsFirstNode(before.node) && before.node != now.node {
		d.pushDomains(ctx, before.node)
	}
	if wasServing && before.node != now.node {
		if d.deps.DNS != nil {
			d.deps.DNS.Switch(ctx, app.ProjectID, app.Domains)
		}
		for _, dom := range app.Domains {
			d.deps.Certificates.track(ctx, now.node, dom) // requested anew on its new App Node
		}
	}
	return hostnames, app
}

// serve has the first Node's proxy route each of app's serving Domains
// that's on to upstream and each redirect that's on to its target, and
// remembers that it serves app, then returns the serving hostnames it
// routed. A Domain that's off gets no route. The caller holds routing.
func (d *Deployer) serve(app domain.App, upstream string) (hostnames []string) {
	d.serving[app.ID] = liveRoute{node: domain.FirstNodeID, upstream: upstream}
	for _, dom := range app.Domains {
		if !dom.Enabled {
			continue
		}
		if !dom.Serves() {
			d.deps.Router.SetRedirect(dom.Hostname, dom.RedirectTo)
			continue
		}
		d.deps.Router.SetRoute(dom.Hostname, app.ID, upstream)
		hostnames = append(hostnames, dom.Hostname)
	}
	return hostnames
}

// ChangeDomains stores a change to the Domains of the App with ID appID
// (change, given the App as it is before), then routes them at once, with
// no redeploy: each serving Domain the App has now serves its live
// Deployment, each redirect redirects, and one removed or turned off
// gets no route.
// AppService calls it to add, change or remove a Domain; no two changes
// run at once. With nothing live, the next go-live routes the Domains the
// App has then.
func (d *Deployer) ChangeDomains(ctx context.Context, appID string, change func(before domain.App) error) error {
	d.routing.Lock()
	defer d.routing.Unlock()
	before, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return err
	}
	if err := change(before); err != nil {
		return err
	}
	after, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return fmt.Errorf("read the app's domains: %w", err)
	}
	for _, dom := range before.Domains {
		if a, ok := domain.FindDomain(after.Domains, dom.Hostname); !ok || !a.Enabled {
			d.deps.Router.RemoveRoute(dom.Hostname)
		}
	}
	switch live, ok := d.serving[appID]; {
	case ok && domain.IsFirstNode(live.node):
		d.serve(after, live.upstream)
	case ok:
		d.pushDomains(ctx, live.node)
	default:
		d.pushDomains(ctx, projectNode(ctx, d.deps.Projects, after.ProjectID)) // for its Certificates
	}
	return nil
}

// appWithDomain is the App with Domain hostname, and that Domain;
// domain.ErrNotFound when no App has it.
func appWithDomain(ctx context.Context, apps AppRepository, hostname string) (domain.App, domain.Domain, error) {
	list, err := apps.ListApps(ctx)
	if err != nil {
		return domain.App{}, domain.Domain{}, fmt.Errorf("list apps: %w", err)
	}
	for _, app := range list {
		if d, ok := domain.FindDomain(app.Domains, hostname); ok {
			return app, d, nil
		}
	}
	return domain.App{}, domain.Domain{}, fmt.Errorf("domain %s: %w", hostname, domain.ErrNotFound)
}

// projectNode is the App Node of the Project with ID id, which serves its
// Apps' Domains; the first Node with no projects, or when it can't be
// read.
func projectNode(ctx context.Context, projects ProjectRepository, id string) string {
	if projects == nil {
		return domain.FirstNodeID
	}
	if p, err := projects.GetProject(ctx, id); err == nil && p.NodeID != "" {
		return p.NodeID
	}
	return domain.FirstNodeID
}

// liveRoute is where an App's Domains route: its live Deployment's
// upstream, on App Node node.
type liveRoute struct {
	node, upstream string
}

// pushDomains sends added App Node node's proxy every Domain it serves.
// One that isn't connected gets them when it connects (Reached). The
// caller holds routing.
func (d *Deployer) pushDomains(ctx context.Context, node string) {
	if domain.IsFirstNode(node) || d.deps.Nodes == nil || !d.deps.Nodes.Connected(node) {
		return
	}
	table, err := d.nodeDomains(ctx, node)
	var link NodeLink
	if err == nil {
		link, err = d.deps.Nodes.link(node)
	}
	if err == nil {
		sendCtx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
		err = link.ServeDomains(sendCtx, table)
		cancel()
	}
	if err != nil {
		d.deps.Log.Warn("send an App Node its Domains", "node", node, "err", err)
	}
}

// nodeDomains is every Domain added App Node node serves: those of the
// Apps live there, routed, and those of the Apps of its Projects that
// aren't live anywhere, for their Certificates only. The caller holds
// routing.
func (d *Deployer) nodeDomains(ctx context.Context, node string) ([]NodeDomain, error) {
	apps, err := d.deps.Apps.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := d.deps.Projects.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	on := map[string]string{}
	for _, p := range projects {
		on[p.ID] = p.NodeID
	}
	table := []NodeDomain{}
	for _, app := range apps {
		live, ok := d.serving[app.ID]
		if ok && live.node != node || !ok && on[app.ProjectID] != node {
			continue
		}
		for _, dom := range app.Domains {
			nd := NodeDomain{Hostname: dom.Hostname, AppID: app.ID, Authority: domain.AuthorityNone}
			if dom.GetsCertificate() {
				nd.Authority = dom.CertificateAuthority
			}
			switch {
			case !ok || !dom.Enabled:
			case dom.Serves():
				nd.Upstream = live.upstream
			default:
				nd.RedirectTo = dom.RedirectTo
			}
			table = append(table, nd)
		}
	}
	return table, nil
}

// Reached serves added App Node id's Domains once its Node agent has
// connected: at the port Docker publishes each live container on now, as
// Recover does for the first Node's, since the Node may have rebooted.
// And it removes the containers of Deployments a restart cut off there.
func (d *Deployer) Reached(ctx context.Context, id string) {
	if n, err := d.deps.Nodes.Get(ctx, id); err != nil || n.Role != domain.NodeRoleApp {
		return // a Build Node serves no Domains
	}
	d.mu.Lock()
	leftover := d.interrupted[id]
	delete(d.interrupted, id)
	d.mu.Unlock()
	if len(leftover) > 0 {
		if rt, err := d.runtimeOn(ctx, id); err != nil {
			d.deps.Log.Warn("remove interrupted containers", "node", id, "err", err)
		} else {
			for _, ctr := range leftover {
				d.removeContainer(ctx, rt, ctr)
			}
		}
	}
	d.routing.Lock()
	defer d.routing.Unlock()
	for appID, live := range d.serving {
		if live.node != id {
			continue
		}
		if err := d.refreshUpstream(ctx, appID, id); err != nil {
			d.deps.Log.Warn("look up upstream, keeping the stored one", "app", appID, "err", err)
		}
	}
	d.pushDomains(ctx, id)
}

// refreshUpstream reads the live container of the App with ID appID,
// on App Node node, for the port Docker publishes it on now. The caller
// holds routing.
func (d *Deployer) refreshUpstream(ctx context.Context, appID, node string) error {
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if err != nil {
		return err
	}
	rt, err := d.runtimeOn(ctx, node)
	if err != nil {
		return err
	}
	upstream, err := rt.Upstream(ctx, dep.ContainerID, dep.Port)
	if err != nil || upstream == dep.Upstream {
		return err
	}
	dep.Upstream = upstream
	if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return fmt.Errorf("save deployment: %w", err)
	}
	d.serving[appID] = liveRoute{node: node, upstream: upstream}
	return nil
}
