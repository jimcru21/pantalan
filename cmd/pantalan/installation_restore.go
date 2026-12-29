package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// stageInstallationRestore is the installer's private extraction interface.
// Verify and extract from the same stream; never reopen the artifact by path.
func stageInstallationRestore(ctx context.Context, inv invocation) error {
	dir := inv.args[1]
	digest := sha256.New()
	inv.args = inv.args[1:]
	verified, err := verifyInstallationBackup(ctx, inv, installationBackupState(), digest, "")
	if err != nil {
		return err
	}

	// Create a new private directory; even a failed invocation cannot replace
	// an existing file or extract directly into the live installation.
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("create private restore stage: %w", err)
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(dir)
		}
	}()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		return err
	}
	release, err := installationstate.Lock(ctx, data)
	if err != nil {
		return err
	}
	defer release()
	// Retries verify the same encrypted artifact and must stage identical
	// bytes. A new copy cannot inherit the earlier restore's checklist.
	artifactDigest := digest.Sum(nil)
	if err := installationstate.StageRecovery(data, [16]byte(artifactDigest[:16])); err != nil {
		return err
	}
	settingsJSON, _ := verified.File("settings.json") // required by Verify
	var settings map[string]string
	if err := json.Unmarshal(settingsJSON, &settings); err != nil {
		return errors.New("cannot read verified Installation Backup settings")
	}
	var env strings.Builder
	// The previous Node's Public IP override does not describe this Node.
	// Host protections are chosen here, never from the backup.
	delete(settings, "PANTALAN_PUBLIC_IP")
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		value := settings[key]
		if strings.ContainsFunc(value, func(r rune) bool {
			return r == '\uFEFF' || r >= '\uFDD0' && r <= '\uFDEF' || r&0xFFFF >= 0xFFFE
		}) {
			return errors.New("Installation Backup contains a setting that systemd cannot load")
		}
		if strings.ContainsAny(value, " \t\r\n\\\"'") {
			value = `"` + quote.Replace(value) + `"`
		}
		fmt.Fprintf(&env, "%s=%s\n", key, value)
	}
	env.WriteString("PANTALAN_FIREWALL=off\n")
	if err := os.WriteFile(filepath.Join(dir, "pantalan.env"), []byte(env.String()), 0o600); err != nil {
		return err
	}
	for _, name := range verified.FileNames() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "settings.json" {
			continue
		}
		path := filepath.Join(data, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		body, _ := verified.File(name)
		if err := os.WriteFile(path, body, 0o600); err != nil {
			return err
		}
	}
	// The installer syncs the entire stage before publishing it. Bind retries
	// to both the exact artifact stream and the selected Release.
	receipt := fmt.Appendf(nil, "%s %x\n", buildInfo().Version, artifactDigest)
	if err := os.WriteFile(filepath.Join(dir, "receipt"), receipt, 0o600); err != nil {
		return err
	}
	complete = true
	return nil
}

// recoveryBootCmd validates the installer's handoff before opening SQLite
// and starts only the restored installation's gated runtime.
func recoveryBootCmd(ctx context.Context, inv invocation) int {
	checkMFA := len(inv.args) == 1 && inv.args[0] == "--check-mfa"
	check := checkMFA || len(inv.args) == 1 && inv.args[0] == "--check"
	if len(inv.args) != 0 && !check {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(inv.stdio.Err, "Recovery Mode:", err)
		return 1
	}
	data := config.DataDir(inv.getenv)
	release, err := installationstate.Lock(ctx, data)
	if err != nil {
		return fail(err)
	}
	generation, err := installationstate.RequireRecovery(data)
	if err != nil && (!errors.Is(err, installationstate.ErrNoRecoveryHandoff) || check) {
		release()
		return fail(err)
	}
	if check {
		release()
		if checkMFA {
			fmt.Fprintln(inv.stdio.Out, installationstate.RecoveryMFAProtocol)
		} else {
			fmt.Fprintln(inv.stdio.Out, "pantalan-recovery-v1")
		}
		return 0
	}
	if generation == "" {
		// After activation the installed systemd unit still uses recovery-boot.
		// Never initialize an empty installation through this entry point.
		info, err := os.Lstat(filepath.Join(data, "pantalan.db"))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			release()
			return fail(installationstate.ErrNoRecoveryHandoff)
		}
	}
	address := inv.getenv("NOTIFY_SOCKET")
	if address == "" {
		release()
		return fail(errors.New("run the restored service through systemd"))
	}
	cfg, err := config.Load(inv.getenv)
	if err != nil {
		release()
		return fail(err)
	}
	store, err := sqlite.Open(ctx, data)
	recovering := generation != ""
	if err == nil {
		// Check the generation as part of entry even if the backup's former
		// installation had completed an earlier recovery.
		if recovering {
			var started bool
			started, err = store.RecoveryStarted(ctx, generation)
			if err == nil && !started {
				// Under the installation lock, discard credentials before marking
				// this generation ready. A retry after interruption is safe.
				admins := service.NewAdminService(service.AdminDeps{Credentials: store})
				err = admins.DiscardMFA(ctx)
			}
			if err == nil {
				err = store.BeginRecovery(ctx, generation)
			}
		}
		if err == nil {
			var s domain.RecoveryState
			s, err = store.RecoveryState(ctx)
			if err == nil && s.Complete && recovering {
				err = installationstate.CompleteRecovery(data)
				recovering = err != nil
				if errors.Is(err, installationstate.ErrRestorePublishing) {
					err = nil // The installer can still retry and retire its receipt.
				}
			} else if err == nil && !recovering && !s.Complete {
				err = installationstate.ErrNoRecoveryHandoff
			}
		}
	}
	release()
	if store != nil {
		defer store.Close()
	}
	if err != nil {
		return fail(err)
	}
	log := slog.New(slog.NewTextHandler(inv.stdio.Out, nil))
	if err := serve(ctx, log, cfg, store, inv.getenv, inv.world, buildInfo(), recovering, address); err != nil {
		return fail(err)
	}
	return 0
}

func notifyRecoveryReady(address string, recovering bool) error {
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer conn.Close()
	status := "READY=1"
	if recovering {
		status += "\nSTATUS=Recovery Mode: normal startup is disabled"
	}
	_, err = io.WriteString(conn, status)
	return err
}
