package installationstate

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	recoveryMarker  = "recovery-mode"
	recoveryPending = "pantalan-recovery-v1\n"
)

// CheckNormalStartup refuses to start normally when there is a Recovery Mode
// handoff, even if it is unreadable or from an unknown version. The caller must
// hold Lock until it has opened and migrated the database.
func CheckNormalStartup(dataDir string) error {
	pending, err := readRecovery(dataDir)
	if err != nil {
		return fmt.Errorf("cannot check Recovery Mode; refusing normal startup: %w", err)
	}
	if pending {
		return errors.New("installation is in Recovery Mode; refusing normal startup")
	}
	return nil
}

// RequireRecovery accepts only the recognized handoff, never ordinary state.
// The caller must hold Lock.
func RequireRecovery(dataDir string) error {
	pending, err := readRecovery(dataDir)
	if err != nil {
		return err
	}
	if !pending {
		return errors.New("missing Recovery Mode handoff")
	}
	db, err := os.Lstat(filepath.Join(dataDir, "pantalan.db"))
	if err != nil || !db.Mode().IsRegular() || db.Size() == 0 {
		return errors.New("missing restored installation database")
	}
	return nil
}

// StageRecovery persists the Recovery Mode handoff. The installer must hold
// Lock, ensure dataDir itself is durable, and call this on a clean destination
// before publishing the restored database or enabling/starting the service.
// This ordering makes absence safe for an ordinary installation. Retry with
// the same marker is safe; only explicit activation may clear the marker.
func StageRecovery(dataDir string) error {
	pending, err := readRecovery(dataDir)
	if err != nil {
		return fmt.Errorf("cannot stage Recovery Mode: %w", err)
	}
	if !pending {
		f, err := os.CreateTemp(dataDir, ".recovery-mode-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		writeErr := f.Chmod(0o644) // the installer can stage as root; the service must read it
		if writeErr == nil {
			_, writeErr = f.WriteString(recoveryPending)
		}
		if writeErr == nil {
			writeErr = f.Sync()
		}
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
		if err := os.Rename(f.Name(), filepath.Join(dataDir, recoveryMarker)); err != nil {
			return err
		}
	}
	d, err := os.Open(dataDir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func readRecovery(dataDir string) (bool, error) {
	f, err := os.OpenFile(filepath.Join(dataDir, recoveryMarker), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(recoveryPending)) {
		return false, errors.New("unknown Recovery Mode handoff")
	}
	var marker [len(recoveryPending)]byte
	if _, err := io.ReadFull(f, marker[:]); err != nil {
		return false, err
	}
	if string(marker[:]) != recoveryPending {
		return false, errors.New("unknown Recovery Mode handoff")
	}
	return true, nil
}
