package service

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// firewallReadTimeout is how long reading a Firewall may take: ufw waits
// for whoever else runs it.
const firewallReadTimeout = 30 * time.Second

// Firewall is one Node's Firewall: the root helper's on the Node Pantalan
// is installed on, a Node agent's link's (NodeLink) on an added one.
type Firewall interface {
	// ReadFirewall asks the Node each time: Pantalan keeps no copy (ADR
	// 0021).
	ReadFirewall(ctx context.Context) (domain.Firewall, error)
}

// FirewallService reaches each Node's Firewall by the Node's ID.
type FirewallService struct {
	nodes *NodeService
	first Firewall
}

// NewFirewallService reaches the Firewall of the Node Pantalan is
// installed on through first.
func NewFirewallService(nodes *NodeService, first Firewall) *FirewallService {
	return &FirewallService{nodes: nodes, first: first}
}

// reach is Node id's Firewall, whatever the Node's role: the Build Node
// has one too, and isn't behind AppNodes (ADR 0020). An added Node whose
// Node agent isn't connected fails at once (ErrNotConnected).
func (s *FirewallService) reach(ctx context.Context, id string) (Firewall, error) {
	n, err := s.nodes.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if n.Added() {
		return s.nodes.link(id)
	}
	return s.first, nil
}

// Read reads Node id's Firewall.
func (s *FirewallService) Read(ctx context.Context, id string) (domain.Firewall, error) {
	fw, err := s.reach(ctx, id)
	if err != nil {
		return domain.Firewall{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, firewallReadTimeout)
	defer cancel()
	return fw.ReadFirewall(ctx)
}
