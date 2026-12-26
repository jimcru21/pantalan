package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"

	"github.com/pantalan/pantalan/internal/domain"
)

// ProjectStream dials a named container through its own Project bridge.
type ProjectStream func(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error)

func (a *AppNodes) streamProject(ctx context.Context, project, node, container string, port int) (io.ReadWriteCloser, error) {
	target, err := a.Reach(node)
	if err != nil {
		return nil, err
	}
	return target.StreamProject(ctx, project, container, port)
}

// AppNode is an App Node as the modules use it, the same way whichever
// Node it is (ADR 0020): localNode is the Node Pantalan is installed on,
// and linkNode an added one, reached through its Node agent's link. What
// Pantalan comes to do on an App Node is a method here and on both.
type AppNode interface {
	VolumeCaptureNode
	VolumeCaptureArtifacts
	VolumeSetNode
	// Docker is its Docker, given even while it can't be reached; an error
	// when an added App Node's couldn't be made.
	Docker() (NodeDocker, error)
	// TakeImage has its Docker hold image, built into the first Node's,
	// saying so in logs, where the App Node is called name.
	TakeImage(ctx context.Context, name, image string, logs io.Writer) error
	// WaitHealthy waits until upstream, on its loopback, answers HTTP
	// (HealthChecker).
	WaitHealthy(ctx context.Context, upstream string) error
	// DialLoopback opens a connection to upstream, on its loopback, which
	// lasts until it is closed; ctx only dials it.
	DialLoopback(ctx context.Context, upstream string) (net.Conn, error)
	// StreamProject connects to a container through its Project bridge.
	StreamProject(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error)
	// TakeTraffic takes the Traffic its proxy counted (TrafficCounter).
	TakeTraffic(ctx context.Context) (map[string]Traffic, error)
	// ReadHTTPAccessLog reads only the given capture session ("" checks that capture is off).
	ReadHTTPAccessLog(ctx context.Context, app, session string) (HTTPAccessLogSnapshot, error)
	// SyncHTTPAccessApps replaces capture membership, purging absent or replaced sessions.
	SyncHTTPAccessApps(ctx context.Context, sessions map[string]string) error
	// PublicIP is its Public IP, "" while it is unknown; ask it through
	// AppNodes.PublicIP.
	PublicIP(ctx context.Context) string
	// ServeDomains has its proxy serve table, all the Domains it serves,
	// in place of the table before. The caller hands over one at a time.
	ServeDomains(ctx context.Context, table []NodeDomain) error
	// SyncAppBans optionally installs a route table only after applying its ban policies.
	SyncAppBans(ctx context.Context, change AppBanSync) (map[string]domain.AppBanReport, appBanSession, error)
	// Certificates are its own (ADR 0006): requested, held and forgotten
	// there.
	Certificates
}

// NodeDocker is an App Node's Docker as the services use it: the
// Runtime its containers run in, and what reads their Logs and Usage.
type NodeDocker struct {
	RecoveryInventory func(context.Context) (domain.RecoveryInventory, error)
	RestoreContainer  func(context.Context, string) (VolumeRestoreContainer, error)
	RestoreSpace      func(context.Context) (VolumeRestoreSpace, error)
	Runtime           Runtime
	Containers        ContainerLogs
	ImageDocker       func() (ImageDocker, error)
	// Usage reads its containers' Usage (ReadContainers); the Node's own
	// comes from elsewhere.
	Usage UsageReader
	// SyncPrivateRelays changes the private TCP endpoints on this Node's Docker bridges.
	SyncPrivateRelays func(ctx context.Context, project string, desired []PrivateRelay) error
}

func (d NodeDocker) readRecoveryInventory(ctx context.Context) (domain.RecoveryInventory, error) {
	if d.RecoveryInventory == nil {
		return domain.RecoveryInventory{}, ErrNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return d.RecoveryInventory(ctx)
}

// shortUsage gives up reading all of an App Node's containers after
// nodeReadTimeout, on the first Node too: one whose Docker is slow can't
// hold up the minute's points of the others.
type shortUsage struct{ UsageReader }

func (u shortUsage) ReadContainers(ctx context.Context) ([]ContainerUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return u.UsageReader.ReadContainers(ctx)
}

// AppNodes is the lookup of an App Node: the one place that picks
// between the Node Pantalan is installed on and an added one.
type AppNodes struct {
	nodes       *NodeService
	local       localNode
	addedDocker func(id string) (NodeDocker, error)
	log         *slog.Logger

	mu             sync.Mutex
	made           map[string]NodeDocker // added App Nodes', by Node ID
	privateBridges sync.Map              // Node ID -> *sync.Mutex
}

// lockPrivateBridges serializes relay reconciliation with Project bridge removal.
func (a *AppNodes) lockPrivateBridges(node string) func() {
	state, ok := a.privateBridges.Load(node)
	if !ok {
		state, _ = a.privateBridges.LoadOrStore(node, new(sync.Mutex))
	}
	mu := state.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

type AppNodeDeps struct {
	// Nodes keep the links an added App Node is reached through.
	Nodes *NodeService
	// Docker, Health, Router (its proxy), PublicIP and Certificates are
	// the first Node's, which its adapter is built from; a nil PublicIP is
	// unknown.
	Docker        NodeDocker
	Health        HealthChecker
	Router        Router
	PublicIP      interface{ IP() string }
	Certificates  Certificates
	ProjectStream ProjectStream
	VolumeCapture VolumeCaptureNode
	VolumeSets    VolumeSetNode
	// AddedDocker makes added App Node id's Docker, once per Node.
	AddedDocker func(id string) (NodeDocker, error)
	Log         *slog.Logger
}

func NewAppNodes(deps AppNodeDeps) *AppNodes {
	deps.Docker.Usage = shortUsage{deps.Docker.Usage}
	return &AppNodes{
		nodes: deps.Nodes,
		local: localNode{
			docker: deps.Docker, health: deps.Health, router: deps.Router, publicIP: deps.PublicIP,
			Certificates: deps.Certificates, projectStream: deps.ProjectStream, volumeCapture: deps.VolumeCapture, volumeSets: deps.VolumeSets,
		},
		addedDocker: deps.AddedDocker, log: deps.Log, made: map[string]NodeDocker{},
	}
}

// Reach is App Node id, "" being the first Node. An added App Node whose
// Node agent isn't connected fails at once (ErrNotConnected, its only
// error). It asks neither the database nor the Node, so it may be called
// with a lock held.
func (a *AppNodes) Reach(id string) (AppNode, error) {
	if !domain.IsFirstNode(id) {
		if _, err := a.nodes.link(id); err != nil {
			return nil, err
		}
	}
	return a.adapter(id), nil
}

// adapter is App Node id's, whether or not it can be reached.
func (a *AppNodes) adapter(id string) AppNode {
	if domain.IsFirstNode(id) {
		return a.local
	}
	return linkNode{appNodes: a, id: id}
}

// PublicIP is App Node id's Public IP, "" while it is unknown. Unlike
// what Reach gives, it is asked of an added App Node whose Node agent
// isn't connected too: the one the Admin set counts all the same.
func (a *AppNodes) PublicIP(ctx context.Context, id string) string {
	return a.adapter(id).PublicIP(ctx)
}

type appBanSession struct {
	link      NodeLink
	reachable bool
}

func (a *AppNodes) banSession(id string) appBanSession {
	if domain.IsFirstNode(id) {
		return appBanSession{reachable: true}
	}
	link, err := a.nodes.link(id)
	return appBanSession{link: link, reachable: err == nil}
}

// awaitDocker is Docker once the added App Node's Node agent is connected
// and runs Pantalan's version; see NodeService.awaitAgent.
func (a *AppNodes) awaitDocker(ctx context.Context, id string, logs io.Writer) (domain.Node, NodeDocker, error) {
	if !domain.IsFirstNode(id) {
		n, err := a.nodes.Get(ctx, id)
		if err != nil {
			return domain.Node{}, NodeDocker{}, err
		}
		what := "the App Node " + n.Name
		if err := a.nodes.awaitAgent(ctx, n.ID, what, logs); err != nil {
			return domain.Node{}, NodeDocker{}, fmt.Errorf("%s can't be reached: %w", what, err)
		}
	}
	return a.Docker(ctx, id)
}

// Docker is App Node id, "" being the first Node, as it is stored, and
// its Docker. One that can't be reached (Reach) fails naming the Node;
// one that is gone is domain.ErrNotFound.
func (a *AppNodes) Docker(ctx context.Context, id string) (domain.Node, NodeDocker, error) {
	if domain.IsFirstNode(id) {
		id = domain.FirstNodeID
	}
	n, err := a.nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, NodeDocker{}, err
	}
	if n.Role != domain.NodeRoleApp {
		return domain.Node{}, NodeDocker{}, domain.InvalidField("node_id", fmt.Sprintf("%s is a Build Node", n.Name))
	}
	node, err := a.Reach(id)
	if err != nil {
		return domain.Node{}, NodeDocker{}, fmt.Errorf("the App Node %s can't be reached: %w", n.Name, ErrNotConnected)
	}
	d, err := node.Docker()
	if err != nil {
		return domain.Node{}, NodeDocker{}, fmt.Errorf("reach the App Node %s's Docker: %w", n.Name, err)
	}
	return n, d, nil
}

// sendImage has App Node node's Docker hold image, built into the first
// Node's (AppNode.TakeImage). One whose Node agent has gone meanwhile
// fails as the sending does.
func (a *AppNodes) sendImage(ctx context.Context, node domain.Node, image string, logs io.Writer) error {
	return a.adapter(node.ID).TakeImage(ctx, node.Name, image, logs)
}

// localNode is the App Node Pantalan is installed on: its ports, used
// from here.
type localNode struct {
	volumeCapture VolumeCaptureNode
	volumeSets    VolumeSetNode
	docker        NodeDocker
	health        HealthChecker
	router        Router
	projectStream ProjectStream
	publicIP      interface{ IP() string }
	Certificates
}

func (n localNode) Docker() (NodeDocker, error) { return n.docker, nil }

// TakeImage does nothing: the image is there already.
func (n localNode) TakeImage(context.Context, string, string, io.Writer) error { return nil }

func (n localNode) WaitHealthy(ctx context.Context, upstream string) error {
	return n.health.Wait(ctx, upstream)
}

func (n localNode) DialLoopback(ctx context.Context, upstream string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", upstream)
}

func (n localNode) StreamProject(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error) {
	if n.projectStream == nil {
		return nil, domain.ErrNotFound
	}
	return n.projectStream(ctx, project, container, port)
}

func (n localNode) TakeTraffic(context.Context) (map[string]Traffic, error) {
	return n.router.TakeTraffic(), nil
}

func (n localNode) PublicIP(context.Context) string {
	if n.publicIP == nil {
		return ""
	}
	return n.publicIP.IP()
}

// ServeDomains replaces the App routes. CertificateService serves the
// Certificates on this Node.
func (n localNode) ServeDomains(_ context.Context, table []NodeDomain) error {
	n.router.SetAppRoutes(table)
	return nil
}

func (n localNode) SyncAppBans(_ context.Context, change AppBanSync) (map[string]domain.AppBanReport, appBanSession, error) {
	reports, err := ApplyAppBanSync(n.router, change, n.router.SetAppRoutes)
	return reports, appBanSession{reachable: true}, err
}

// linkNode is added App Node id, reached through its Node agent's link
// as it is at each call: one made while the Node agent isn't connected
// fails at once (ErrNotConnected), but for Docker, which is given all the
// same and fails once used, and PublicIP, which is then the one the Admin
// set, or unknown. A short call is given up after nodeReadTimeout, set
// here (short, shortUsage) and by no caller. Waiting for an upstream,
// taking an image, and obtaining or requesting a Certificate may take
// long: they run until their caller's ctx ends. A connection to its
// loopback lasts until it is closed.
type linkNode struct {
	appNodes *AppNodes
	id       string
}

func (n linkNode) link() (NodeLink, error) { return n.appNodes.nodes.link(n.id) }

// short runs call, a short one, on the link, and gives it up after
// nodeReadTimeout.
func (n linkNode) short(ctx context.Context, call func(context.Context, NodeLink) error) error {
	link, err := n.link()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return call(ctx, link)
}

func (n linkNode) Docker() (NodeDocker, error) {
	a := n.appNodes
	a.mu.Lock()
	defer a.mu.Unlock()
	d, ok := a.made[n.id]
	if !ok {
		var err error
		if d, err = a.addedDocker(n.id); err != nil {
			return NodeDocker{}, err
		}
		d.Usage = shortUsage{d.Usage}
		a.made[n.id] = d
	}
	return d, nil
}

// TakeImage sends the image through Pantalan and the link, and takes it
// from the first Node.
func (n linkNode) TakeImage(ctx context.Context, name, image string, logs io.Writer) error {
	first := n.appNodes.local.docker.Runtime
	to, err := n.Docker()
	if err != nil {
		return fmt.Errorf("send the image to the App Node %s: %w", name, err)
	}
	fmt.Fprintf(logs, "==> sending the image to the App Node %s\n", name)
	start := time.Now()
	r, w := io.Pipe()
	saved := make(chan error, 1)
	go func() {
		err := first.SaveImage(ctx, image, w)
		w.CloseWithError(err)
		saved <- err
	}()
	var sent atomic.Int64
	err = to.Runtime.LoadImage(ctx, counted{r, &sent})
	r.CloseWithError(err) // a load that stopped early stops the save
	if err := errors.Join(<-saved, err); err != nil {
		return fmt.Errorf("send the image to the App Node %s: %w", name, err)
	}
	fmt.Fprintf(logs, "==> sending the image to the App Node %s took %s: %s\n", name,
		time.Since(start).Round(100*time.Millisecond), humanize.Bytes(uint64(sent.Load())))
	// A rollback builds again, so the first Node has no use for its copy.
	if err := first.RemoveImage(context.WithoutCancel(ctx), image); err != nil {
		n.appNodes.log.Warn("remove the image sent to an App Node", "image", image, "err", err)
	}
	return nil
}

func (n linkNode) WaitHealthy(ctx context.Context, upstream string) error {
	link, err := n.link()
	if err != nil {
		return err
	}
	return link.WaitHealthy(ctx, upstream)
}

func (n linkNode) StreamProject(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error) {
	link, err := n.appNodes.nodes.link(n.id)
	if err != nil {
		return nil, err
	}
	return link.StreamProject(ctx, project, container, port)
}

func (n linkNode) DialLoopback(ctx context.Context, upstream string) (net.Conn, error) {
	return n.appNodes.nodes.DialLoopback(ctx, n.id, upstream)
}

func (n linkNode) TakeTraffic(ctx context.Context) (taken map[string]Traffic, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) (err error) {
		taken, err = link.TakeTraffic(ctx)
		return err
	})
	return taken, err
}

// PublicIP is the one the Admin set, or else the one its Node agent
// reports: unknown while it isn't connected or replaces itself. Status
// gives the reading up after nodeReadTimeout.
func (n linkNode) PublicIP(ctx context.Context) string {
	nodes := n.appNodes.nodes
	node, err := nodes.Get(ctx, n.id)
	if err != nil {
		return ""
	}
	_, read := nodes.Status(ctx, node)
	return cmp.Or(node.PublicIPOverride, read.PublicIP)
}

// For Recovery Mode's surviving agents: Pantalan owns the first Node's
// table, but may not replace an added Node's unrelated survivor routes.
func (a *AppNodes) withdrawRemoteAppDomains(ctx context.Context, node, app string) error {
	return (linkNode{appNodes: a, id: node}).short(ctx, func(ctx context.Context, link NodeLink) error {
		return link.WithdrawAppDomains(ctx, app)
	})
}

func (n linkNode) ServeDomains(ctx context.Context, table []NodeDomain) error {
	return n.short(ctx, func(ctx context.Context, link NodeLink) error { return link.ServeDomains(ctx, table) })
}

func (n linkNode) SyncAppBans(ctx context.Context, change AppBanSync) (reports map[string]domain.AppBanReport, session appBanSession, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) error {
		session = appBanSession{link: link, reachable: true}
		p, ok := link.(interface {
			SyncAppBans(context.Context, AppBanSync) (map[string]domain.AppBanReport, error)
		})
		if !ok {
			return ErrAppBanUpgrade
		}
		reports, err = p.SyncAppBans(ctx, change)
		return err
	})
	return
}

func (n linkNode) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	link, err := n.link()
	if err != nil {
		return time.Time{}, err
	}
	return link.Obtain(ctx, hostname, authority)
}

func (n linkNode) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (expires time.Time, held bool, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) (err error) {
		expires, held, err = link.Held(ctx, hostname, authority)
		return err
	})
	return expires, held, err
}

func (n linkNode) Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) ([]byte, error) {
	link, err := n.link()
	if err != nil {
		return nil, err
	}
	return link.Request(ctx, hostname, authority)
}

func (n linkNode) Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (expires time.Time, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) (err error) {
		expires, err = link.Install(ctx, hostname, authority, chain)
		return err
	})
	return expires, err
}

func (n linkNode) Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (serial string, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) (err error) {
		serial, err = link.Discard(ctx, hostname, authority)
		return err
	})
	return serial, err
}

func (n linkNode) Forget(ctx context.Context, hostname string) error {
	return n.short(ctx, func(ctx context.Context, link NodeLink) error { return link.Forget(ctx, hostname) })
}
