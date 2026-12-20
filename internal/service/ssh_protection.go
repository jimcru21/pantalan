package service

import (
	"context"
	"net/netip"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type SSHProtection interface {
	SSHProtection(context.Context, domain.SSHProtectionAction, netip.Addr) domain.SSHProtection
}

func (s *NodeService) SSHProtection(ctx context.Context, id string, first SSHProtection, action domain.SSHProtectionAction, ip netip.Addr) (domain.SSHProtection, error) {
	n, err := s.Get(ctx, id)
	if err != nil {
		return domain.SSHProtection{}, err
	}
	protection := first
	if n.Added() {
		link, err := s.link(id)
		if err != nil {
			return domain.SSHProtection{State: domain.SSHProtectionUnavailable}, nil
		}
		protection = link
	}
	if protection == nil {
		return domain.SSHProtection{State: domain.SSHProtectionUnavailable}, nil
	}
	wait := 5 * time.Second
	if action != domain.SSHProtectionRead {
		wait = (domain.SSHProtectionTimeout + 15) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return protection.SSHProtection(ctx, action, ip), nil
}
