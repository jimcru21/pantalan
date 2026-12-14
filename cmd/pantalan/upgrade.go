package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/semver"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/service"
)

// upgradeCmd is the root runner of an Upgrade from the Dashboard (ADR
// 0013), what pantalan-upgrade.service runs as root once the service has
// written the request file: it takes the Release from the request, runs
// that Release's installer as a manual upgrade does, leaves how it went in
// the result file and clears the request. It stays root: the installer
// needs it.
func upgradeCmd(ctx context.Context, inv invocation) int {
	dir := config.DataDir(inv.getenv)
	request := filepath.Join(dir, service.UpgradeRequestFile)
	res := service.UpgradeResult{StartedAt: inv.world.now().UTC(), From: buildInfo().Version}
	to, err := requestedRelease(request, res.From)
	if err == nil {
		res.To = to
		res.Log, res.Step, err = runInstaller(ctx, inv, to)
	}
	res.EndedAt, res.OK = inv.world.now().UTC(), err == nil
	if err != nil {
		res.Error = err.Error()
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade:", err)
	}
	// The result first: the service reports an Upgrade running for as long
	// as the request is there.
	if err := writeUpgradeResult(dir, res); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade: write the result:", err)
	}
	if err := os.Remove(request); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(inv.stdio.Err, "pantalan upgrade:", err)
	}
	if !res.OK {
		return 1
	}
	return 0
}

var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// requestedRelease reads the request, which the unprivileged service
// writes, and accepts only a plain vX.Y.Z newer than installed: the trust
// boundary, checked before anything is downloaded.
func requestedRelease(path, installed string) (string, error) {
	// No symlink, FIFO or device: the service owns the directory.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("refused: can't read the request: %w", err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("refused: the request isn't a plain file")
	}
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return "", fmt.Errorf("refused: can't read the request: %w", err)
	}
	to := strings.TrimSpace(string(b))
	switch {
	case !releaseTag.MatchString(to):
		// Not echoed: it is anything the service wrote.
		return "", errors.New("refused: the request names no Release like v1.2.3")
	case !releaseTag.MatchString(installed):
		return "", fmt.Errorf("refused: the installed Pantalan is %s, not a Release", installed)
	case semver.Compare(to, installed) <= 0:
		return "", fmt.Errorf("refused: %s isn't newer than the installed %s", to, installed)
	}
	return to, nil
}

// runInstaller downloads release's install.sh, checks it against that
// Release's SHA256SUMS and runs it. It returns the end of its output and,
// when it fails, the step it failed at.
func runInstaller(ctx context.Context, inv invocation, release string) (log, step string, err error) {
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

// writeUpgradeResult replaces the result file whole, under a new name
// first: the directory is the service's, so a name it planted (a symlink,
// say) is never written through.
func writeUpgradeResult(dir string, r service.UpgradeResult) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, service.UpgradeResultFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	// Readable by the service, which runs as another user.
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, service.UpgradeResultFile))
}
