package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/localrecovery"
)

const cleanNodeRecovery = "If no Local recovery point is usable, fence the original Node and restore an Installation Backup on a clean Node (#581); never restore an Installation Backup over this installation."

func offlineRestore(ctx context.Context, args []string, stdio Stdio) int {
	fail := func(err error) int {
		fmt.Fprintln(stdio.Err, "pantalan-recover:", err)
		return 1
	}
	if os.Geteuid() != 0 {
		return fail(fmt.Errorf("Local recovery requires root"))
	}
	show := func(p localrecovery.Point) {
		note := ""
		if p.BootstrapTarget != "" {
			note = " (legacy Release; requires a fenced retry)"
		}
		fmt.Fprintf(stdio.Out, "%s  %s  %s%s\n", p.ID, p.Release, p.CapturedAt.Format(time.RFC3339Nano), note)
	}
	switch {
	case len(args) == 2 && args[0] == "check-bootstrap-retry":
		if args[1] != buildInfo().Version {
			return fail(fmt.Errorf("retry with the verified %s installer", buildInfo().Version))
		}
		if err := localrecovery.CheckBootstrapRetry(ctx, args[1]); err != nil {
			return fail(err)
		}
		return 0
	case len(args) == 1 && args[0] == "list":
		points, err := localrecovery.List(ctx)
		if err != nil {
			return fail(fmt.Errorf("cannot list Local recovery points: %w\n%s", err, cleanNodeRecovery))
		}
		for _, point := range points {
			show(point)
		}
		if len(points) == 0 {
			fmt.Fprintln(stdio.Out, "No usable Local recovery points. "+cleanNodeRecovery)
		}
		return 0
	case len(args) == 2 && args[0] == "restore":
		point, err := localrecovery.Validate(ctx, args[1])
		if err != nil {
			return fail(fmt.Errorf("Local recovery point is unusable: %w\n%s", err, cleanNodeRecovery))
		}
		show(point)
		fmt.Fprintln(stdio.Out, "Pantalan changes after this point will be lost. Older passwords, Admin Tokens and other credentials may work again. Volume files and Database contents will not be rewound.")
		fmt.Fprintf(stdio.Out, "Type the full point ID (%s) to acknowledge and restore: ", point.ID)
		answer := bufio.NewScanner(stdio.In)
		if !answer.Scan() || strings.TrimSpace(answer.Text()) != point.ID {
			if err := answer.Err(); err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdio.Out, "Local recovery cancelled. Nothing was changed.")
			return 0
		}
		retry, err := localrecovery.Restore(ctx, point.ID, buildInfo().Version)
		if err != nil {
			return fail(fmt.Errorf("could not restore %s: %w\nCorrect the error and retry the same point. %s", point.ID, err, cleanNodeRecovery))
		}
		if retry != "" {
			fmt.Fprintf(stdio.Out, "Restored %s and fenced its service. Run the verified %s installer to open Recovery Mode with two-factor sign-in. Do not start the older service. Automatic Upgrades are suspended.\n", point.Release, retry)
		} else {
			fmt.Fprintln(stdio.Out, "Pantalan is in Recovery Mode. Run sudo pantalan admin enrollment-code and use the restored password to set up an authenticator before signing in. Review surviving workloads and rotate any revived credentials. Automatic Upgrades are suspended.")
			if point.DataDirectory != "" {
				fmt.Fprintf(stdio.Out, "Set PANTALAN_DATA_DIR to %s when running Admin commands with sudo.\n", point.DataDirectory)
			}
		}
		return 0
	default:
		fmt.Fprintln(stdio.Err, "Usage: sudo pantalan-recover list | restore <point-id>")
		return 2
	}
}
