package sshstatus

import (
	"context"
	"encoding/json"
	"fmt"
	"net"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Socket is owned by the Pantalan service user; each connection carries one request.
const Socket = "/run/pantalan-ssh-status.sock"

type Helper struct{ Socket string }

func (h Helper) ReadSSHStatus(ctx context.Context) domain.SSHStatus {
	var status domain.SSHStatus
	if err := h.call(ctx, nil, &status); err != nil {
		return domain.SSHStatus{State: domain.SSHUnavailable}
	}
	return status
}

func (h Helper) ChangeSSH(ctx context.Context, req service.SSHChangeRequest) error {
	var reply service.SSHChangeReply
	if err := h.call(ctx, &req, &reply); err != nil {
		return err
	}
	return reply.Err()
}

func (h Helper) call(ctx context.Context, req *service.SSHChangeRequest, reply any) error {
	unavailable := fmt.Errorf("%w: SSH sign-in settings unavailable", service.ErrNotConnected)
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return unavailable
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if req != nil && json.NewEncoder(conn).Encode(req) != nil {
		return unavailable
	}
	conn.(*net.UnixConn).CloseWrite()
	dec := json.NewDecoder(conn)
	if req != nil {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(reply); err != nil {
		return unavailable
	}
	return nil
}
