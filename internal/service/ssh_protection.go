package service

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type SSHProtection interface {
	SSHProtection(context.Context, domain.SSHProtectionAction, netip.Addr) domain.SSHProtection
}

func (s *NodeSecurity) SSHProtection(ctx context.Context, id string, action domain.SSHProtectionAction, ip netip.Addr) (domain.SSHProtection, error) {
	node, err := s.reach(ctx, id)
	if errors.Is(err, ErrNotConnected) {
		return domain.SSHProtection{State: domain.SSHProtectionUnavailable}, nil
	}
	if err != nil {
		return domain.SSHProtection{}, err
	}
	if node.protection == nil {
		return domain.SSHProtection{State: domain.SSHProtectionUnavailable}, nil
	}
	wait := 5 * time.Second
	if action != domain.SSHProtectionRead {
		wait = (domain.SSHProtectionTimeout + 15) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return node.protection.SSHProtection(ctx, action, ip), nil
}
