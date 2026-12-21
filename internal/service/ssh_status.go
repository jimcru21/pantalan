package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type SSHSignIn interface {
	ReadSSHStatus(context.Context) domain.SSHStatus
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

func (s *NodeSecurity) ChangeSSH(ctx context.Context, id string, req SSHChangeRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	node, err := s.reach(ctx, id)
	if err != nil {
		return err
	}
	if node.signIn == nil {
		return fmt.Errorf("%w: SSH sign-in settings unavailable", ErrNotConnected)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return node.signIn.ChangeSSH(ctx, req)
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
func (s *NodeSecurity) SSHStatus(ctx context.Context, id string) (domain.SSHStatus, error) {
	node, err := s.reach(ctx, id)
	if errors.Is(err, ErrNotConnected) {
		return domain.SSHStatus{State: domain.SSHUnavailable}, nil
	}
	if err != nil {
		return domain.SSHStatus{}, err
	}
	if node.signIn == nil {
		return domain.SSHStatus{State: domain.SSHUnavailable}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return node.signIn.ReadSSHStatus(ctx), nil
}
