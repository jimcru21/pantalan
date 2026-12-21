package service

import "context"

// NodeSecurity reaches the Firewall and SSH settings of any Node, including
// the Build Node, which isn't behind AppNodes (ADR 0020).
type NodeSecurity struct {
	nodes *NodeService
	first securityAdapters
}

type securityAdapters struct {
	firewall   Firewall
	signIn     SSHSignIn
	protection SSHProtection
}

func NewNodeSecurity(nodes *NodeService, firewall Firewall, signIn SSHSignIn, protection SSHProtection) *NodeSecurity {
	return &NodeSecurity{nodes: nodes, first: securityAdapters{firewall, signIn, protection}}
}

func (s *NodeSecurity) reach(ctx context.Context, id string) (securityAdapters, error) {
	n, err := s.nodes.Get(ctx, id)
	if err != nil {
		return securityAdapters{}, err
	}
	if !n.Added() {
		return s.first, nil
	}
	link, err := s.nodes.link(id)
	if err != nil {
		return securityAdapters{}, err
	}
	return securityAdapters{link, link, link}, nil
}
