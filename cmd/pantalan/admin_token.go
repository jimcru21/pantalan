package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"golang.org/x/sys/unix"
)

func rotateAdminToken(inv invocation) int {
	if inv.world.lockTokenRotation == nil {
		return fail(inv, errors.New("Admin Token rotation requires an installed Pantalan service"))
	}
	unlock, err := inv.world.lockTokenRotation()
	if err != nil {
		return fail(inv, err)
	}
	defer unlock()
	token, err := config.RotateInstalledAdminToken(inv.world.installedEnv, inv.world.now())
	if err != nil {
		return fail(inv, err)
	}
	if _, err := fmt.Fprintln(inv.stdio.Out, token); err != nil {
		return fail(inv, errors.New("the replacement is active, but could not be printed; rotate again from a private terminal before updating clients"))
	}
	fmt.Fprintln(inv.stdio.Err, "Admin Token rotated. Update API clients now; no restart is needed.")
	return 0
}

func importAdminTokenRotations(ctx context.Context, log *slog.Logger, store *sqlite.Store, path, dataDir string) {
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	var last os.FileInfo
	for {
		info, err := os.Lstat(path)
		if err == nil && (last == nil || !os.SameFile(last, info) || last.ModTime() != info.ModTime() || last.Size() != info.Size()) {
			events, err := config.ReadAdminTokenRotations(path)
			if err == nil && len(events) != 0 {
				err = store.ImportAdminTokenRotations(ctx, events)
				if err == nil {
					err = config.AcknowledgeAdminTokenRotations(dataDir, events[len(events)-1].ID)
				}
			}
			if err == nil {
				last = info
			} else if ctx.Err() == nil {
				log.Error("import Admin Token rotation notifications", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
	}
}

func lockInstalledTokenRotation() (func(), error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("run sudo pantalan admin rotate-token on the installation Node")
	}
	unlock, err := installationstate.LockInstaller()
	if err != nil {
		return nil, err
	}
	// The installer takes these in the same order. The Firewall may also
	// atomically replace pantalan.env, so it must not read an old copy here.
	fd, err := unix.Open(firewall.LockFile, unix.O_CREAT|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		unlock()
		return nil, fmt.Errorf("open the Firewall lock: %w", err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		unlock()
		return nil, fmt.Errorf("cannot acquire the Firewall lock; wait for its current operation and retry: %w", err)
	}
	return func() {
		unix.Close(fd)
		unlock()
	}, nil
}

func liveAdminToken(ctx context.Context, startupToken string, getenv func(string) string, world World) (func() string, error) {
	if world.installedEnv == "" || getenv("INVOCATION_ID") == "" {
		return func() string { return startupToken }, nil
	}
	if _, err := os.Lstat(world.installedEnv); errors.Is(err, os.ErrNotExist) {
		return func() string { return startupToken }, nil
	}
	token := config.InstalledAdminToken(ctx, world.installedEnv)
	if token() == "" {
		return nil, errors.New("cannot load the installed Admin Token; check PANTALAN_ADMIN_TOKEN and permissions in /etc/pantalan/pantalan.env")
	}
	return token, nil
}
