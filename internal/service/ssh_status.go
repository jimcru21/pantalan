package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type SSHStatusReader interface {
	ReadSSHStatus(context.Context) domain.SSHStatus
}

type SSHChanger interface {
	ChangeSSH(context.Context, SSHChangeRequest) error
}

type SSHChangeRequest struct {
	Action   domain.SSHChangeAction `json:"action,omitempty"`
	Root     domain.SSHRestriction  `json:"root,omitempty"`
	Password domain.SSHRestriction  `json:"password,omitempty"`
	ID       string                 `json:"id,omitempty"`
}

func (r SSHChangeRequest) Validate() error {
	switch r.Action {
	case domain.SSHApply:
		if r.ID == "" && (r.Root == "") != (r.Password == "") {
			if r.Root == domain.SSHDisable || r.Root == domain.SSHRemoveRestriction ||
				r.Password == domain.SSHDisable || r.Password == domain.SSHRemoveRestriction {
				return nil
			}
		}
	case domain.SSHConfirm, domain.SSHRevert:
		if r.ID != "" && len(r.ID) <= 64 && r.Root == "" && r.Password == "" {
			return nil
		}
	}
	return fmt.Errorf("%w: invalid SSH sign-in change", domain.ErrInvalid)
}

func (s *NodeService) ChangeSSH(ctx context.Context, id string, first SSHStatusReader, req SSHChangeRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	link, err := s.sshNodeLink(ctx, id)
	if err != nil {
		return err
	}
	reader := first
	if link != nil {
		reader = link
	}
	changer, ok := reader.(SSHChanger)
	if !ok {
		return fmt.Errorf("%w: SSH sign-in settings unavailable", ErrNotConnected)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return changer.ChangeSSH(ctx, req)
}

// SSHChangeReply keeps a Node's refusal separate from a lost connection.
type SSHChangeReply struct {
	Error string `json:"error,omitempty"`
}

func (r SSHChangeReply) Err() error {
	if r.Error != "" {
		return &domain.FieldError{Kind: domain.ErrConflict, Msg: r.Error}
	}
	return nil
}

// SSHStatus reads from the local root helper or the selected added Node.
func (s *NodeService) SSHStatus(ctx context.Context, id string, first SSHStatusReader) (domain.SSHStatus, error) {
	link, err := s.sshNodeLink(ctx, id)
	if errors.Is(err, ErrNotConnected) {
		return domain.SSHStatus{State: domain.SSHUnavailable}, nil
	}
	if err != nil {
		return domain.SSHStatus{}, err
	}
	reader := first
	if link != nil {
		reader = link
	}
	if reader == nil {
		return domain.SSHStatus{State: domain.SSHUnavailable}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return reader.ReadSSHStatus(ctx), nil
}

// sshNodeLink returns nil for the first Node, which uses the local root helpers.
func (s *NodeService) sshNodeLink(ctx context.Context, id string) (NodeLink, error) {
	n, err := s.Get(ctx, id)
	if err != nil || !n.Added() {
		return nil, err
	}
	return s.link(id)
}
