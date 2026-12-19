// Package upgrader implements the filesystem handoff with the root Upgrade runner (ADR 0013).
package upgrader

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	requestFile = "upgrade-request"
	resultFile  = "upgrade-result.json"
)

// Files is the request watched by systemd and the result left by its root runner.
type Files struct {
	Dir      string
	PathUnit string // the path unit installed for the runner; only the service checks it
}

func (f Files) Available() bool {
	_, err := os.Stat(f.PathUnit)
	return err == nil
}

func (f Files) Request(release string) error {
	tmp, err := writeTemp(f.Dir, requestFile, []byte(release+"\n"))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	// The link appears whole and leaves an existing request untouched.
	if err := os.Link(tmp, filepath.Join(f.Dir, requestFile)); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: an Upgrade is running already", domain.ErrConflict)
	} else {
		return err
	}
}

func (f Files) PendingSince() (time.Time, bool) {
	fi, err := os.Lstat(filepath.Join(f.Dir, requestFile))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

func (f Files) DropRequest() (string, error) {
	b, _ := os.ReadFile(filepath.Join(f.Dir, requestFile))
	return strings.TrimSpace(string(b)), f.RemoveRequest()
}

func (f Files) Result() (*service.UpgradeResult, error) {
	b, err := os.ReadFile(filepath.Join(f.Dir, resultFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r service.UpgradeResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("read %s: %w", resultFile, err)
	}
	return &r, nil
}

// WriteResult replaces the result whole. Root must never write through a
// name planted by the unprivileged service that owns the directory.
func (f Files) WriteResult(r service.UpgradeResult) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := writeTemp(f.Dir, resultFile, b)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, filepath.Join(f.Dir, resultFile))
}

// RequestedRelease is the root runner's trust boundary, checked before
// downloading anything: it only accepts a plain vX.Y.Z newer than installed.
func (f Files) RequestedRelease(installed string) (string, error) {
	// No symlink, FIFO or device: the service owns the directory.
	file, err := os.OpenFile(filepath.Join(f.Dir, requestFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("refused: can't read the request: %w", err)
	}
	defer file.Close()
	if fi, err := file.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("refused: the request isn't a plain file")
	}
	b, err := io.ReadAll(io.LimitReader(file, 64))
	if err != nil {
		return "", fmt.Errorf("refused: can't read the request: %w", err)
	}
	to := strings.TrimSpace(string(b))
	switch {
	case !domain.IsRelease(to):
		// Not echoed: it is anything the service wrote.
		return "", errors.New("refused: the request names no Release like v1.2.3")
	case !domain.IsRelease(installed):
		return "", fmt.Errorf("refused: the installed Pantalan is %s, not a Release", installed)
	case !domain.NewerRelease(to, installed):
		return "", fmt.Errorf("refused: %s isn't newer than the installed %s", to, installed)
	}
	return to, nil
}

func (f Files) RemoveRequest() error {
	err := os.Remove(filepath.Join(f.Dir, requestFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// writeTemp writes a complete file readable by both the service and root.
func writeTemp(dir, name string, b []byte) (string, error) {
	f, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
