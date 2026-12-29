package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/localrecovery"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func localRecoveryCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) == 1 && inv.args[0] == "work-lock" {
		fmt.Fprintln(inv.stdio.Out, "pantalan-upgrade-lock-v1")
		return 0
	}
	// The child inherits only an output descriptor into the private point.
	// Open live SQLite as its owner, so even SQLite's WAL sidecar handling
	// cannot leave a root-owned file in the service's data directory.
	if len(inv.args) == 1 && inv.args[0] == "snapshot" {
		dataDir := config.DataDir(inv.getenv)
		if err := becomeDataDirOwner(dataDir); err != nil {
			return fail(inv, err)
		}
		// shortcut: the existing in-memory capture is capped at 256 MiB;
		// switch to a streaming SQLite backup when supporting larger images.
		image, err := sqlite.CaptureInstallation(ctx, dataDir)
		if err == nil {
			_, err = inv.stdio.Out.Write(image)
		}
		if err != nil {
			return fail(inv, err)
		}
		return 0
	}
	if os.Geteuid() != 0 {
		return fail(inv, fmt.Errorf("Local recovery points may only be accessed by root"))
	}
	var result any
	var err error
	switch {
	case (len(inv.args) == 3 || len(inv.args) == 4) && inv.args[0] == "capture":
		var bootstrapTarget string
		if len(inv.args) == 4 {
			bootstrapTarget = inv.args[3]
			if bootstrapTarget != buildInfo().Version {
				return fail(inv, fmt.Errorf("the bootstrap target must match this Release"))
			}
		}
		// The candidate is in the installer's private download directory.
		// Pass the executable by fd and never open that directory to the
		// service user. The child drops privilege before reading SQLite.
		self, err := os.Open("/proc/self/exe")
		if err != nil {
			return fail(inv, err)
		}
		defer self.Close()
		dataDir := config.DataDir(inv.getenv)
		point, err := localrecovery.Capture(ctx, dataDir, inv.args[1], inv.args[2], bootstrapTarget, func(out *os.File) error {
			child := exec.CommandContext(ctx, "/proc/self/fd/3", "local-recovery", "snapshot")
			child.Env = []string{"PANTALAN_DATA_DIR=" + dataDir}
			child.ExtraFiles = []*os.File{self}
			child.Stdout, child.Stderr = out, inv.stdio.Err
			return child.Run()
		})
		if err != nil {
			return fail(inv, err)
		}
		fmt.Fprintf(inv.stdio.Out, "Captured Local recovery point %s.\n", point.ID)
		return 0
	case len(inv.args) == 1 && inv.args[0] == "list":
		result, err = localrecovery.List(ctx)
	case len(inv.args) == 2 && inv.args[0] == "validate":
		result, err = localrecovery.Validate(ctx, inv.args[1])
	default:
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan local-recovery list | validate <point-id>")
		return 2
	}
	if err == nil {
		err = json.NewEncoder(inv.stdio.Out).Encode(result)
	}
	if err != nil {
		return fail(inv, err)
	}
	return 0
}
