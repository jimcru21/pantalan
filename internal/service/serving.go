package service

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// Serving is where each App's Domains are served, and what follows when
// that changes. A Domain is served on the App Node its App is live on,
// or its assigned App Node when nothing is live. A stopped App still has
// a live Deployment, so it counts as live. Routes, Certificates and
// managed DNS records all follow it, so an App moving to another App Node
// keeps all three on the one serving it until it is live on the new one.
//
// Callers say what happened to an App: its Domains changed
// (ChangeDomains), it went live (WentLive), or it was deleted (Deleted).
// Serving then updates the routes,
// the Certificates and the DNS records, in that order. The routes change
// the same way on every App Node: it is handed the table of all the
// Domains it serves, in place of the one before (handOver). The
// Certificate and DNS modules keep their own jobs; they ask Node where a
// Domain is.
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
	// routeVersion orders lookups and route replacements. Guarded by changing.
	routeVersion uint64
	mu           sync.Mutex
	// live is, by App ID, its live Deployment's App Node and upstream.
	// Guarded by mu.
	live map[string]liveRoute
	// apps is, by ID, the Apps as last read, which each App Node's table
	// is worked out from (readApps). Guarded by changing.
	apps map[string]domain.App
	// httpCapture is the active capture session by App ID. Guarded by changing.
	httpCapture map[string]httpCaptureSession
	// httpCaptureNodes tracks Apps that may still have capture on each Node,
	// including prior serving Nodes. Only an acknowledged policy clears them.
	httpCaptureNodes map[string]map[string]string
	// retiring keeps the old public route until a Node move writes DNS.
	// Guarded by changing.
	retiring map[string]*moveRetirement
	// Retried independently: a failure to sync capture must not reinstall routes.
	// Guarded by changing.
	pendingRoutes  map[string]bool
	pendingCapture map[string]bool
	bans           domain.AppBanState
	banReadings    map[string]map[string]appBanReading
}

// ServingDeps is what Serving routes Domains with.
type ServingDeps struct {
	Apps        AppRepository
	Deployments DeploymentRepository
	// AppNodes reach the App Node whose proxy serves a Domain.
	AppNodes     *AppNodes
	BanStore     AppBanStore
	RecoveryMode bool
	Log          *slog.Logger
}

func NewServing(deps ServingDeps) *Serving {
	return &Serving{
		deps: deps, live: map[string]liveRoute{}, apps: map[string]domain.App{},
		retiring: map[string]*moveRetirement{}, pendingRoutes: map[string]bool{}, pendingCapture: map[string]bool{},
		httpCapture: make(map[string]httpCaptureSession), httpCaptureNodes: make(map[string]map[string]string),
		banReadings: make(map[string]map[string]appBanReading),
	}
}

// Follow has certs and dns follow where each Domain is served: Serving
// updates them as it changes. Call it once, before any change.
func (s *Serving) Follow(certs *CertificateService, dns *DNSService) {
	s.certs, s.dns = certs, dns
}

// Node is the App Node app's Domains are served on.
func (s *Serving) Node(_ context.Context, app domain.App) string {
	if live, ok := s.route(app.ID); ok {
		return live.node
	}
	return cmp.Or(app.NodeID, domain.FirstNodeID)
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
	addRecord := s.dns.Keep
	if replaceDNS {
		addRecord = s.dns.Replace
	}
	changeDNS, err := s.changeDomains(ctx, appID, "", addRecord, change)
	if err != nil {
		return err
	}
	changeDNS(ctx)
	return nil
}

// changeDomains is ChangeDomains up to the DNS records, which it returns
// the change of: that waits on Cloudflare outside changing, ordered
// under it (DNSService.Changed).
func (s *Serving) changeDomains(ctx context.Context, appID, replay string, addRecord func(context.Context, string), change func(before domain.App) error) (changeDNS func(context.Context), err error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	before, err := s.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return nil, err
	}
	if err := change(before); err != nil {
		return nil, err
	}
	after, err := s.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("read the app's domains: %w", err)
	}
	s.readApps(ctx, after)
	s.handOver(ctx, s.Node(ctx, after)) // with nothing live too, for its Certificates
	if r := s.retiring[appID]; r != nil {
		s.releaseMoveDomains(ctx, appID, r, func(host string) bool {
			dom, exists := domain.FindDomain(after.Domains, host)
			return !exists || !dom.Enabled || dom.ManualDNSRecord
		})
	}
	if replay != "" {
		// Re-run effects when Setup stopped after inserting this Domain.
		before.Domains = slices.DeleteFunc(before.Domains, func(d domain.Domain) bool { return d.Hostname == replay })
	}
	for _, b := range before.Domains {
		if _, ok := domain.FindDomain(after.Domains, b.Hostname); !ok {
			if err := s.certs.Drop(ctx, after, b.Hostname); err != nil {
				return nil, err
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
	return s.dns.Changed(before.Domains, after.Domains, addRecord), nil
}

// isOriginCA says whether d's Certificate authority is Cloudflare Origin
// CA.
func isOriginCA(d domain.Domain) bool {
	return d.CertificateAuthority == domain.AuthorityCloudflareOriginCA
}

// WentLive routes each of the App's Domains that's on to dep's upstream,
// by the proxy of dep's App Node, so nothing is routed to the previous
// live Deployment's any more, and returns the serving hostnames it routed
// and the App as it read it. The previous one isn't needed for that: its
// routes aren't in the new table. The Domains are read again here, because
// they may have changed while the Deployment built. A Domain moving to another App Node stops being
// served by the one before, then its DNS records and Certificates follow
// (see switchTo). dep becomes where the App is live before any of that
// starts, as the stored live Deployment isn't updated yet.
func (s *Serving) WentLive(ctx context.Context, app domain.App, dep, _ domain.Deployment) ([]string, domain.App) {
	hostnames, app, moved := s.wentLive(ctx, app, dep)
	if moved {
		s.switchTo(ctx, app)
	}
	return hostnames, app
}

// wentLive is WentLive up to switchTo, which waits on Cloudflare outside
// changing; moved says whether the App Node serving app changed.
func (s *Serving) wentLive(ctx context.Context, app domain.App, dep domain.Deployment) (hostnames []string, _ domain.App, moved bool) {
	s.changing.Lock()
	defer s.changing.Unlock()
	if current, err := s.deps.Apps.GetApp(ctx, app.ID); err == nil {
		app = current
	} else {
		s.deps.Log.Warn("read app domains at go-live", "app", app.ID, "err", err)
	}
	before, wasServing := s.route(app.ID)
	now := liveAt(dep)
	moved = wasServing && before.node != now.node
	s.set(app.ID, now)
	s.readApps(ctx, app)
	s.handOver(ctx, now.node)
	if moved {
		s.handOver(ctx, before.node)
	}
	for _, dom := range app.Domains {
		if app.VolumeStartRequired && len(app.FencedVolumeNodes) != 0 && !s.deps.RecoveryMode {
			s.certs.Track(ctx, app, dom) // follow Serving without switching DNS
		}
		if dom.Enabled && dom.Serves() {
			hostnames = append(hostnames, dom.Hostname)
		}
	}
	return hostnames, app, moved
}

type routeRefresh struct {
	liveRoute
	source  *moveRetirement
	version uint64
}

type upstreamUpdate struct {
	version uint64 // newest successful lookup or route replacement
	dirty   bool   // address served but not saved
}

func (s *Serving) nextRouteVersion() uint64 {
	s.routeVersion++
	return s.routeVersion
}

// refreshLiveRoute refreshes the Deployment actually answering for appID.
func (s *Serving) refreshLiveRoute(ctx context.Context, appID string) {
	s.changing.Lock()
	live, ok := s.route(appID)
	version := s.nextRouteVersion()
	s.changing.Unlock()
	if ok {
		s.refreshUpstream(ctx, appID, routeRefresh{liveRoute: live, version: version}, true)
	}
}

func (s *Serving) refreshUpstream(ctx context.Context, appID string, route routeRefresh, publish bool) {
	_, docker, err := s.deps.AppNodes.Docker(ctx, route.node)
	var upstream string
	if err == nil {
		upstream, err = docker.Runtime.Upstream(ctx, route.containerID, route.port)
	}
	if err != nil {
		s.deps.Log.Warn("look up upstream, keeping the previous address", "deployment", route.deploymentID, "err", err)
		return
	}

	s.changing.Lock()
	defer s.changing.Unlock()
	source := route.source
	var current liveRoute
	if source != nil {
		if s.retiring[appID] != source || len(source.hosts) == 0 {
			return
		}
		current = liveAt(source.previous)
		current.update = source.update
	} else {
		var ok bool
		if current, ok = s.route(appID); !ok {
			return
		}
	}
	if current.update.version >= route.version {
		return // a route replacement or newer lookup won
	}
	changed := current.upstream != upstream
	current.upstream = upstream
	current.update.version = route.version // unchanged answers also supersede older lookups
	if changed || current.update.dirty {
		err := s.deps.Deployments.SetDeploymentUpstream(ctx, current.deploymentID, upstream)
		current.update.dirty = err != nil
		if err != nil {
			s.deps.Log.Warn("save refreshed upstream", "deployment", current.deploymentID, "err", err)
		}
	}
	if source != nil {
		source.previous.Upstream, source.update = current.upstream, current.update
	} else {
		s.set(appID, current)
	}
	if publish && changed {
		s.handOver(ctx, current.node)
	}
}

// saveLiveDeployment records go-live without losing a refresh between
// publication and the worker's final write.
func (s *Serving) saveLiveDeployment(ctx context.Context, dep domain.Deployment) error {
	s.changing.Lock()
	defer s.changing.Unlock()
	live, ok := s.route(dep.AppID)
	isServing := ok && live.deploymentID == dep.ID
	if isServing {
		dep.Upstream = live.upstream
	}
	if err := s.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return err
	}
	if isServing && live.update.dirty {
		live.update.dirty = false
		s.set(dep.AppID, live)
	}
	return nil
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

// ChangeAssignment moves Serving for an App with nothing live.
func (s *Serving) ChangeAssignment(ctx context.Context, app domain.App, node string) error {
	s.changing.Lock()
	err := s.deps.Apps.SetAppNode(ctx, app.ID, node)
	if err == nil {
		before := s.Node(ctx, app)
		app.NodeID = node
		s.readApps(ctx, app)
		s.handOver(ctx, node)
		s.handOver(ctx, before)
	}
	s.changing.Unlock()
	if err == nil {
		s.switchTo(ctx, app)
	}
	return err
}

// Deleted stops serving app, being deleted: no Domain of its is routed
// any more, then its Domains' Certificates and DNS records are deleted.
// Its Deployments aren't needed for that: an App live nowhere has no
// route in the table.
func (s *Serving) Deleted(ctx context.Context, app domain.App, _ []domain.Deployment) error {
	s.changing.Lock()
	node := s.Node(ctx, app) // where its Certificates are
	s.set(app.ID, liveRoute{})
	s.readApps(ctx)
	delete(s.apps, app.ID) // another App may take its hostnames
	delete(s.httpCapture, app.ID)
	s.handOver(ctx, node)
	if r := s.retiring[app.ID]; r != nil {
		delete(s.retiring, app.ID)
		s.handOver(ctx, liveAt(r.previous).node)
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

// isolateVolumes removes only runtime routes, not Certificates or DNS.
func (s *Serving) isolateVolumes(ctx context.Context, appID, node string) error {
	s.changing.Lock()
	defer s.changing.Unlock()
	// A move with Volumes is not supported. Refuse rather than leave its
	// previous public route in place while changing storage.
	if s.retiring[appID] != nil {
		return errNodeMovePending
	}
	s.set(appID, liveRoute{})
	if !domain.IsFirstNode(node) {
		if err := s.deps.AppNodes.withdrawRemoteAppDomains(ctx, node, appID); err != nil {
			return fmt.Errorf("the App Node did not acknowledge public traffic isolation: %w", err)
		}
		return nil
	}
	s.handOver(ctx, node)
	if s.pendingRoutes[node] {
		return fmt.Errorf("the App Node did not acknowledge public traffic isolation")
	}
	return nil
}

func (s *Serving) restoreIsolated(ctx context.Context, app domain.App, dep domain.Deployment) {
	s.changing.Lock()
	defer s.changing.Unlock()
	if _, ok := s.route(app.ID); ok {
		return // a concurrent Deployment already restored serving
	}
	now := liveAt(dep)
	s.set(app.ID, now)
	s.readApps(ctx, app)
	s.handOver(ctx, now.node)
}

// Restore has app live at dep at startup: routed at once on the first
// Node, and on an added App Node once its Node agent connects (Reached).
func (s *Serving) Restore(app domain.App, dep domain.Deployment) {
	s.changing.Lock()
	defer s.changing.Unlock()
	now := liveAt(dep)
	s.set(app.ID, now)
	s.apps[app.ID] = app // just read: listing every App for each one would add up
	s.handOver(context.Background(), now.node)
	if r := s.retiring[app.ID]; r != nil {
		s.handOver(context.Background(), liveAt(r.previous).node)
	}
}

// Reached refreshes and republishes the Node's routes, even if the
// addresses haven't changed: the Node agent may have lost its table.
func (s *Serving) Reached(ctx context.Context, node string) {
	for appID, route := range s.routesOn(node) {
		s.refreshUpstream(ctx, appID, route, false)
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	s.readApps(ctx)
	s.handOver(ctx, node)
}

// withdrawFencedVolumeRoutes never replaces the full table of a surviving Node.
func (s *Serving) withdrawFencedVolumeRoutes(ctx context.Context, node string) error {
	apps, err := s.deps.Apps.ListApps(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if !slices.Contains(app.FencedVolumeNodes, node) {
			continue
		}
		if err := s.deps.AppNodes.withdrawRemoteAppDomains(ctx, node, app.ID); err != nil {
			return fmt.Errorf("withdraw fenced App %s routes; keep the source isolated: %w", app.ID, err)
		}
	}
	return nil
}

// route is where the App with ID appID is live, false when nothing is.
func (s *Serving) route(appID string) (liveRoute, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.live[appID]
	return live, ok
}

// set has the App with ID appID live at r; a zero r, nowhere.
// The caller holds changing.
func (s *Serving) set(appID string, r liveRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r == (liveRoute{}) {
		delete(s.live, appID)
	} else {
		if r.update.version == 0 {
			r.update.version = s.nextRouteVersion()
		}
		s.live[appID] = r
	}
}

// routesOn snapshots primary and retained routes so Docker lookups don't hold locks.
func (s *Serving) routesOn(node string) map[string]routeRefresh {
	s.changing.Lock()
	defer s.changing.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	version := s.nextRouteVersion()
	routes := make(map[string]routeRefresh)
	for id, live := range s.live {
		if live.node == node {
			routes[id] = routeRefresh{liveRoute: live, version: version}
		}
	}
	for id, r := range s.retiring {
		if previous := liveAt(r.previous); previous.node == node && len(r.hosts) != 0 {
			routes[id] = routeRefresh{liveRoute: previous, source: r, version: version}
		}
	}
	return routes
}
