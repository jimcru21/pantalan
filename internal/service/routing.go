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

// liveRoute is where an App's Domains route: its live Deployment's
// upstream, on App Node node.
type liveRoute struct {
	node, upstream, deploymentID string
}

// liveAt is where an App is served with dep live; one that names no App
// Node is on the first.
func liveAt(dep domain.Deployment) liveRoute {
	return liveRoute{node: cmp.Or(dep.NodeID, domain.FirstNodeID), upstream: dep.Upstream, deploymentID: dep.ID}
}

// readApps reads every App again, for the tables handed over next. When
// they can't be listed, each stays as last read, but for changed, which
// the caller has read itself: what it changed is served right all the
// same. The caller holds changing.
func (s *Serving) readApps(ctx context.Context, changed ...domain.App) {
	// Read even once ctx has ended: what changed is stored already.
	apps, err := s.deps.Apps.ListApps(context.WithoutCancel(ctx))
	if err != nil {
		s.deps.Log.Warn("list the Apps to serve, keeping the others as last read", "err", err)
		apps = changed
	} else {
		clear(s.apps)
	}
	for _, app := range apps {
		s.apps[app.ID] = app
	}
}

// handOver hands App Node node the table of every Domain it serves, of
// the Apps as last read (readApps). One whose Node agent isn't connected
// gets it when it connects (Reached). The caller holds changing.
func (s *Serving) handOver(ctx context.Context, node string) {
	n, err := s.deps.AppNodes.Reach(node)
	if err != nil {
		delete(s.pendingRoutes, node) // Reached sends the current table on reconnect
		delete(s.pendingCapture, node)
		return
	}
	// As in readApps, ctx may have ended.
	table := s.table(context.WithoutCancel(ctx), node)
	var policies map[string]domain.AppBanPolicy
	now := time.Now()
	addPolicy := func(app string, policy domain.AppBanPolicy) {
		if policies == nil {
			policies = make(map[string]domain.AppBanPolicy)
		}
		policies[app] = policy
	}
	for _, d := range table {
		if d.Upstream != "" && d.IPBanRevision.Enabled() {
			if _, found := policies[d.AppID]; !found {
				addPolicy(d.AppID, s.banPolicy(s.apps[d.AppID], now))
			}
		}
	}
	for id := range s.bans.Retired {
		if _, serving := policies[id]; !serving {
			if policy, ok := s.retiredBanPolicy(s.apps[id], node, now); ok {
				addPolicy(id, policy)
			}
		}
	}
	if len(policies) > 0 {
		err = s.syncAppBans(ctx, n, node, AppBanSync{Policies: policies, Domains: &table})
	}
	if len(policies) == 0 || errors.Is(err, ErrAppBanUpgrade) {
		err = n.ServeDomains(ctx, table)
	} else if err != nil {
		// Capable proxies omit protected routes whose revision wasn't
		// installed. An unrelated App doesn't wait on their protection.
		if routeErr := n.ServeDomains(ctx, table); routeErr != nil {
			err = errors.Join(err, routeErr)
		}
	}
	if err != nil {
		s.pendingRoutes[node] = true
		s.deps.Log.Warn("send an App Node its Domains", "node", node, "err", err)
	} else {
		delete(s.pendingRoutes, node)
	}
	_ = s.syncHTTPAccessApps(context.WithoutCancel(ctx), node, n)
}

// RunRouteRetries resends routes and capture policy to connected Nodes that
// did not acknowledge them. Rebuild both from current state on every attempt.
func (s *Serving) RunRouteRetries(ctx context.Context) {
	ticks := time.NewTicker(5 * time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
		s.changing.Lock()
		nodes := make([]string, 0, len(s.pendingRoutes)+len(s.pendingCapture))
		for node := range s.pendingRoutes {
			nodes = append(nodes, node)
		}
		for node := range s.pendingCapture {
			if !s.pendingRoutes[node] {
				nodes = append(nodes, node)
			}
		}
		s.changing.Unlock()
		for _, node := range nodes {
			if ctx.Err() != nil {
				return
			}
			s.changing.Lock()
			if s.pendingRoutes[node] {
				s.handOver(ctx, node)
			} else if s.pendingCapture[node] {
				if target, err := s.deps.AppNodes.Reach(node); err == nil {
					_ = s.syncHTTPAccessApps(ctx, node, target)
				} else {
					delete(s.pendingCapture, node) // Reached will sync on reconnect.
				}
			}
			s.changing.Unlock()
		}
	}
}

// rateLimitChanged refreshes the proxies still serving this App, including
// the old Node while managed DNS is cutting over.
func (s *Serving) rateLimitChanged(ctx context.Context, settings domain.App) {
	appID := settings.ID
	s.changing.Lock()
	defer s.changing.Unlock()
	app, ok := s.apps[appID]
	if !ok {
		return // not routed yet; go-live will read the saved policy
	}
	app.RateLimit, app.RateLimitRevision = settings.RateLimit, settings.RateLimitRevision
	app.IPBans, app.IPBanRevision = settings.IPBans, settings.IPBanRevision
	s.apps[appID] = app
	ctx = context.WithoutCancel(ctx)
	if live, ok := s.route(appID); ok {
		s.handOver(ctx, live.node)
	}
	if r := s.retiring[appID]; r != nil {
		s.handOver(ctx, liveAt(r.previous).node)
	}
}

// table is every Domain App Node node serves (Node): those of the Apps
// live there, routed, and those of the Apps not live anywhere assigned
// there, for their Certificates only. A Domain that's off gets
// no route. The caller holds changing.
func (s *Serving) table(ctx context.Context, node string) []NodeDomain {
	table := []NodeDomain{}
	for _, app := range s.apps {
		switch {
		case s.Node(ctx, app) == node:
			live, _ := s.route(app.ID)
			table = appendAppDomains(table, app, live)
		case s.retiring[app.ID] != nil:
			r := s.retiring[app.ID]
			if previous := liveAt(r.previous); previous.node == node {
				for _, dom := range app.Domains {
					if dom.Enabled && !dom.ManualDNSRecord && slices.Contains(r.hosts, dom.Hostname) {
						table = appendDomain(table, app, dom, previous)
					}
				}
			}
		}
	}
	return table
}

func appendAppDomains(table []NodeDomain, app domain.App, live liveRoute) []NodeDomain {
	for _, dom := range app.Domains {
		table = appendDomain(table, app, dom, live)
	}
	return table
}

func appendDomain(table []NodeDomain, app domain.App, dom domain.Domain, live liveRoute) []NodeDomain {
	nd := NodeDomain{Hostname: dom.Hostname, AppID: app.ID, Authority: domain.AuthorityNone}
	if dom.GetsCertificate() {
		nd.Authority = dom.CertificateAuthority
	}
	switch {
	case live.deploymentID == "" || !dom.Enabled:
	case dom.Serves():
		nd.Upstream = live.upstream
		nd.RateLimit, nd.RateLimitRevision = app.RateLimit, app.RateLimitRevision
		nd.IPBanRevision = app.IPBanRevision
	default:
		nd.RedirectTo = dom.RedirectTo
	}
	return append(table, nd)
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
	d.deps.Serving.Reached(ctx, id, func(appID string) (string, error) { return d.refreshUpstream(ctx, appID, id) })
}

func (d *Deployer) refreshLiveRoute(ctx context.Context, rt Runtime, dep domain.Deployment) {
	upstream, err := rt.Upstream(ctx, dep.ContainerID, dep.Port)
	if err != nil {
		if running, _ := rt.Running(ctx, dep.ContainerID); running {
			d.deps.Log.Warn("look up the live container's published port", "deployment", dep.ID, "err", err)
		}
		return
	}
	d.deps.Serving.rebind(ctx, dep, upstream)
}

// refreshUpstream reads the live container of the App with ID appID,
// on App Node node, for the port Docker publishes it on now, and saves
// it; "" when it hasn't changed.
func (d *Deployer) refreshUpstream(ctx context.Context, appID, node string) (string, error) {
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if err != nil {
		return "", err
	}
	rt, err := d.runtimeOn(ctx, node)
	if err != nil {
		return "", err
	}
	upstream, err := rt.Upstream(ctx, dep.ContainerID, dep.Port)
	if err != nil || upstream == dep.Upstream {
		return "", err
	}
	dep.Upstream = upstream
	if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return "", fmt.Errorf("save deployment: %w", err)
	}
	return upstream, nil
}
