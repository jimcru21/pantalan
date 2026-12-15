package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// An added App Node's Node agent serves the Domains of the Apps live on
// it with a proxy of its own, and gets their Certificates there (ADR
// 0006). Pantalan sends it all of them at once, on each change and each
// time it connects: the Node agent keeps them in memory only.

// OnConnect has f hear of each Node agent that connects, by its Node's
// ID, once its link is up. Call it before any connects.
func (s *NodeService) OnConnect(f func(id string)) {
	s.connected = append(s.connected, f)
}

// WhileConnected has f run each time a Node agent connects, by its
// Node's ID, with a context that ends once its link drops or the Node
// is removed. Call it before any connects.
func (s *NodeService) WhileConnected(f func(ctx context.Context, id string)) {
	s.whileConnected = append(s.whileConnected, f)
}

// ServeDomains has added App Node id's proxy serve table; see NodeLink.
func (s *NodeService) ServeDomains(ctx context.Context, id string, table []NodeDomain) error {
	link, err := s.link(id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.ServeDomains(ctx, table)
}

// TakeTraffic takes the Traffic added App Node id's proxy counted; see
// NodeLink.
func (s *NodeService) TakeTraffic(ctx context.Context, id string) (map[string]Traffic, error) {
	link, err := s.link(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.TakeTraffic(ctx)
}

// WaitHealthy waits, on added App Node id, until upstream answers HTTP.
func (s *NodeService) WaitHealthy(ctx context.Context, id, upstream string) error {
	link, err := s.link(id)
	if err != nil {
		return err
	}
	return link.WaitHealthy(ctx, upstream)
}

// certificates are added App Node id's Certificates, reached through its
// Node agent's link while it is connected.
type nodeCertificates struct {
	nodes *NodeService
	id    string
}

func (c nodeCertificates) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return time.Time{}, err
	}
	return link.Obtain(ctx, hostname, authority)
}

func (c nodeCertificates) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return time.Time{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Held(ctx, hostname, authority)
}

func (c nodeCertificates) Forget(ctx context.Context, hostname string) error {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Forget(ctx, hostname)
}

// liveRoute is where an App's Domains route: its live Deployment's
// upstream, on App Node node.
type liveRoute struct {
	node, upstream string
}

// onFirst reports whether the route is the first Node's proxy's.
func (l liveRoute) onFirst() bool { return l.node == "" || l.node == domain.FirstNodeID }

// pushDomains sends added App Node node's proxy every Domain it serves.
// One that isn't connected gets them when it connects (Reached). The
// caller holds routing.
func (d *Deployer) pushDomains(ctx context.Context, node string) {
	if (liveRoute{node: node}).onFirst() || d.deps.Nodes == nil || !d.deps.Nodes.Connected(node) {
		return
	}
	table, err := d.nodeDomains(ctx, node)
	if err == nil {
		err = d.deps.Nodes.ServeDomains(ctx, node, table)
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

// waitHealthy waits until dep's upstream answers HTTP: on the first Node
// from here, and on an added App Node by its Node agent, since the
// upstream is on that Node's loopback.
func (d *Deployer) waitHealthy(ctx context.Context, dep domain.Deployment) error {
	if onFirstNode(dep) {
		return d.deps.Health.Wait(ctx, dep.Upstream)
	}
	if d.deps.Nodes == nil {
		return errors.New("no App Node to check its health on")
	}
	return d.deps.Nodes.WaitHealthy(ctx, dep.NodeID, dep.Upstream)
}
