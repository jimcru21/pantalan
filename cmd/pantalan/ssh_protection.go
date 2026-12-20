package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sshprotection"
)

func sshProtectionCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 {
		return 2
	}
	line, err := bufio.NewReaderSize(inv.stdio.In, 16).ReadSlice('\n')
	if err != nil {
		return 2
	}
	action := domain.SSHProtectionAction(strings.TrimSuffix(string(line), "\n"))
	switch action {
	case domain.SSHProtectionRead, domain.SSHProtectionEnable, domain.SSHProtectionDisable:
		status := (sshprotection.System{}).SSHProtection(ctx, action)
		if err := json.NewEncoder(inv.stdio.Out).Encode(status); err != nil {
			fmt.Fprintln(inv.stdio.Err, "pantalan ssh-protection:", err)
			return 1
		}
		return 0
	default:
		return 2
	}
}
