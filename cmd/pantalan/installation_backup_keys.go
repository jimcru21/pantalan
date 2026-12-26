package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func installationBackupKeysCmd(ctx context.Context, inv invocation) int {
	args := inv.args
	valid := len(args) == 1 && args[0] == "status" ||
		len(args) == 2 && args[0] == "confirm" ||
		(len(args) == 2 || len(args) == 3) && args[0] == "set-recipient"
	if !valid {
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan installation-backup-keys status | set-recipient <age-public-key> [previous-revision] | confirm <revision>")
		return 2
	}
	if err := runInstallationBackupKeys(ctx, inv); err != nil {
		fmt.Fprintln(inv.stdio.Err, "installation-backup-keys:", err)
		return 1
	}
	return 0
}

func runInstallationBackupKeys(ctx context.Context, inv invocation) error {
	store, err := sqlite.Open(ctx, config.DataDir(inv.getenv))
	if err != nil {
		return err
	}
	defer store.Close()
	keys := service.NewInstallationBackupKeyService(store, store)
	output := json.NewEncoder(inv.stdio.Out)
	output.SetIndent("", "  ")
	args := inv.args
	switch args[0] {
	case "status":
		status, err := keys.Status(ctx)
		if err != nil {
			return err
		}
		return output.Encode(status)
	case "set-recipient":
		var previous string
		if len(args) == 3 {
			previous = args[2]
		}
		kit, err := keys.SetExternal(ctx, previous, args[1])
		if err != nil {
			return err
		}
		return output.Encode(kit)
	default: // confirm
		return keys.Confirm(ctx, args[1])
	}
}
