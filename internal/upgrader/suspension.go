package upgrader

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"golang.org/x/sys/unix"
)

const resumeFile = "upgrade-resume-request"

func (f Files) suspensionPath() string {
	if f.SuspensionPath != "" {
		return f.SuspensionPath
	}
	return installationstate.AutomaticUpgradeSuspension
}

// Suspension also detects a killed SSH installer; its interrupted attempt is
// retained until explicit resumption, even if a subsequent manual Upgrade works.
func (f Files) Suspension() (reason string, err error) {
	reason, _, err = f.suspension()
	return reason, err
}

func (f Files) suspension() (reason, token string, err error) {
	for _, suffix := range []string{"", ".attempt", ".runner-attempt"} {
		path := f.suspensionPath() + suffix
		file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		reason, token, err = readSuspension(file, suffix != "")
		file.Close()
		if reason != "" || err != nil {
			return reason, token, err
		}
	}
	return "", "", nil
}

func readSuspension(file *os.File, attempt bool) (reason, token string, err error) {
	info, err := file.Stat()
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", "", errors.New("invalid automatic Upgrade suspension file")
	}
	if attempt {
		// The installer locks the inode before publishing it. A live attempt
		// should not be announced as a failure.
		if err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
			return "", "", nil
		} else if err != nil {
			return "", "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", "", err
	}
	if pathInfo, err := os.Stat(file.Name()); errors.Is(err, os.ErrNotExist) || err == nil && !os.SameFile(info, pathInfo) {
		return "", "", nil // the installer removed or superseded the attempt
	} else if err != nil {
		return "", "", err
	}
	reason = strings.TrimSpace(string(b))
	if reason == "" {
		return "", "", errors.New("empty automatic Upgrade suspension reason")
	}
	token = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(b, "%d:%d", info.Sys().(*syscall.Stat_t).Ino, info.ModTime().UnixNano())))
	return reason, token, nil
}

func (f Files) RequestResume(expected string) error {
	reason, token, err := f.suspension()
	if err != nil {
		return err
	}
	if token == "" || expected != reason {
		return fmt.Errorf("%w: the automatic Upgrade suspension changed; review its current reason", domain.ErrConflict)
	}
	return f.request(resumeFile, token)
}

func (f Files) ResumePending() bool {
	_, err := os.Lstat(filepath.Join(f.Dir, resumeFile))
	return err == nil
}

func (f Files) ResumeRequest() (string, error) { return f.readRequest(resumeFile) }
func (f Files) RemoveResumeRequest() error     { return f.removeRequest(resumeFile) }

// Resume is run by root under the installer lock. A request held before a
// recovery or a different failure does not authorize clearing its suspension.
func (f Files) Resume(token string) error {
	if err := installationstate.CheckNormalStartup(f.Dir); err != nil {
		return err
	}
	_, current, err := f.suspension()
	if err != nil {
		return err
	}
	if current == "" || token != current {
		return errors.New("the automatic Upgrade suspension changed; request resumption again")
	}
	path := f.suspensionPath()
	for _, name := range []string{filepath.Join(f.Dir, "upgrade-suspension-notified"), path + ".attempt", path + ".runner-attempt", path} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return syncDir(filepath.Dir(path))
}

// BeginRunnerAttempt leaves a readable reason even if systemd kills the runner
// before it can record an outcome, including during the installer download.
func (f Files) BeginRunnerAttempt(reason string) (finish func(bool) error, err error) {
	path := f.suspensionPath() + ".runner-attempt"
	dir := filepath.Dir(path)
	tmp, err := writeTemp(dir, filepath.Base(path), []byte(reason+"\n"))
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	file, err := os.Open(tmp)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX); err == nil {
		err = os.Link(tmp, path)
	}
	if err != nil {
		file.Close()
		if errors.Is(err, os.ErrExist) {
			return nil, nil // a previous interrupted Upgrade already left its reason
		}
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		file.Close()
		return nil, err
	}
	return func(keep bool) error {
		defer file.Close()
		if keep {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return syncDir(dir)
	}, nil
}

func (f Files) RecordFailure(reason string) error {
	path := f.suspensionPath()
	tmp, err := writeTemp(filepath.Dir(path), filepath.Base(path), []byte(reason+"\n"))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	// Keep the first unresolved reason, including a Local recovery marker.
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
