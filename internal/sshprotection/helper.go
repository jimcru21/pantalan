package sshprotection

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"

	"github.com/pantalan/pantalan/internal/domain"
)

const Socket = "/run/pantalan-ssh-protection.sock"

type Helper struct{ Socket string }

func (h Helper) SSHProtection(ctx context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	request := string(action)
	if action == domain.SSHProtectionUnban {
		request += " " + ip.String()
	}
	var status domain.SSHProtection
	if err := h.call(ctx, request, nil, &status); err != nil {
		return domain.SSHProtection{State: domain.SSHProtectionUnavailable}
	}
	return status
}

func (h Helper) SyncSSHBans(ctx context.Context, policy domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	var report domain.SSHBanReport
	err := h.call(ctx, "sync-bans", &policy, &report)
	return report, err
}

func (h Helper) call(ctx context.Context, request string, policy *domain.SSHBanPolicy, reply any) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintln(conn, request); err != nil {
		return err
	}
	if policy != nil {
		if err := json.NewEncoder(conn).Encode(policy); err != nil {
			return err
		}
	}
	return json.NewDecoder(io.LimitReader(conn, 8<<20)).Decode(reply)
}
