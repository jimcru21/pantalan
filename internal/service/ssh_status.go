package service

import (
	"context"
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
	Action   string `json:"action,omitempty"`
	Root     string `json:"root,omitempty"`
	Password string `json:"password,omitempty"`
	ID       string `json:"id,omitempty"`
}

func (r SSHChangeRequest) Validate() error {
	switch r.Action {
	case "apply":
		if r.ID == "" && (r.Root == "") != (r.Password == "") {
			if r.Root == "disable" || r.Root == "remove_restriction" ||
				r.Password == "disable" || r.Password == "remove_restriction" {
				return nil
			}
		}
	case "confirm", "revert":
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
	n, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	var reader SSHStatusReader = first
	if n.Added() {
		link, err := s.link(id)
		if err != nil {
			return err
		}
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
