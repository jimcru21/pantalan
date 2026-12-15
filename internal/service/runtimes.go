package service

import (
	"context"
	"fmt"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// NodeDocker is an App Node's Docker as the services use it: the
// Runtime its containers run in, and what reads their Logs and Usage.
type NodeDocker struct {
	Runtime    Runtime
	Containers ContainerLogs
	// Usage reads its containers' Usage (ReadContainers); the Node's own
	// comes from elsewhere.
	Usage UsageReader
}

// Runtimes are the App Nodes' Docker: the first Node's own, and each
// added App Node's, reached through its Node agent's link.
type Runtimes struct {
	nodes    *NodeService
	projects ProjectRepository
	local    NodeDocker
	added    func(id string) (NodeDocker, error)

	mu   sync.Mutex
	made map[string]NodeDocker // by Node ID
}

// NewRuntimes picks between local, the first Node's Docker, and those
// added makes, once per added App Node; projects say which a Project's.
func NewRuntimes(nodes *NodeService, projects ProjectRepository, local NodeDocker, added func(id string) (NodeDocker, error)) *Runtimes {
	return &Runtimes{nodes: nodes, projects: projects, local: local, added: added, made: map[string]NodeDocker{}}
}

// Project is the App Node the Project with ID projectID runs on, and its
// Docker; see Docker.
func (r *Runtimes) Project(ctx context.Context, projectID string) (domain.Node, NodeDocker, error) {
	p, err := r.projects.GetProject(ctx, projectID)
	if err != nil {
		return domain.Node{}, NodeDocker{}, err
	}
	return r.Docker(ctx, p.NodeID)
}

// On is App Node id, "" being the first Node, and its Runtime; see
// Docker.
func (r *Runtimes) On(ctx context.Context, id string) (domain.Node, Runtime, error) {
	n, d, err := r.Docker(ctx, id)
	return n, d.Runtime, err
}

// Docker is App Node id, "" being the first Node, and its Docker. An
// added App Node whose Node agent isn't connected fails at once, naming
// the Node (ErrNotConnected); one that is gone is domain.ErrNotFound.
func (r *Runtimes) Docker(ctx context.Context, id string) (domain.Node, NodeDocker, error) {
	if id == "" {
		id = domain.FirstNodeID
	}
	n, err := r.nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, NodeDocker{}, err
	}
	if !n.Added() {
		return n, r.local, nil
	}
	if !r.nodes.Connected(id) {
		return domain.Node{}, NodeDocker{}, fmt.Errorf("the App Node %s can't be reached: %w", n.Name, ErrNotConnected)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.made[id]
	if !ok {
		if d, err = r.added(id); err != nil {
			return domain.Node{}, NodeDocker{}, fmt.Errorf("reach the App Node %s's Docker: %w", n.Name, err)
		}
		r.made[id] = d
	}
	return n, d, nil
}

// onFirstNode reports whether dep ran on the Node Pantalan is installed
// on: its upstream is on this Node's loopback.
func onFirstNode(dep domain.Deployment) bool {
	return dep.NodeID == "" || dep.NodeID == domain.FirstNodeID
}
