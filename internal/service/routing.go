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
	// serving is, by App ID, the upstream the App's Domains route to:
	// its live Deployment's. Guarded by routing.
	serving map[string]string
}

// goLive routes each of the App's Domains that's on to dep's upstream
// and stops routing anything to the previous live Deployment's upstream
// (none when it has none), and returns the hostnames it routed and the
// App as it read it. The Domains are read again here, because they may
// have changed while the Deployment built. Only the first Node's
// upstreams are routed: another's are on its own loopback.
func (d *Deployer) goLive(ctx context.Context, app domain.App, dep, previous domain.Deployment) ([]string, domain.App) {
	d.routing.Lock()
	defer d.routing.Unlock()
	if current, err := d.deps.Apps.GetApp(ctx, app.ID); err == nil {
		app = current
	} else {
		d.deps.Log.Warn("read app domains at go-live", "app", app.ID, "err", err)
	}
	if previous.Upstream != "" && onFirstNode(previous) && (!onFirstNode(dep) || previous.Upstream != dep.Upstream) {
		d.deps.Router.RemoveRoutesTo(previous.Upstream)
	}
	if !onFirstNode(dep) {
		// shortcut: an added App Node's Domains are served by no one until it runs a proxy of its own (#335).
		if _, ok := d.serving[app.ID]; ok {
			delete(d.serving, app.ID)
			for _, dom := range app.Domains {
				d.deps.Router.RemoveRoute(dom.Hostname)
			}
		}
		return nil, app
	}
	return d.serve(app, dep.Upstream), app
}

// serve routes each of app's serving Domains that's on to upstream and
// each redirect that's on to its target, and remembers that it serves
// app, then returns the serving hostnames it routed. A Domain that's off
// gets no route. The caller holds routing.
func (d *Deployer) serve(app domain.App, upstream string) (hostnames []string) {
	d.serving[app.ID] = upstream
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
	if upstream, ok := d.serving[appID]; ok {
		d.serve(after, upstream)
	}
	return nil
}
