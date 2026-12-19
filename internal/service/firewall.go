package service

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// firewallReadTimeout is how long reading a Firewall may take: ufw waits
// for whoever else runs it.
const firewallReadTimeout = 30 * time.Second

// firewallChangeTimeout is how long a change to a Firewall is waited for,
// the one before it included. A change that has begun isn't cut off by it.
const firewallChangeTimeout = 2 * time.Minute

// Firewall is one Node's Firewall: the root helper's on the Node Pantalan
// is installed on, a Node agent's link's (NodeLink) on an added one.
type Firewall interface {
	// ReadFirewall asks the Node each time: Pantalan keeps no copy (ADR
	// 0021).
	ReadFirewall(ctx context.Context) (domain.Firewall, error)
	// OpenPort adds p's rule. Changes to one Firewall run one at a time,
	// and one that has begun goes on to its end whatever happens to ctx.
	OpenPort(ctx context.Context, p domain.PortRule) error
	// EditRule makes the rule with ID id into p's, as OpenPort adds one:
	// the new rule is there before the old one goes. It returns
	// domain.ErrNotFound when there is no such rule any more, and
	// domain.ErrConflict when it can't be edited so, as when that would
	// close or limit a Required port.
	EditRule(ctx context.Context, id string, p domain.PortRule) error
	// CloseRule deletes the rule with ID id, as OpenPort adds one. It
	// returns domain.ErrNotFound when there is no such rule any more, and
	// domain.ErrConflict when it opens a Required port.
	CloseRule(ctx context.Context, id string) error
	// TurnOn begins to turn it on, first installing ufw if it is missing
	// and opening the Required ports and SSH, and returns before that has
	// ended: reading the Firewall says how it goes. It returns
	// domain.ErrConflict when that could break the Node. One that is on
	// stays as it is.
	TurnOn(ctx context.Context) error
	// TurnOff turns it off and keeps its rules.
	TurnOff(ctx context.Context) error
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

// OpenPort opens p in Node id's Firewall.
func (s *FirewallService) OpenPort(ctx context.Context, id string, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.OpenPort(ctx, p) })
}

// EditRule makes the rule with ID rule of Node id's Firewall into p's.
func (s *FirewallService) EditRule(ctx context.Context, id, rule string, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.EditRule(ctx, rule, p) })
}

// CloseRule deletes the rule with ID rule from Node id's Firewall.
func (s *FirewallService) CloseRule(ctx context.Context, id, rule string) error {
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.CloseRule(ctx, rule) })
}

// TurnOn begins to turn Node id's Firewall on.
func (s *FirewallService) TurnOn(ctx context.Context, id string) error {
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.TurnOn(ctx) })
}

// TurnOff turns Node id's Firewall off.
func (s *FirewallService) TurnOff(ctx context.Context, id string) error {
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.TurnOff(ctx) })
}

func (s *FirewallService) change(ctx context.Context, id string, do func(context.Context, Firewall) error) error {
	fw, err := s.reach(ctx, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, firewallChangeTimeout)
	defer cancel()
	return do(ctx, fw)
}
