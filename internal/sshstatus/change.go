package sshstatus

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"golang.org/x/sys/unix"
)

const (
	stateDir     = "/var/lib/pantalan-ssh"
	stateFile    = stateDir + "/change.json"
	window       = 5 * time.Minute
	bootUnit     = "pantalan-ssh-recover.service"
	bootUnitPath = "/etc/systemd/system/" + bootUnit
	binary       = "/usr/local/bin/pantalan"
	bootService  = `[Unit]
Description=Restore unconfirmed Pantalan SSH sign-in settings
DefaultDependencies=no
After=local-fs.target
Before=ssh.service ssh.socket shutdown.target
Conflicts=shutdown.target
RequiresMountsFor=/etc/ssh /var/lib/pantalan-ssh /usr/local/bin/pantalan
ConditionPathExists=` + binary + `

[Service]
Type=oneshot
RemainAfterExit=yes
TimeoutStartSec=45s
ExecStart=` + binary + ` ssh-recover boot

[Install]
WantedBy=ssh.service ssh.socket
`
)

type journal struct {
	domain.SSHChange
	Before, After bool
	Expires       int64
	Root          string `json:",omitempty"`
	Password      string `json:",omitempty"`
}

func (j journal) needsRollback() bool {
	return j.State == domain.SSHChangePending || j.State == domain.SSHChangeRollbackFailed
}

func (j journal) restriction() (restriction, string) {
	if j.Password != "" {
		return passwordRestriction, j.Password
	}
	return rootRestriction, j.Root
}

func readJournal() (journal, error) {
	var j journal
	b, err := os.ReadFile(stateFile)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	err = json.Unmarshal(b, &j)
	return j, err
}

func (j journal) save() error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeFile(stateFile, b, 0600, true)
}

func monotonic() (int64, error) {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts)
	return ts.Nano(), err
}

func lock(block bool) (*os.File, error) {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(stateDir+"/lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	if !block {
		mode |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (System) ChangeSSH(ctx context.Context, req service.SSHChangeRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	// The Node, not the initiating connection, owns the transaction.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 22*time.Second)
	defer cancel()
	f, err := lock(false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errors.New("An SSH sign-in change is already in progress on this Node.")
	}
	if err != nil {
		return cannotSave(err)
	}
	defer f.Close()
	j, err := readJournal()
	if err != nil {
		return cannotSave(err)
	}
	if req.Action == domain.SSHApply {
		if j.needsRollback() {
			return errors.New("Finish the current SSH sign-in change or resolve its rollback failure first.")
		}
		if req.Password != "" {
			return apply(ctx, passwordRestriction, req.Password == domain.SSHDisable)
		}
		return apply(ctx, rootRestriction, req.Root == domain.SSHDisable)
	}
	if j.ID != req.ID || (!j.needsRollback() || (j.State == domain.SSHChangeRollbackFailed && req.Action != domain.SSHRevert)) {
		return errors.New("That SSH sign-in change is no longer pending.")
	}
	if req.Action == domain.SSHRevert {
		return j.rollback(ctx, false, "Reverted in the Dashboard.")
	}
	return j.confirm(ctx)
}

func apply(ctx context.Context, r restriction, disable bool) error {
	before, err := r.present()
	if err != nil {
		return errUnknownFragment
	}
	if before == disable {
		return fmt.Errorf("Pantalan's %s restriction has not changed.", r.name)
	}
	candidate, err := r.validateCandidate(ctx, disable)
	if err != nil {
		return err
	}
	if err := prepareBootRecovery(ctx); err != nil {
		return cannotSave(err)
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	mono, err := monotonic()
	if err != nil {
		return cannotSave(err)
	}
	deadline := time.Now().Add(window).UTC()
	j := journal{
		SSHChange: domain.SSHChange{ID: id, State: domain.SSHChangePending, Deadline: &deadline},
		Before:    before, After: disable, Expires: mono + window.Nanoseconds(),
	}
	expected, _, _ := r.splitOption(candidate)
	if r == passwordRestriction {
		j.Password = expected
	} else {
		j.Root = expected
	}
	if err := systemCommand(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--unit=pantalan-ssh-revert-"+id,
		"--on-active="+window.String(), "--timer-property=AccuracySec=1s", "--property=TimeoutStartSec=45s", binary, "ssh-recover", id); err != nil {
		return cannotSave(err)
	}
	if err := j.save(); err != nil {
		return cannotSave(err)
	}
	if err := r.activate(ctx, before, disable, candidate); err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if failure := j.rollback(rollbackCtx, false, "OpenSSH did not accept the change. Pantalan restored the previous settings."); failure != nil {
			return failure
		}
		fmt.Fprintln(os.Stderr, "activate SSH settings:", err)
		return errors.New("OpenSSH did not accept the change. Pantalan restored the previous settings.")
	}
	return nil
}

func (r restriction) activate(ctx context.Context, before, after bool, candidate []byte) error {
	present, err := r.present()
	if err != nil || present != before {
		return errUnknownFragment
	}
	if err := r.set(after); err != nil {
		return err
	}
	actual, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd"))
	if err != nil {
		return fmt.Errorf("validate installed SSH configuration: %w", err)
	}
	if hasMatch(debug) {
		return errConditional
	}
	if !bytes.Equal(candidate, actual) {
		want, got := bytes.Split(candidate, []byte("\n")), bytes.Split(actual, []byte("\n"))
		for i := range min(len(want), len(got)) {
			if !bytes.Equal(want[i], got[i]) {
				key, _, _ := bytes.Cut(got[i], []byte(" "))
				return fmt.Errorf("installed SSH configuration differs from the validated candidate at %s", key)
			}
		}
		return errors.New("the installed SSH configuration differs from the validated candidate")
	}
	return reloadSSH(ctx, false)
}

func (j journal) confirm(ctx context.Context) error {
	mono, monoErr := monotonic()
	if monoErr != nil || mono >= j.Expires {
		return errors.New("The five-minute SSH confirmation window has ended.")
	}
	r, expected := j.restriction()
	status := (System{}).ReadSSHStatus(ctx)
	managed := status.RootManaged
	if r == passwordRestriction {
		managed = status.PasswordManaged
	}
	if managed == nil || *managed != j.After {
		return errors.New("SSH settings changed or could not be verified. Revert and check this Node's SSH settings before trying again.")
	}
	actual, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd"))
	value, _, _ := r.splitOption(actual)
	if err != nil || hasMatch(debug) || value != expected || (j.After && !r.disabled(actual, debug)) {
		return errors.New("The current SSH policy differs from the pending change. Revert and check this Node's SSH settings.")
	}
	mono, err = monotonic()
	if err != nil || mono >= j.Expires {
		return errors.New("The five-minute SSH confirmation window has ended.")
	}
	j.State, j.Deadline = domain.SSHChangeConfirmed, nil
	if err := j.save(); err != nil {
		return cannotSave(err)
	}
	return nil
}

// Recover runs before SSH starts, when a transaction expires, or before
// removal of the binary. A timer from an earlier change is harmless.
func Recover(ctx context.Context, event string) error {
	boot, removing := event == "boot", event == "remove"
	if boot {
		// Apply starts this oneshot under the lock before it records a pending change.
		j, err := readJournal()
		if err != nil || !j.needsRollback() {
			return err
		}
	}
	f, err := lock(true)
	if err != nil {
		return err
	}
	defer f.Close()
	j, err := readJournal()
	if err != nil || !j.needsRollback() || (!boot && !removing && event != j.ID) {
		return err
	}
	reason := "Reverted when the five-minute confirmation window ended."
	switch {
	case boot:
		reason = "Reverted before SSH started after the Node rebooted."
	case removing:
		reason = "Reverted before removing Pantalan from the Node."
	}
	return j.rollback(ctx, boot, reason)
}

func (j journal) rollback(ctx context.Context, boot bool, reason string) error {
	r, _ := j.restriction()
	present, err := r.present()
	if err == nil && present != j.Before {
		err = r.set(j.Before)
	}
	if err == nil && !boot {
		err = reloadSSH(ctx, true)
	}
	j.State, j.Deadline, j.Reason = domain.SSHChangeReverted, nil, reason
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore SSH settings:", err)
		j.State = domain.SSHChangeRollbackFailed
		j.Reason = "Pantalan could not restore the previous settings. Check the SSH configuration on this Node."
		if errors.Is(err, errUnknownFragment) {
			j.Reason = errUnknownFragment.Error()
		}
	}
	if err := j.save(); err != nil {
		return cannotSave(err)
	}
	if j.State == domain.SSHChangeRollbackFailed {
		return errors.New("SSH rollback failed. " + j.Reason)
	}
	return nil
}

func reloadSSH(ctx context.Context, restoring bool) error {
	p, err := properties(ctx, "ssh.service", "MainPID", "KillMode", "ActiveState")
	if err != nil || p["KillMode"] != "process" {
		return errors.New("cannot safely restart the SSH service")
	}
	owners := map[string]bool{}
	if pid := p["MainPID"]; pid != "" && pid != "0" {
		owners[pid] = true
	}
	if !standardLaunch(ctx, owners) {
		return errors.New("SSH no longer uses the verified service configuration")
	}
	if err := os.MkdirAll("/run/sshd", 0755); err != nil {
		return err
	}
	if err := systemCommand(ctx, "/usr/sbin/sshd", "-t"); err != nil {
		return err
	}
	if p["ActiveState"] == "inactive" {
		socket, err := properties(ctx, "ssh.socket", "ActiveState")
		if err == nil && socket["ActiveState"] == "active" {
			return nil // the next socket activation reads the validated files
		}
	}
	action := "restart"
	if p["ActiveState"] != "active" {
		if !restoring || p["ActiveState"] != "failed" {
			return errors.New("the SSH listener is no longer active")
		}
		action = "start" // a failed candidate must not leave the old listener stopped
	}
	// A SIGHUP cannot re-bind systemd's socket. The distribution unit's
	// KillMode=process preserves sessions across a controlled restart.
	// Reset the rate counter so a prompt rollback is not itself rate-limited.
	if err := systemCommand(ctx, "/usr/bin/systemctl", "reset-failed", "ssh.service"); err != nil {
		return err
	}
	return systemCommand(ctx, "/usr/bin/systemctl", action, "ssh.service")
}

func prepareBootRecovery(ctx context.Context) error {
	_, err := os.Stat(binary)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(bootUnitPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := writeFile(bootUnitPath, []byte(bootService), 0644, false); err != nil {
			return err
		}
	case err != nil:
		return err
	case string(b) != bootService:
		return errors.New("the SSH recovery unit differs from Pantalan's unit")
	}
	if err := systemCommand(ctx, "/usr/bin/systemctl", "enable", bootUnit); err != nil {
		return err
	}
	// Mark the recovery job done for this boot before arming a change.
	return systemCommand(ctx, "/usr/bin/systemctl", "start", bootUnit)
}

func systemCommand(ctx context.Context, path string, args ...string) error {
	if out, err := exec.CommandContext(ctx, path, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %w: %s", path, args, err, out)
	}
	return nil
}

func cannotSave(err error) error {
	fmt.Fprintln(os.Stderr, "save SSH recovery state:", err)
	return errors.New("Pantalan could not save the Node's SSH recovery state. Read the current settings before trying again.")
}

func writeFile(path string, b []byte, mode os.FileMode, replace bool) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".pantalan-ssh-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(b)
	if err := errors.Join(writeErr, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if replace {
		err = os.Rename(f.Name(), path)
	} else {
		err = os.Link(f.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
