package sshprotection

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"

	"github.com/pantalan/pantalan/internal/domain"
)

const Socket = "/run/pantalan-ssh-protection.sock"

type Helper struct{ Socket string }

func (h Helper) SSHProtection(ctx context.Context, action domain.SSHProtectionAction) domain.SSHProtection {
	unavailable := domain.SSHProtection{State: domain.SSHProtectionUnavailable}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return unavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintln(conn, action); err != nil {
		return unavailable
	}
	var status domain.SSHProtection
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&status); err != nil {
		return unavailable
	}
	return status
}
