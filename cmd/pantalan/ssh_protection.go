package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sshprotection"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

func sshProtectionCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 {
		return 2
	}
	line, err := bufio.NewReaderSize(inv.stdio.In, 64).ReadSlice('\n')
	if err != nil {
		return 2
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
	status := (sshprotection.System{Listeners: sshstatus.StandardListeners}).SSHProtection(ctx, action, ip)
	if err := json.NewEncoder(inv.stdio.Out).Encode(status); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan ssh-protection:", err)
		return 1
	}
	return 0
}
