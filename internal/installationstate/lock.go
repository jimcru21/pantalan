// Package installationstate coordinates access to on-disk installation state.
package installationstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Lock acquires the exclusive advisory flock on the existing data directory
// itself. All participants must keep the directory inode in place while
// publishing changes. Call release once the local operation is complete.
func Lock(ctx context.Context, dataDir string) (release func(), err error) {
	dir, err := os.OpenFile(dataDir, os.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, fmt.Errorf("open installation state directory: %w", err)
	}
	defer func() {
		if err != nil {
			dir.Close()
		}
	}()

	var retry *time.Ticker
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			// A purge may have removed the directory after we opened it.
			locked, err := dir.Stat()
			if err != nil {
				return nil, err
			}
			current, err := os.Stat(dataDir)
			if err != nil {
				return nil, err
			}
			if !os.SameFile(locked, current) {
				return nil, errors.New("installation state directory changed while waiting for its lock")
			}
			return func() { dir.Close() }, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("lock installation state: %w", err)
		}
		if retry == nil {
			retry = time.NewTicker(25 * time.Millisecond)
			defer retry.Stop()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.C:
		}
	}
}
