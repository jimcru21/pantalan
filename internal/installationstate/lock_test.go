package installationstate_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/installationstate"
)

func TestLockUsesDirectoryFlockAndHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	fd, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	if err := unix.Flock(int(fd.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if release, err := installationstate.Lock(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		if release != nil {
			release()
		}
		t.Fatalf("Lock with a held directory flock = %v, want deadline exceeded", err)
	}
	if err := unix.Flock(int(fd.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	release, err := installationstate.Lock(t.Context(), filepath.Join(dir, "."))
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(fd.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		release()
		t.Fatalf("directory flock while Lock is held = %v, want would block", err)
	}
	release()
	if err := unix.Flock(int(fd.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("directory flock after release: %v", err)
	}
}
