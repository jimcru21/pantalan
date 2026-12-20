package service

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type SSHStatusReader interface {
	ReadSSHStatus(context.Context) domain.SSHStatus
}

// SSHStatus reads from the local root helper or the selected added Node.
func (s *NodeService) SSHStatus(ctx context.Context, id string, first SSHStatusReader) (domain.SSHStatus, error) {
	n, err := s.Get(ctx, id)
	if err != nil {
		return domain.SSHStatus{}, err
	}
	reader := first
	if n.Added() {
		link, err := s.link(id)
		if err == nil {
			reader = link
		} else {
			reader = nil
		}
	}
	if reader == nil {
		return domain.SSHStatus{State: domain.SSHUnavailable}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return reader.ReadSSHStatus(ctx), nil
}
