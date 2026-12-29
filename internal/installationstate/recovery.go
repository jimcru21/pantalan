package installationstate

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// AutomaticUpgradeSuspension is a root-written, service-readable reason
// outside the files Local recovery restores. Its presence suspends automatic
// Upgrades until the Admin explicitly resumes them, independently of Recovery Mode.
const AutomaticUpgradeSuspension = "/etc/pantalan/automatic-upgrades-suspended"

// InstallerLock is shared by the installer, Local recovery and root Upgrade handoff.
const InstallerLock = "/run/pantalan-installer.lock"

func LockInstaller() (func(), error) {
	fd, err := unix.Open(InstallerLock, unix.O_CREAT|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("another Pantalan installer or recovery is running; retry: %w", err)
	}
	return func() { unix.Close(fd) }, nil
}

// RecoveryMFAProtocol identifies a Release that requires fresh enrollment after restore.
const RecoveryMFAProtocol = "pantalan-recovery-mfa-v1"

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
	if pending != "" {
		return errors.New("installation is in Recovery Mode; refusing normal startup")
	}
	return nil
}

var (
	ErrNoRecoveryHandoff = errors.New("missing Recovery Mode handoff")
	ErrRestorePublishing = errors.New("the installer is still finalizing the restore")
)

// RequireRecovery accepts only the recognized handoff, never ordinary state.
// The caller must hold Lock.
func RequireRecovery(dataDir string) (string, error) {
	generation, err := readRecovery(dataDir)
	if err != nil {
		return "", err
	}
	if generation == "" {
		return "", ErrNoRecoveryHandoff
	}
	db, err := os.Lstat(filepath.Join(dataDir, "pantalan.db"))
	if err != nil || !db.Mode().IsRegular() || db.Size() == 0 {
		return "", errors.New("missing restored installation database")
	}
	return generation, nil
}

// CompleteRecovery removes the handoff only after the caller has verified
// durable full activation for this generation while holding Lock.
func CompleteRecovery(dataDir string) error {
	if _, err := os.Lstat(filepath.Clean(dataDir) + ".restore"); err == nil {
		return ErrRestorePublishing
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(dataDir, recoveryMarker)); err != nil {
		return err
	}
	return syncRecoveryDirectory(dataDir)
}

// StageRecovery persists the Recovery Mode handoff. The installer must hold
// Lock, ensure dataDir itself is durable, and call this on a clean destination
// before publishing the restored database or enabling/starting the service.
// This ordering makes absence safe for an ordinary installation. Retry with
// the same marker is safe; only explicit activation may clear the marker.
func StageRecovery(dataDir string, generation [16]byte) error {
	pending, err := readRecovery(dataDir)
	if err != nil {
		return fmt.Errorf("cannot stage Recovery Mode: %w", err)
	}
	if pending == "" {
		f, err := os.CreateTemp(dataDir, ".recovery-mode-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		writeErr := f.Chmod(0o644) // the installer can stage as root; the service must read it
		if writeErr == nil {
			_, writeErr = f.WriteString(recoveryPending + hex.EncodeToString(generation[:]))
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
	return syncRecoveryDirectory(dataDir)
}

func syncRecoveryDirectory(dataDir string) error {
	d, err := os.Open(dataDir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func readRecovery(dataDir string) (string, error) {
	f, err := os.OpenFile(filepath.Join(dataDir, recoveryMarker), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const fullSize = len(recoveryPending) + 32
	if !info.Mode().IsRegular() || info.Size() != int64(len(recoveryPending)) && info.Size() != int64(fullSize) {
		return "", errors.New("unknown Recovery Mode handoff")
	}
	var marker [fullSize]byte
	b := marker[:info.Size()]
	if _, err := io.ReadFull(f, b); err != nil {
		return "", err
	}
	if string(b[:len(recoveryPending)]) != recoveryPending {
		return "", errors.New("unknown Recovery Mode handoff")
	}
	if len(b) == len(recoveryPending) {
		return "legacy", nil
	}
	token := string(b[len(recoveryPending):])
	var nonce [16]byte
	if _, err := hex.Decode(nonce[:], b[len(recoveryPending):]); err != nil {
		return "", errors.New("unknown Recovery Mode handoff")
	}
	return token, nil
}
