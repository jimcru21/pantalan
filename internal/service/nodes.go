package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// NodeService keeps the Nodes and the links of their Node agents. The
// Node Pantalan is installed on can't be removed.
type NodeService struct {
	nodes NodeRepository

	mu    sync.Mutex
	links map[string]NodeLink // by Node ID, while its Node agent is connected
}

func NewNodeService(nodes NodeRepository) *NodeService {
	return &NodeService{nodes: nodes, links: map[string]NodeLink{}}
}

func (s *NodeService) List(ctx context.Context) ([]domain.Node, error) {
	return s.nodes.ListNodes(ctx)
}

// Get returns domain.ErrNotFound when there is no Node with ID id.
func (s *NodeService) Get(ctx context.Context, id string) (domain.Node, error) {
	return s.nodes.GetNode(ctx, id)
}

// AddBuildNode stores a new Build Node and returns it with the secret its
// Node agent proves itself with: random, made for this Node, and kept
// only as its SHA-256. Setup writes it to the Node.
func (s *NodeService) AddBuildNode(ctx context.Context) (domain.Node, string, error) {
	n := domain.Node{ID: domain.NewID(), Role: domain.NodeRoleBuild, State: domain.NodeReady}
	secret, err := s.add(ctx, n)
	return n, secret, err
}

// add stores n with a new secret, and returns the secret.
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
	return s.nodes.NodeBySecret(ctx, secretSHA256(secret))
}

// Connect records that the Node agent of Node id is connected over link,
// reporting hostname, until link is done. A link it had before is closed.
func (s *NodeService) Connect(ctx context.Context, id, hostname string, link NodeLink) error {
	if err := s.nodes.SetNodeHostname(ctx, id, hostname); err != nil {
		return err
	}
	s.mu.Lock()
	old := s.links[id]
	s.links[id] = link
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go func() {
		<-link.Done()
		s.mu.Lock()
		if s.links[id] == link {
			delete(s.links, id)
		}
		s.mu.Unlock()
	}()
	return nil
}

// Connected reports whether Node id's Node agent is connected.
func (s *NodeService) Connected(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.links[id]
	return ok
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

// Read is what Node id's Node agent reads of its Node now; see NodeLink.
func (s *NodeService) Read(ctx context.Context, id string) (NodeAgentReading, error) {
	link, err := s.link(id)
	if err != nil {
		return NodeAgentReading{}, err
	}
	return link.Read(ctx)
}

// Status is added Node n's status, by the first Node's rule on what its
// Node agent reads of it now, with that reading; grey while it is being
// set up, and can't be reached while its Node agent isn't connected or
// doesn't answer.
func (s *NodeService) Status(ctx context.Context, n domain.Node) (NodeStatus, NodeAgentReading) {
	if n.State == domain.NodeSettingUp {
		return NodeStatus{Level: NodeOff, Reasons: []string{"Setting up"}}, NodeAgentReading{}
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

func (s *NodeService) link(id string) (NodeLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	link, ok := s.links[id]
	if !ok {
		return nil, fmt.Errorf("Node %s can't be reached: its Node agent isn't connected", id)
	}
	return link, nil
}

// Remove removes added Node id with its secret and its Usage, and tells
// its Node agent, if connected, to take itself off the Node. Builds take
// it into account from the next Deployment; those running end on their
// own. A Node that can't be reached is removed all the same. Remove
// refuses the App Node, the Node Pantalan is installed on, and a Node
// being set up.
func (s *NodeService) Remove(ctx context.Context, id string) error {
	n, err := s.nodes.GetNode(ctx, id)
	if err != nil {
		return err
	}
	if n.Role == domain.NodeRoleApp {
		return fmt.Errorf("%w: the Node Pantalan is installed on can't be removed", domain.ErrConflict)
	}
	if n.State == domain.NodeSettingUp {
		return fmt.Errorf("%w: %s is being set up; remove it once its setup has ended", domain.ErrConflict, nodeName(n))
	}
	if err := s.nodes.DeleteNode(ctx, id); err != nil {
		return err
	}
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

// secretSHA256 is what is kept of a Node's secret. A secret is random
// and long, so a plain hash is as good as a slow one.
func secretSHA256(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
