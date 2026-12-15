package service

import (
	"context"
	"fmt"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// Runtimes are the App Nodes' Runtimes: the first Node's own, and each
// added App Node's, its Docker reached through its Node agent's link.
type Runtimes struct {
	nodes *NodeService
	local Runtime
	added func(id string) (Runtime, error)

	mu   sync.Mutex
	made map[string]Runtime // by Node ID
}

// NewRuntimes picks between local, the first Node's Runtime, and those
// added makes, once per added App Node.
func NewRuntimes(nodes *NodeService, local Runtime, added func(id string) (Runtime, error)) *Runtimes {
	return &Runtimes{nodes: nodes, local: local, added: added, made: map[string]Runtime{}}
}

// On is App Node id, "" being the first Node, and its Runtime. An added
// App Node whose Node agent isn't connected fails at once, naming the
// Node (ErrNotConnected); one that is gone is domain.ErrNotFound.
func (r *Runtimes) On(ctx context.Context, id string) (domain.Node, Runtime, error) {
	if id == "" {
		id = domain.FirstNodeID
	}
	n, err := r.nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, nil, err
	}
	if !n.Added() {
		return n, r.local, nil
	}
	if !r.nodes.Connected(id) {
		return domain.Node{}, nil, fmt.Errorf("the App Node %s can't be reached: %w", n.Name, ErrNotConnected)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.made[id]
	if !ok {
		if rt, err = r.added(id); err != nil {
			return domain.Node{}, nil, fmt.Errorf("reach the App Node %s's Docker: %w", n.Name, err)
		}
		r.made[id] = rt
	}
	return n, rt, nil
}

// onFirstNode reports whether dep ran on the Node Pantalan is installed
// on: its upstream is on this Node's loopback.
func onFirstNode(dep domain.Deployment) bool {
	return dep.NodeID == "" || dep.NodeID == domain.FirstNodeID
}
