package service

import (
	"context"

	"github.com/pantalan/pantalan/internal/domain"
)

// Firewall is one Node's Firewall.
type Firewall interface {
	// Read asks the Node each time: Pantalan keeps no copy (ADR 0021).
	Read(ctx context.Context) (domain.Firewall, error)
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

// Read reads Node id's Firewall. Only the Node Pantalan is installed on
// has one Pantalan can read; an added Node's is unavailable.
func (s *FirewallService) Read(ctx context.Context, id string) (domain.Firewall, error) {
	n, err := s.nodes.Get(ctx, id)
	if err != nil {
		return domain.Firewall{}, err
	}
	if n.Added() {
		return domain.EmptyFirewall(domain.FirewallUnavailable), nil
	}
	return s.first.Read(ctx)
}
