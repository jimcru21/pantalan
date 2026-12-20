package sshstatus

import (
	"context"
	"encoding/json"
	"net"

	"github.com/pantalan/pantalan/internal/domain"
)

// Socket is owned by the Pantalan service user; connecting requests one read.
const Socket = "/run/pantalan-ssh-status.sock"

type Helper struct{ Socket string }

func (h Helper) ReadSSHStatus(ctx context.Context) domain.SSHStatus {
	unavailable := domain.SSHStatus{State: domain.SSHUnavailable}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return unavailable
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	var status domain.SSHStatus
	if err := json.NewDecoder(conn).Decode(&status); err != nil {
		return unavailable
	}
	return status
}
