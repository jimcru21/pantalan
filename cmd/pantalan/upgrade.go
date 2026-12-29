package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/upgrader"
)

// upgradeCmd is the root runner of an Upgrade from the Dashboard (ADR
// 0013), what pantalan-upgrade.service runs as root once the service has
// written the request file: it takes the Release from the request, runs
// that Release's installer as a manual upgrade does, leaves how it went in
// the result file and clears the request. It stays root: the installer
// needs it.
func upgradeCmd(ctx context.Context, inv invocation) int {
	return runUpgrade(ctx, inv, buildInfo().Version)
}

func runUpgrade(ctx context.Context, inv invocation, installed string) int {
	runner := upgrader.Files{Dir: config.DataDir(inv.getenv)}
	res := service.UpgradeResult{StartedAt: inv.world.now().UTC(), From: installed}
	to, err := runner.RequestedRelease(installed)
	if err == nil {
		res.To = to
		res.Log, res.Step, err = runInstaller(ctx, inv, installed, to)
	} else {
		res.Deferred = service.UpgradePathBlocker
	}
	res.EndedAt, res.OK = inv.world.now().UTC(), err == nil
	if err != nil {
		var blocker *service.UpgradeBlocker
		if errors.As(err, &blocker) {
			res.Deferred = blocker.Reason
		}
		res.Error = err.Error()
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade:", err)
	}
	// The result first: the service reports an Upgrade running for as long
	// as the request is there.
	if err := runner.WriteResult(res); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade: write the result:", err)
	}
	if err := runner.RemoveRequest(); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade:", err)
	}
	if !res.OK {
		return 1
	}
	return 0
}

// runInstaller downloads release's install.sh, checks it against that
// Release's SHA256SUMS and runs it. It returns the end of its output and,
// when it fails, the step it failed at.
func runInstaller(ctx context.Context, inv invocation, installed, release string) (log, step string, err error) {
	// Test-only: the installer harness points it at a fake release, as it
	// does install.sh's.
	base := inv.getenv("PANTALAN_RELEASE_BASE_URL")
	if base == "" {
		base = "https://github.com/jimcru21/pantalan/releases/download"
	}
	base += "/" + release + "/"
	fmt.Fprintf(inv.stdio.Out, "Downloading %sinstall.sh and SHA256SUMS\n", base)
	sums, err := download(ctx, base+"SHA256SUMS")
	if err != nil {
		return "", "", err
	}
	script, err := download(ctx, base+"install.sh")
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(script)
	if !bytes.Contains(sums, []byte(hex.EncodeToString(sum[:])+"  install.sh\n")) {
		return "", "", fmt.Errorf("install.sh for %s doesn't match its SHA256SUMS: the download is corrupt or was tampered with", release)
	}
	// The target installer decides whether this source is accepted. A
	// legacy installer does not make that check at all.
	if !bytes.Contains(script, []byte("\nRELEASE_POLICY='"+release+" ")) {
		return "", "", &service.UpgradeBlocker{Reason: service.UpgradePathBlocker, Message: fmt.Sprintf("%s has no declared Upgrade policy. Nothing was changed", release)}
	}
	dir, err := os.MkdirTemp("", "pantalan-upgrade-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(path, script, 0o600); err != nil {
		return "", "", err
	}

	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "sh", path, "--version", release)
	cmd.Env = append(cmd.Environ(), "PANTALAN_UPGRADE_FROM="+installed)
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	var lines []string
	for line := range strings.Lines(out.String()) {
		// Printed only when the installer had to create the Admin.
		if !strings.Contains(line, "Admin password") {
			lines = append(lines, line)
		}
	}
	log = strings.Join(lines[max(0, len(lines)-50):], "")
	io.WriteString(inv.stdio.Out, strings.Join(lines, ""))
	if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			var reason string
			switch exit.ExitCode() {
			case 42:
				reason = service.UpgradePathBlocker
			case 43:
				reason = service.UpgradeReceiptBlocker
			}
			if reason != "" {
				tail := strings.TrimSpace(log)
				last := tail[strings.LastIndexByte(tail, '\n')+1:]
				if message, ok := strings.CutPrefix(last, "pantalan-install: Upgrade deferred: "); ok {
					return log, "", &service.UpgradeBlocker{Reason: reason, Message: message}
				}
			}
		}
		if m := failedStep.FindStringSubmatch(out.String()); m != nil {
			step = m[1]
		}
		return log, step, fmt.Errorf("the installer failed: %w", runErr)
	}
	return log, "", nil
}

// failedStep is the installer's last word when a step fails.
var failedStep = regexp.MustCompile(`failed during "([^"]*)"`)

func download(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't download %s: %w", url, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("couldn't download %s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 1<<20))
}
