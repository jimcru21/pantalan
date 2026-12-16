package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// Serving is where each App's Domains are served, and what follows when
// that changes. A Domain is served on the App Node its App is live on,
// or its Project's App Node when nothing is live. A stopped App still has
// a live Deployment, so it counts as live. Routes, Certificates and
// managed DNS records all follow it, so an App moving to another App Node
// keeps all three on the one serving it until it is live on the new one.
//
// Callers say what happened to an App: its Domains changed
// (ChangeDomains), it went live (WentLive), it moved with nothing live
// (Moved), or it was deleted (Deleted). Serving then updates the routes,
// the Certificates and the DNS records, in that order. The Certificate
// and DNS modules keep their own jobs; they ask Node where a Domain is.
//
// The answer is kept in memory: it changes at go-live before any
// Certificate or DNS work starts, and is rebuilt at startup (Restore,
// from Deployer.Recover), before Certificates are taken up. Reading it
// never waits for a route change, an App Node or Cloudflare.
type Serving struct {
	deps  ServingDeps
	certs *CertificateService
	dns   *DNSService
	// changing is held while an App's Domains, or where it is live,
	// change, along with the routes read for them: at go-live, at
	// recovery, when the Domains change, when the App moves or is
	// deleted. So a go-live never routes a Domain that was just removed.
	changing sync.Mutex
	mu       sync.Mutex
	// live is, by App ID, its live Deployment's App Node and upstream.
	// Guarded by mu.
	live map[string]liveRoute
}

// ServingDeps is what Serving routes Domains with.
type ServingDeps struct {
	Apps AppRepository
	// Projects says which App Node an App with nothing live is served on;
	// nil serves those on the first Node.
	Projects ProjectRepository
	// Router is the first Node's proxy; Nodes reach an added App Node's,
	// nil serves everything on the first Node.
	Router Router
	Nodes  *NodeService
	Log    *slog.Logger
}

func NewServing(deps ServingDeps) *Serving {
	return &Serving{deps: deps, live: map[string]liveRoute{}}
}

// Follow has certs and dns follow where each Domain is served: Serving
// updates them as it changes. Call it once, before any change.
func (s *Serving) Follow(certs *CertificateService, dns *DNSService) {
	s.certs, s.dns = certs, dns
}

// Node is the App Node app's Domains are served on.
func (s *Serving) Node(ctx context.Context, app domain.App) string {
	if live, ok := s.route(app.ID); ok {
		return live.node
	}
	return projectNode(ctx, s.deps.Projects, app.ProjectID)
}

// ChangeDomains stores a change to the Domains of the App with ID appID
// (change, given the App as it is before), then has each of them follow
// where the App is served, with no redeploy: its routes at once (each
// serving Domain serves its live Deployment, each redirect redirects,
// and one removed or turned off gets no route), then its Certificates (a
// removed Domain's are deleted, one added or changed is taken up, and
// one leaving Cloudflare Origin CA has it revoked), then its DNS records
// (a removed Domain's is deleted, one added is kept, or, with
// replaceDNS, has the records in conflict replaced, unless the Admin
// keeps it, and one switching to or from Origin CA is kept proxied
// accordingly). change runs the checks that refuse it before it stores
// anything. No two changes run at once. With nothing live, the next
// go-live routes the Domains the App has then.
func (s *Serving) ChangeDomains(ctx context.Context, appID string, replaceDNS bool, change func(before domain.App) error) error {
	before, after, err := s.changeDomains(ctx, appID, change)
	if err != nil {
		return err
	}
	for _, b := range before.Domains {
		if _, ok := domain.FindDomain(after.Domains, b.Hostname); !ok {
			s.dns.Drop(ctx, b.Hostname)
		}
	}
	for _, a := range after.Domains {
		b, had := domain.FindDomain(before.Domains, a.Hostname)
		switch {
		case !had && a.ManualDNSRecord:
		case !had && replaceDNS:
			s.dns.Replace(ctx, a.Hostname)
		case !had:
			s.dns.Keep(ctx, a.Hostname)
		case isOriginCA(a) != isOriginCA(b) && s.dns.manages(a.Hostname):
			s.dns.Keep(ctx, a.Hostname)
		}
	}
	return nil
}

// changeDomains is ChangeDomains up to the DNS records, which wait on
// Cloudflare outside changing.
func (s *Serving) changeDomains(ctx context.Context, appID string, change func(before domain.App) error) (before, after domain.App, err error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	if before, err = s.deps.Apps.GetApp(ctx, appID); err != nil {
		return before, after, err
	}
	if err := change(before); err != nil {
		return before, after, err
	}
	if after, err = s.deps.Apps.GetApp(ctx, appID); err != nil {
		return before, after, fmt.Errorf("read the app's domains: %w", err)
	}
	for _, dom := range before.Domains {
		if a, ok := domain.FindDomain(after.Domains, dom.Hostname); !ok || !a.Enabled {
			s.deps.Router.RemoveRoute(dom.Hostname)
		}
	}
	if live, ok := s.route(appID); ok && domain.IsFirstNode(live.node) {
		s.serve(after, live.upstream)
	} else {
		s.pushDomains(ctx, s.Node(ctx, after)) // with nothing live, for its Certificates
	}
	for _, b := range before.Domains {
		if _, ok := domain.FindDomain(after.Domains, b.Hostname); !ok {
			if err := s.certs.Drop(ctx, after, b.Hostname); err != nil {
				return before, after, err
			}
		}
	}
	for _, a := range after.Domains {
		b, had := domain.FindDomain(before.Domains, a.Hostname)
		if had && a == b {
			continue
		}
		s.certs.Track(ctx, after, a)
		if had && isOriginCA(b) && !isOriginCA(a) {
			s.certs.Revoke(ctx, after, a.Hostname)
		}
	}
	return before, after, nil
}

// isOriginCA says whether d's Certificate authority is Cloudflare Origin
// CA.
func isOriginCA(d domain.Domain) bool {
	return d.CertificateAuthority == domain.AuthorityCloudflareOriginCA
}

// WentLive routes each of the App's Domains that's on to dep's upstream,
// by the proxy of dep's App Node, and stops routing anything to the
// previous live Deployment's upstream (none when it has none), and
// returns the serving hostnames it routed and the App as it read it. The
// Domains are read again here, because they may have changed while the
// Deployment built. A Domain moving to another App Node stops being
// served by the one before, then its DNS records and Certificates follow
// (see switchTo). dep becomes where the App is live before any of that
// starts, as the stored live Deployment isn't updated yet.
func (s *Serving) WentLive(ctx context.Context, app domain.App, dep, previous domain.Deployment) ([]string, domain.App) {
	hostnames, app, moved := s.wentLive(ctx, app, dep, previous)
	if moved {
		s.switchTo(ctx, app)
	}
	return hostnames, app
}

// wentLive is WentLive up to switchTo, which waits on Cloudflare outside
// changing; moved says whether the App Node serving app changed.
func (s *Serving) wentLive(ctx context.Context, app domain.App, dep, previous domain.Deployment) (hostnames []string, _ domain.App, moved bool) {
	s.changing.Lock()
	defer s.changing.Unlock()
	if current, err := s.deps.Apps.GetApp(ctx, app.ID); err == nil {
		app = current
	} else {
		s.deps.Log.Warn("read app domains at go-live", "app", app.ID, "err", err)
	}
	if previous.Upstream != "" && domain.IsFirstNode(previous.NodeID) && (!domain.IsFirstNode(dep.NodeID) || previous.Upstream != dep.Upstream) {
		s.deps.Router.RemoveRoutesTo(previous.Upstream)
	}
	before, wasServing := s.route(app.ID)
	now := liveRoute{node: dep.NodeID, upstream: dep.Upstream}
	if wasServing && domain.IsFirstNode(before.node) && !domain.IsFirstNode(now.node) {
		for _, dom := range app.Domains {
			s.deps.Router.RemoveRoute(dom.Hostname)
		}
	}
	if domain.IsFirstNode(now.node) {
		hostnames = s.serve(app, dep.Upstream)
	} else {
		s.set(app.ID, now)
		s.pushDomains(ctx, now.node)
		for _, dom := range app.Domains {
			if dom.Enabled && dom.Serves() {
				hostnames = append(hostnames, dom.Hostname)
			}
		}
	}
	if wasServing && !domain.IsFirstNode(before.node) && before.node != now.node {
		s.pushDomains(ctx, before.node)
	}
	return hostnames, app, wasServing && before.node != now.node
}

// Moved has the DNS records and Certificates of app, moved to another
// App Node's Project with nothing live and saved, follow it there (see
// switchTo).
func (s *Serving) Moved(ctx context.Context, app domain.App) {
	s.switchTo(ctx, app)
}

// switchTo has app's DNS records, then its Certificates, follow it to the
// App Node serving it now: each managed record switches (one on
// Cloudflare Origin CA once that Node holds its Certificate), and each
// Certificate is requested anew there. The records wait on Cloudflare
// without changing; the Certificates are taken up under it, of the
// Domains the App has then, so one removed meanwhile gets none. The
// caller doesn't hold changing.
func (s *Serving) switchTo(ctx context.Context, app domain.App) {
	s.dns.Switch(ctx, app.Domains)
	s.changing.Lock()
	defer s.changing.Unlock()
	current, err := s.deps.Apps.GetApp(ctx, app.ID)
	if err != nil {
		s.deps.Log.Warn("read app domains to take up their certificates", "app", app.ID, "err", err)
		return
	}
	for _, dom := range current.Domains {
		s.certs.Track(ctx, current, dom)
	}
}

// Deleted stops serving app, being deleted, whose Deployments are deps:
// each Domain's route and HTTPS, and any other route to its live
// container, then deletes its Domains' Certificates and DNS records.
func (s *Serving) Deleted(ctx context.Context, app domain.App, deps []domain.Deployment) error {
	s.changing.Lock()
	node := s.Node(ctx, app) // where its Certificates are
	live, wasServing := s.route(app.ID)
	s.set(app.ID, liveRoute{})
	for _, dom := range app.Domains {
		s.deps.Router.RemoveRoute(dom.Hostname)
	}
	if wasServing {
		s.pushDomains(ctx, live.node)
	}
	for _, dep := range deps {
		if dep.Status == domain.DeploymentLive && dep.Upstream != "" && domain.IsFirstNode(dep.NodeID) {
			s.deps.Router.RemoveRoutesTo(dep.Upstream)
		}
	}
	s.changing.Unlock()
	for _, dom := range app.Domains {
		if err := s.certs.drop(ctx, node, dom.Hostname); err != nil {
			return err
		}
		s.dns.Drop(ctx, dom.Hostname)
	}
	return nil
}

// Restore has app live at dep at startup: routed at once on the first
// Node, and on an added App Node once its Node agent connects (Reached).
func (s *Serving) Restore(app domain.App, dep domain.Deployment) {
	s.changing.Lock()
	defer s.changing.Unlock()
	if domain.IsFirstNode(dep.NodeID) {
		s.serve(app, dep.Upstream)
	} else {
		s.set(app.ID, liveRoute{node: dep.NodeID, upstream: dep.Upstream})
	}
}

// Reached sends added App Node node, whose Node agent has connected, its
// Domains, each App live there routed to the upstream refresh gives it
// now ("" keeps the one before).
func (s *Serving) Reached(ctx context.Context, node string, refresh func(appID string) (upstream string, err error)) {
	s.changing.Lock()
	defer s.changing.Unlock()
	for _, appID := range s.liveOn(node) {
		upstream, err := refresh(appID)
		if err != nil {
			s.deps.Log.Warn("look up upstream, keeping the stored one", "app", appID, "err", err)
		} else if upstream != "" {
			s.set(appID, liveRoute{node: node, upstream: upstream})
		}
	}
	s.pushDomains(ctx, node)
}

// route is where the App with ID appID is live, false when nothing is.
func (s *Serving) route(appID string) (liveRoute, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.live[appID]
	return live, ok
}

// set has the App with ID appID live at r; a zero r, nowhere.
func (s *Serving) set(appID string, r liveRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r == (liveRoute{}) {
		delete(s.live, appID)
	} else {
		s.live[appID] = r
	}
}

// liveOn is the IDs of the Apps live on App Node node.
func (s *Serving) liveOn(node string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, live := range s.live {
		if live.node == node {
			ids = append(ids, id)
		}
	}
	return ids
}
