package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// NodeService keeps the Nodes and the links of their Node agents. The
// Node Pantalan is installed on can't be removed.
type NodeService struct {
	recoveryLink bool
	nodes        NodeRepository
	agents       NodeAgentVersion
	// A move keeps its old Node until the old route and container are retired.
	movesMu     sync.Mutex
	moveSources map[string]int

	mu               sync.Mutex
	links            map[string]NodeLink // by Node ID, while its Node agent is connected
	recoveryVersions map[string]string   // version reported on the authenticated recovery link
	// pending are the new secrets of the Nodes being set up again, by
	// Node ID, until their setup ends.
	pending map[string]*pendingSecret
	// replacing are the Node agents not on Pantalan's version, by Node
	// ID; changed closes when one of them changes.
	replacing map[string]*replacement
	changed   chan struct{}
	// turns has a Node refresh, and the replacement of the pinned
	// containers, run alone on their Node.
	turns *Turns
	// pinned are the Build Node's pinned containers; nil checks none.
	pinned PinnedContainers
	// refreshing are the Nodes a Node refresh runs or waits to run on, by
	// Node ID; refreshes has RunRefreshes run one the Admin started.
	refreshing map[string]bool
	refreshes  chan string
	// buildsRunning and buildsStarted are the builds running on the Build
	// Node now and those started there so far, which tell measure whether
	// builds overlapped.
	buildsRunning, buildsStarted int
	// linkSent and linkReceived are the bytes ServeBuildNodeDocker has
	// moved to and from the Build Node's Docker over its link.
	linkSent, linkReceived atomic.Int64
	// registryReceived are the bytes ServeBuildNodeRegistry has moved
	// from the Build Node's registry over its link.
	registryReceived atomic.Int64
	// pulls are the pulls from the Build Node's registry running on added
	// App Nodes.
	pulls map[*RegistryPull]struct{}
	// connected hears of each Node agent that connects; set before any
	// does.
	connected func(linked context.Context, id string)
	// linked ends, by Node ID, the context connected runs with.
	linked map[string]context.CancelFunc
}

// pendingSecret is the SHA-256 of a secret setup again wrote to a Node,
// and whether its Node agent has proved itself with it.
type pendingSecret struct {
	sha256 string
	proved bool
}

// NewNodeService keeps the Nodes; pinned are the Build Node's pinned
// containers, put back on their pins before a build there and by its
// Node refresh, nil for none. Both take their turn on the Node in turns.
func NewNodeService(nodes NodeRepository, agents NodeAgentVersion, pinned PinnedContainers, turns *Turns) *NodeService {
	if agents.After == nil {
		agents.After = time.After
	}
	return &NodeService{nodes: nodes, agents: agents, links: map[string]NodeLink{}, pending: map[string]*pendingSecret{}, replacing: map[string]*replacement{}, changed: make(chan struct{}), turns: turns, linked: map[string]context.CancelFunc{}, pinned: pinned, refreshing: map[string]bool{}, refreshes: make(chan string, 1), pulls: map[*RegistryPull]struct{}{}}
}

func (s *NodeService) List(ctx context.Context) ([]domain.Node, error) {
	return s.nodes.ListNodes(ctx)
}

// Get returns domain.ErrNotFound when there is no Node with ID id.
func (s *NodeService) Get(ctx context.Context, id string) (domain.Node, error) {
	return s.nodes.GetNode(ctx, id)
}

// Rename changes Node id's name and nothing else: nothing is
// redeployed, restarted or reconnected. The name is trimmed.
func (s *NodeService) Rename(ctx context.Context, id, name string) (domain.Node, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Node{}, domain.InvalidField("name", "name is required")
	}
	if err := s.nodes.RenameNode(ctx, id, name); err != nil {
		return domain.Node{}, err
	}
	return s.nodes.GetNode(ctx, id)
}

// add stores n with the secret its Node agent proves itself with, and
// returns the secret: random, made for this Node, and kept only as its
// SHA-256. Setup writes it to the Node.
func (s *NodeService) add(ctx context.Context, n domain.Node) (string, error) {
	secret := rand.Text()
	return secret, s.nodes.AddNode(ctx, n, secretSHA256(secret))
}

// Authenticate returns the Node whose secret secret is, or
// domain.ErrNotFound.
func (s *NodeService) Authenticate(ctx context.Context, secret string) (domain.Node, error) {
	if secret == "" {
		return domain.Node{}, fmt.Errorf("no secret: %w", domain.ErrNotFound)
	}
	sum := secretSHA256(secret)
	n, err := s.nodes.NodeBySecret(ctx, sum)
	if !errors.Is(err, domain.ErrNotFound) {
		return n, err
	}
	s.mu.Lock()
	id := ""
	for nodeID, p := range s.pending {
		if subtle.ConstantTimeCompare([]byte(p.sha256), []byte(sum)) == 1 {
			id = nodeID
		}
	}
	s.mu.Unlock()
	if id == "" {
		return domain.Node{}, err
	}
	return s.nodes.GetNode(ctx, id)
}

// newSecret makes Node id a new secret for its setup again to write.
// Its Node agent may prove itself with it, as with the old one, until
// the setup ends: setUp keeps it, dropNewSecret forgets it.
func (s *NodeService) newSecret(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recoveryLink && s.links[id] != nil {
		return ""
	}
	secret := rand.Text()
	s.pending[id] = &pendingSecret{sha256: secretSHA256(secret)}
	return secret
}

// connectedWithNewSecret reports whether Node id's Node agent is
// connected, having proved itself with its new secret.
func (s *NodeService) connectedWithNewSecret(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[id]
	_, ok := s.links[id]
	return ok && p != nil && p.proved
}

// setUp records that Node n, set up again, is ready at its addresses
// with its new secret: from then on the old one is refused.
func (s *NodeService) setUp(ctx context.Context, n domain.Node) error {
	s.mu.Lock()
	p := s.pending[n.ID]
	s.mu.Unlock()
	if p == nil {
		return fmt.Errorf("Node %s has no new secret", n.ID)
	}
	if err := s.nodes.SetUpNode(ctx, n, p.sha256); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.pending, n.ID)
	s.mu.Unlock()
	return nil
}

// dropNewSecret forgets Node id's new secret, which a failed setup again
// wrote, and drops a link its Node agent made with it.
func (s *NodeService) dropNewSecret(id string) {
	s.mu.Lock()
	p := s.pending[id]
	delete(s.pending, id)
	link := s.links[id]
	s.mu.Unlock()
	if p != nil && p.proved && link != nil {
		link.Close()
	}
}

// SetPublicIP sets added App Node id's Public IP to ip, an IPv4 address,
// in place of the one its Node agent reports; "" goes back to that one.
// The Node Pantalan is installed on keeps PANTALAN_PUBLIC_IP's.
func (s *NodeService) SetPublicIP(ctx context.Context, id, ip string) (domain.Node, error) {
	ip = strings.TrimSpace(ip)
	if addr, err := netip.ParseAddr(ip); ip != "" && (err != nil || !addr.Is4()) {
		return domain.Node{}, domain.InvalidField("public_ip", "give an IPv4 address, such as 203.0.113.7, or nothing to use the one its Node agent reports")
	}
	n, err := s.nodes.GetNode(ctx, id)
	switch {
	case err != nil:
		return domain.Node{}, err
	case !n.Added():
		return domain.Node{}, fmt.Errorf("%w: the Public IP of the Node Pantalan is installed on is set by PANTALAN_PUBLIC_IP", domain.ErrConflict)
	case n.Role != domain.NodeRoleApp:
		return domain.Node{}, fmt.Errorf("%w: only an App Node has a Public IP", domain.ErrConflict)
	}
	if err := s.nodes.SetNodePublicIP(ctx, id, ip); err != nil {
		return domain.Node{}, err
	}
	n.PublicIPOverride = ip
	return n, nil
}

// OnConnect has f run each time a Node agent connects, by its Node's
// ID, once its link is up, with a context that ends once its link drops
// or the Node is removed. Call it before any connects.
func (s *NodeService) OnConnect(f func(linked context.Context, id string)) {
	s.connected = f
}

// PreserveRecoveryLinks accepts authenticated reconnects without rewriting
// restored Node registrations or automatically replacing the Node agent.
func (s *NodeService) PreserveRecoveryLinks() {
	s.recoveryLink = true
	s.recoveryVersions = make(map[string]string)
}

// Connect records that the Node agent of Node id is connected over link,
// reporting hostname and version, until link is done. A link it had
// before is closed. One of another version than Pantalan's is sent
// Pantalan's binary to replace itself with.
func (s *NodeService) Connect(ctx context.Context, id, secret, hostname, version string, link NodeLink) error {
	if !s.recoveryLink {
		if err := s.nodes.SetNodeHostname(ctx, id, hostname); err != nil {
			return err
		}
	}
	s.mu.Lock()
	// Authentication precedes the HTTP upgrade. Don't let a stale handshake
	// replace a re-enrolled link, or count a non-link request as proof.
	if p := s.pending[id]; p != nil {
		proved := subtle.ConstantTimeCompare([]byte(p.sha256), []byte(secretSHA256(secret))) == 1
		if s.recoveryLink && !proved {
			s.mu.Unlock()
			return domain.ErrNotFound
		}
		p.proved = proved
	} else if s.recoveryLink {
		n, err := s.nodes.NodeBySecret(ctx, secretSHA256(secret))
		if err != nil || n.ID != id {
			s.mu.Unlock()
			return domain.ErrNotFound
		}
	}
	linked, unlinked := context.WithCancel(context.Background())
	old := s.links[id]
	s.links[id] = link
	if !s.recoveryLink {
		s.versionLocked(id, version, link)
	} else {
		s.recoveryVersions[id] = version
		if old := s.replacing[id]; old != nil {
			close(old.done)
			delete(s.replacing, id)
		}
		s.changedLocked()
	}
	if stop := s.linked[id]; stop != nil {
		stop()
	}
	s.linked[id] = unlinked
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if s.connected != nil {
		go s.connected(linked, id)
	}
	go func() {
		<-link.Done()
		unlinked()
		s.mu.Lock()
		if s.links[id] == link {
			delete(s.links, id)
			delete(s.recoveryVersions, id)
		}
		s.mu.Unlock()
	}()
	return nil
}

// CanPlaceApp reports whether n is eligible for a new App assignment.
func (s *NodeService) CanPlaceApp(n domain.Node) bool {
	return n.Role == domain.NodeRoleApp && n.State == domain.NodeReady && (!n.Added() || s.Connected(n.ID))
}

// SelectAppNode accepts an explicit eligible App Node, or the sole eligible
// App Node when the Admin left the choice empty.
func (s *NodeService) SelectAppNode(ctx context.Context, id string) (string, error) {
	if id == "" {
		nodes, err := s.List(ctx)
		if err != nil {
			return "", err
		}
		for _, n := range nodes {
			if !s.CanPlaceApp(n) {
				continue
			}
			if id != "" {
				return "", domain.InvalidField("node_id", "choose an App Node")
			}
			id = n.ID
		}
		if id == "" {
			return "", domain.InvalidField("node_id", "no App Node can be reached")
		}
		return id, nil
	}
	n, err := s.Get(ctx, id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return "", domain.InvalidField("node_id", fmt.Sprintf("no Node has ID %s", id))
	case err != nil:
		return "", err
	case n.Role != domain.NodeRoleApp:
		return "", domain.InvalidField("node_id", fmt.Sprintf("%s is a Build Node", n.Name))
	case n.State != domain.NodeReady:
		return "", domain.InvalidField("node_id", fmt.Sprintf("the App Node %s isn't ready", n.Name))
	case !s.CanPlaceApp(n):
		return "", domain.InvalidField("node_id", fmt.Sprintf("the App Node %s can't be reached: %s", n.Name, ErrNotConnected))
	default:
		return id, nil
	}
}

// Connected reports whether Node id's Node agent is connected.
func (s *NodeService) Connected(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.links[id]
	return ok
}

// LinkDone closes when the current authenticated link for id is lost.
func (s *NodeService) LinkDone(id string) (<-chan struct{}, error) {
	link, err := s.link(id)
	if err != nil {
		return nil, err
	}
	return link.Done(), nil
}

// DialDocker opens a connection to Node id's Docker through its Node
// agent; see NodeLink.
func (s *NodeService) DialDocker(ctx context.Context, id string) (io.ReadWriteCloser, error) {
	link, err := s.link(id)
	if err != nil {
		return nil, err
	}
	return link.DialDocker(ctx)
}

// DialLoopback opens a connection to upstream, an address on added Node
// id's loopback, through its Node agent; closing it ends it there too.
func (s *NodeService) DialLoopback(ctx context.Context, id, upstream string) (net.Conn, error) {
	_, port, err := net.SplitHostPort(upstream)
	if err != nil {
		return nil, err
	}
	link, err := s.link(id)
	if err != nil {
		return nil, err
	}
	// The connection outlives ctx, which only dials it.
	there, err := link.DialLoopback(context.WithoutCancel(ctx), port)
	if err != nil {
		return nil, err
	}
	here, conn := net.Pipe()
	go func() {
		io.Copy(there, conn)
		there.Close()
	}()
	go func() {
		io.Copy(conn, there)
		conn.Close()
	}()
	return here, nil
}

// Read is what Node id's Node agent reads of its Node now; see NodeLink.
func (s *NodeService) Read(ctx context.Context, id string) (NodeAgentReading, error) {
	link, err := s.link(id)
	if err != nil {
		return NodeAgentReading{}, err
	}
	return link.Read(ctx)
}

// Status is added Node n's status, by the first Node's rule on what its
// Node agent reads of it now, with that reading; setting up while it is
// being set up, grey while its Node agent replaces itself, and can't be reached while
// its Node agent isn't connected or doesn't answer, or failed to replace
// itself.
func (s *NodeService) Status(ctx context.Context, n domain.Node) (NodeStatus, NodeAgentReading) {
	if n.State == domain.NodeSettingUp {
		return NodeStatus{Level: NodeSettingUp, Reasons: []string{"Setting up"}}, NodeAgentReading{}
	}
	if st, ok := s.replacementStatus(n.ID); ok {
		return st, NodeAgentReading{}
	}
	if !s.Connected(n.ID) {
		return NodeStatus{Level: NodeUnreachable, Reasons: []string{"Its Node agent isn't connected"}}, NodeAgentReading{}
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	r, err := s.Read(ctx, n.ID)
	if err != nil {
		return NodeStatus{Level: NodeUnreachable, Reasons: []string{"Its Node agent doesn't answer: " + err.Error()}}, NodeAgentReading{}
	}
	return r.Node.Status(), r
}

// link is Node id's Node agent's, ErrNotConnected while it isn't
// connected.
func (s *NodeService) link(id string) (NodeLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	link, ok := s.links[id]
	if !ok {
		return nil, fmt.Errorf("Node %s can't be reached: %w", id, ErrNotConnected)
	}
	return link, nil
}

// Remove removes added Node id with its secret and its Usage, and tells
// its Node agent, if connected, to take itself off the Node. Builds take
// it into account from the next Deployment; those running end on their
// own. A Node that can't be reached is removed all the same. Remove
// refuses the Node Pantalan is installed on, a Node being set up, and App
// Nodes needed by assigned, live or pending workloads.
func (s *NodeService) Remove(ctx context.Context, id string) error {
	n, err := s.nodes.GetNode(ctx, id)
	if err != nil {
		return err
	}
	if !n.Added() {
		return fmt.Errorf("%w: the Node Pantalan is installed on can't be removed", domain.ErrConflict)
	}
	s.mu.Lock()
	_, again := s.pending[id]
	s.mu.Unlock()
	if n.State == domain.NodeSettingUp || again {
		return fmt.Errorf("%w: %s is being set up; remove it once its setup has ended", domain.ErrConflict, n.Name)
	}
	s.movesMu.Lock()
	if s.moveSources[id] != 0 {
		s.movesMu.Unlock()
		return fmt.Errorf("%w: %s is still serving an App Node move", domain.ErrConflict, n.Name)
	}
	err = s.nodes.DeleteNode(ctx, id)
	s.movesMu.Unlock()
	if err != nil {
		return err
	}
	// What runs while it is connected lets go of its Docker, which the
	// Node agent waits for before it takes itself off.
	s.mu.Lock()
	if stop := s.linked[id]; stop != nil {
		stop()
	}
	s.mu.Unlock()
	link, err := s.link(id)
	if err != nil {
		return nil // not connected: its Node agent is removed by hand
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	if err := link.Remove(ctx); err != nil {
		link.Close() // its secret is refused from now on
	}
	return nil
}

func (s *NodeService) keepMoveSource(node string) func() {
	s.movesMu.Lock()
	if s.moveSources == nil {
		s.moveSources = make(map[string]int)
	}
	s.moveSources[node]++
	s.movesMu.Unlock()
	return func() {
		s.movesMu.Lock()
		defer s.movesMu.Unlock()
		if s.moveSources[node]--; s.moveSources[node] == 0 {
			delete(s.moveSources, node)
		}
	}
}

// secretSHA256 is what is kept of a Node's secret. A secret is random
// and long, so a plain hash is as good as a slow one.
func secretSHA256(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
