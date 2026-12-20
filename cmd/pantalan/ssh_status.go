package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pantalan/pantalan/internal/sshstatus"
)

func sshStatusCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 {
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan ssh-status")
		return 2
	}
	if err := json.NewEncoder(inv.stdio.Out).Encode((sshstatus.System{}).ReadSSHStatus(ctx)); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan ssh-status:", err)
		return 1
	}
	return 0
}
