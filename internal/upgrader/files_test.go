package upgrader_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/upgrader"
)

func TestUpgradeRunnerRequiresInstalledPathUnit(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "pantalan-upgrade.path")
	runner := upgrader.Files{Dir: dir, PathUnit: unit}
	if runner.Available() {
		t.Fatal("an installation without the path unit reports that it can Upgrade")
	}
	if err := os.WriteFile(unit, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !runner.Available() {
		t.Fatal("an installation with the path unit cannot Upgrade")
	}
}

func TestUpgradeRunnerPublishesWholeRequestWithoutReplacingOne(t *testing.T) {
	dir := t.TempDir()
	runner := upgrader.Files{Dir: dir}
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	const published = syscall.IN_CREATE | syscall.IN_MOVED_TO
	if _, err := syscall.InotifyAddWatch(fd, dir, published|syscall.IN_MODIFY|syscall.IN_ATTRIB|syscall.IN_CLOSE_WRITE); err != nil {
		t.Fatal(err)
	}

	if err := runner.Request("v1.3.0", false); err != nil {
		t.Fatal(err)
	}
	if err := runner.Request("v1.4.0", true); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("second request = %v, want conflict", err)
	}
	path := filepath.Join(dir, "upgrade-request")
	if got, err := os.ReadFile(path); err != nil || string(got) != "v1.3.0\n" {
		t.Errorf("the pending request = %q, %v; want v1.3.0 followed by a newline", got, err)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o644 {
		t.Errorf("the request mode = %o, want 644 for both users", info.Mode().Perm())
	}

	// systemd can start the runner as soon as the name appears. After
	// publication there must be no write, chmod or second publication.
	var events [4096]byte
	n, err := syscall.Read(fd, events[:])
	if err != nil {
		t.Fatal(err)
	}
	appearances := 0
	for b := events[:n]; len(b) >= syscall.SizeofInotifyEvent; {
		mask := binary.NativeEndian.Uint32(b[4:8])
		size := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(b[12:16]))
		if string(bytes.TrimRight(b[syscall.SizeofInotifyEvent:size], "\x00")) == "upgrade-request" {
			appearances++
			if mask&published == 0 {
				t.Errorf("published request was changed: inotify mask %#x", mask)
			}
		}
		b = b[size:]
	}
	if appearances != 1 {
		t.Errorf("the watcher saw %d events for upgrade-request, want only its publication", appearances)
	}
}

func TestUpgradeRunnerReleasesStaleOnDiskRequest(t *testing.T) {
	dir := t.TempDir()
	runner := upgrader.Files{Dir: dir}
	request := filepath.Join(dir, "upgrade-request")
	asked := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := os.WriteFile(request, []byte("v1.3.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(request, asked, asked); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return asked.Add(30 * time.Minute) }
	turns := service.NewTurns(now, time.After)
	service.NewUpgradeService(service.UpgradeDeps{Runner: runner, Version: "v1.2.0", Now: now, Turns: turns, Log: slog.Default()})

	if state, _ := turns.UpgradeState(); state != domain.UpgradeIdle {
		t.Errorf("after the request timed out, the Upgrade is %s, want idle", state)
	}
	if _, err := os.Lstat(request); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stale request was not cleared: stat = %v", err)
	}
	got, err := runner.Result()
	if err != nil || got == nil || got.OK || got.From != "v1.2.0" || got.To != "v1.3.0" ||
		!got.StartedAt.Equal(asked) || !got.EndedAt.Equal(now()) || !strings.Contains(got.Error, "30 minutes") {
		t.Errorf("stale Upgrade result = %+v, %v; want failure from v1.2.0 to v1.3.0 after 30 minutes", got, err)
	}
}
