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
	// TurnOn installs ufw if needed, opens the Required ports and SSH,
	// then enables ufw. Once started it finishes even if ctx is canceled.
	// Reading the Firewall meanwhile shows progress. It returns
	// domain.ErrConflict when enabling could break the Node.
	TurnOn(ctx context.Context) error
	// TurnOff turns it off and keeps its rules.
	TurnOff(ctx context.Context) error
	ChangeDockerProtection(context.Context, domain.DockerProtectionChange) error
}

// ReadFirewall reads Node id's Firewall.
func (s *NodeSecurity) ReadFirewall(ctx context.Context, id string) (domain.Firewall, error) {
	node, err := s.reach(ctx, id)
	if err != nil {
		return domain.Firewall{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, firewallReadTimeout)
	defer cancel()
	return node.firewall.ReadFirewall(ctx)
}

// OpenPort opens p in Node id's Firewall.
func (s *NodeSecurity) OpenPort(ctx context.Context, id string, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.OpenPort(ctx, p) })
}

// EditRule makes the rule with ID rule of Node id's Firewall into p's.
func (s *NodeSecurity) EditRule(ctx context.Context, id, rule string, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.EditRule(ctx, rule, p) })
}

// CloseRule deletes the rule with ID rule from Node id's Firewall.
func (s *NodeSecurity) CloseRule(ctx context.Context, id, rule string) error {
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.CloseRule(ctx, rule) })
}

// TurnFirewallOn turns Node id's Firewall on, including waiting for apt if needed.
func (s *NodeSecurity) TurnFirewallOn(ctx context.Context, id string) error {
	node, err := s.reach(ctx, id)
	if err != nil {
		return err
	}
	return node.firewall.TurnOn(ctx)
}

// TurnFirewallOff turns Node id's Firewall off.
func (s *NodeSecurity) TurnFirewallOff(ctx context.Context, id string) error {
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.TurnOff(ctx) })
}

func (s *NodeSecurity) ChangeDockerProtection(ctx context.Context, id string, req domain.DockerProtectionChange) error {
	if err := req.Validate(); err != nil {
		return err
	}
	return s.change(ctx, id, func(ctx context.Context, fw Firewall) error { return fw.ChangeDockerProtection(ctx, req) })
}

func (s *NodeSecurity) change(ctx context.Context, id string, do func(context.Context, Firewall) error) error {
	node, err := s.reach(ctx, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, firewallChangeTimeout)
	defer cancel()
	return do(ctx, node.firewall)
}
