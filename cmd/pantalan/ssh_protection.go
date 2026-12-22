package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sshprotection"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

func sshProtectionCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 {
		return 2
	}
	reader := bufio.NewReaderSize(inv.stdio.In, 64)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return 2
	}
	system := sshprotection.System{Listeners: sshstatus.StandardListeners}
	if string(line) == "sync-bans\n" {
		var policy domain.SSHBanPolicy
		if err := json.NewDecoder(io.LimitReader(reader, 8<<20)).Decode(&policy); err != nil {
			return 2
		}
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		report, err := system.SyncSSHBans(ctx, policy)
		if err != nil {
			fmt.Fprintln(inv.stdio.Err, "pantalan ssh-protection:", err)
			return 1
		}
		if err := json.NewEncoder(inv.stdio.Out).Encode(report); err != nil {
			return 1
		}
		return 0
	}
	verb, address, hasAddress := strings.Cut(strings.TrimSuffix(string(line), "\n"), " ")
	action := domain.SSHProtectionAction(verb)
	var ip netip.Addr
	switch action {
	case domain.SSHProtectionRead, domain.SSHProtectionEnable, domain.SSHProtectionDisable:
		if hasAddress {
			return 2
		}
	case domain.SSHProtectionUnban:
		ip, err = netip.ParseAddr(address)
		if err != nil || ip.Zone() != "" {
			return 2
		}
	default:
		return 2
	}
	status := system.SSHProtection(ctx, action, ip)
	if err := json.NewEncoder(inv.stdio.Out).Encode(status); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan ssh-protection:", err)
		return 1
	}
	return 0
}
