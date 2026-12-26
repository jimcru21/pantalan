package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/installationstate"
)

// stageInstallationRestore is the installer's private extraction interface.
// Verify and extract from the same stream; never reopen the artifact by path.
func stageInstallationRestore(ctx context.Context, inv invocation) error {
	dir := inv.args[1]
	digest := sha256.New()
	inv.args = inv.args[1:]
	verified, err := verifyInstallationBackup(ctx, inv, installationBackupState(), digest)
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
	if err := installationstate.StageRecovery(data); err != nil {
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
	receipt := fmt.Appendf(nil, "%s %x\n", buildInfo().Version, digest.Sum(nil))
	if err := os.WriteFile(filepath.Join(dir, "receipt"), receipt, 0o600); err != nil {
		return err
	}
	complete = true
	return nil
}

// recoveryBootCmd is the installer's quarantine entry point. Do not open the
// store, listen, reconnect agents, or start normal recovery. Runtime recovery
// can build on this entry point without changing the on-disk handoff.
func recoveryBootCmd(ctx context.Context, inv invocation) int {
	check := len(inv.args) == 1 && inv.args[0] == "--check"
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
	err = installationstate.RequireRecovery(data)
	release()
	if err != nil {
		return fail(err)
	}
	if check {
		fmt.Fprintln(inv.stdio.Out, "pantalan-recovery-v1")
		return 0
	}
	address := inv.getenv("NOTIFY_SOCKET")
	if address == "" {
		return fail(errors.New("run the restored service through systemd"))
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		return fail(err)
	}
	_, err = io.WriteString(conn, "READY=1\nSTATUS=Recovery Mode: normal startup is disabled")
	conn.Close()
	if err != nil {
		return fail(err)
	}
	fmt.Fprintln(inv.stdio.Out, "Recovery Mode: normal startup is disabled")
	<-ctx.Done()
	return 0
}
