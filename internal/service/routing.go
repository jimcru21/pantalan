package service

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

// An added App Node's Node agent serves the Domains of the Apps live on
// it with a proxy of its own, and gets their Certificates there (ADR
// 0006). Pantalan sends it all of them at once, on each change and each
// time it connects: the Node agent keeps them in memory only.

// serve has the first Node's proxy route each of app's serving Domains
// that's on to upstream and each redirect that's on to its target, and
// remembers that it serves app, then returns the serving hostnames it
// routed. A Domain that's off gets no route. The caller holds changing.
func (s *Serving) serve(app domain.App, upstream string) (hostnames []string) {
	s.set(app.ID, liveRoute{node: domain.FirstNodeID, upstream: upstream})
	for _, dom := range app.Domains {
		if !dom.Enabled {
			continue
		}
		if !dom.Serves() {
			s.deps.Router.SetRedirect(dom.Hostname, dom.RedirectTo)
			continue
		}
		s.deps.Router.SetRoute(dom.Hostname, app.ID, upstream)
		hostnames = append(hostnames, dom.Hostname)
	}
	return hostnames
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
// caller holds changing.
func (s *Serving) pushDomains(ctx context.Context, node string) {
	if domain.IsFirstNode(node) || s.deps.Nodes == nil || !s.deps.Nodes.Connected(node) {
		return
	}
	table, err := s.nodeDomains(ctx, node)
	var link NodeLink
	if err == nil {
		link, err = s.deps.Nodes.link(node)
	}
	if err == nil {
		sendCtx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
		err = link.ServeDomains(sendCtx, table)
		cancel()
	}
	if err != nil {
		s.deps.Log.Warn("send an App Node its Domains", "node", node, "err", err)
	}
}

// nodeDomains is every Domain added App Node node serves (Node): those
// of the Apps live there, routed, and those of the Apps not live
// anywhere whose Project is there, for their Certificates only. The
// caller holds changing.
func (s *Serving) nodeDomains(ctx context.Context, node string) ([]NodeDomain, error) {
	apps, err := s.deps.Apps.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	table := []NodeDomain{}
	for _, app := range apps {
		if s.Node(ctx, app) != node {
			continue
		}
		live, ok := s.route(app.ID)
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
	d.deps.Serving.Reached(ctx, id, func(appID string) (string, error) { return d.refreshUpstream(ctx, appID, id) })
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
