package service

import (
	"context"
	"fmt"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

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
// Node stops being served by the one before.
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
