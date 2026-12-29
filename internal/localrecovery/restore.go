package localrecovery

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/pantalan/pantalan/internal/installationstate"
)

const (
	pendingRestore = Directory + "/restore-in-progress"
	legacyRetry    = Directory + "/bootstrap-retry"
	recoveryBoot   = "pantalan-recovery-v1"
	bootOverride   = "zz-pantalan-local-recovery.conf"
	bootPath       = unitDir + "pantalan.service.d/" + bootOverride
	mainUnit       = "pantalan.service"
	upgradePath    = "pantalan-upgrade.path"
	upgradeUnit    = "pantalan-upgrade.service"
)

var errLegacyBoot = errors.New("the Release predates the Recovery Mode handoff")

func checkRecoveryBoot(ctx context.Context, binary, release string) error {
	scratch, err := os.MkdirTemp("", "pantalan-recovery-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := prepareHandoff(scratch, [16]byte{}); err != nil {
		return err
	}
	// --check probes the protocol, not the database (Validate checks it).
	if err := os.WriteFile(filepath.Join(scratch, "pantalan.db"), []byte{1}, 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, binary, "recovery-boot", "--check")
	cmd.Env = []string{"PANTALAN_DATA_DIR=" + scratch}
	out, err := cmd.CombinedOutput()
	if err == nil && string(out) == recoveryBoot+"\n" {
		return nil
	}
	// The published legacy CLI prints the same usage for unknown commands
	// as it does with no arguments. A broken modern probe is not legacy.
	if err != nil && ctx.Err() == nil && strings.HasPrefix(string(out), "Usage:") {
		help := exec.CommandContext(ctx, binary)
		help.Env = cmd.Env
		usage, _ := help.CombinedOutput()
		if string(out) == string(usage) {
			return fmt.Errorf("Release %s: %w", release, errLegacyBoot)
		}
	}
	return fmt.Errorf("Release %s failed the Recovery Mode handoff check", release)
}

// Restore revalidates the confirmed point while holding the same lock as the
// installer. The durable systemd fence stays in place if publication fails.
func Restore(ctx context.Context, id string) error {
	unlock, err := installationstate.LockInstaller()
	if err != nil {
		return err
	}
	defer unlock()
	point, err := Validate(ctx, id)
	if err != nil {
		return err
	}
	legacy := point.BootstrapTarget != ""
	if err := checkRestoreLayout(ctx); err != nil {
		return err
	}
	if _, err := os.Lstat(DataDir + ".restore"); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("an Installation Backup restore is incomplete; retry it with the original inputs")
	}
	state, err := os.Lstat(DataDir)
	if err != nil || !state.IsDir() {
		return errors.New("the installed Pantalan data directory is missing or not a directory")
	}
	owner := state.Sys().(*syscall.Stat_t)
	dbOwner := point.Files[dbPath]
	if owner.Uid == 0 || dbOwner.UID != owner.Uid || dbOwner.GID != owner.Gid {
		return errors.New("the Local recovery point does not match the installed Pantalan service account")
	}
	if err := ensureParent(installationstate.AutomaticUpgradeSuspension, 0, int(owner.Gid)); err != nil {
		return err
	}
	if err := ensureParent("/"+bootPath, 0, 0); err != nil {
		return err
	}
	previous, err := os.ReadFile(pendingRestore)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil && string(previous) != id+"\n" {
		return fmt.Errorf("an interrupted Local recovery must be retried with point %s", strings.TrimSpace(string(previous)))
	}

	// Install only the fence first, without changing how the running Release
	// starts if the process dies before the durable receipt can be written.
	override := "[Unit]\nConditionPathExists=!" + pendingRestore + "\n"
	boot := override + "[Service]\nType=notify\nNotifyAccess=main\nUnsetEnvironment=PANTALAN_DATA_DIR\nExecStart=\nExecStart=/" + binPath + " recovery-boot\n"
	legacyBoot := override + "[Unit]\nConditionPathExists=!" + legacyRetry + "\n[Service]\nExecStart=\nExecStart=/bin/false\n"
	if err := private("/"+bootPath, 0o644); errors.Is(err, fs.ErrNotExist) {
		if err := writeRestoreFile("/"+bootPath, override, 0o644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		body, err := os.ReadFile("/" + bootPath)
		if err != nil || string(body) != override && string(body) != boot && string(body) != legacyBoot {
			return errors.New("unexpected content in the reserved Local recovery systemd drop-in")
		}
	}
	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := writeRestoreFile(pendingRestore, id+"\n", 0o600); err != nil {
		return err
	}
	if err := writeRestoreFile(installationstate.AutomaticUpgradeSuspension, "local-recovery: "+point.ID+"\n", 0o644); err != nil {
		return err
	}
	if err := stopUnits(ctx, upgradePath, upgradeUnit, mainUnit); err != nil {
		return err
	}
	if err := publishPoint(ctx, point, owner); err != nil {
		return err
	}
	if legacy {
		boot = legacyBoot
		if err := writeRestoreFile(legacyRetry, point.ID+"\n", 0o600); err != nil {
			return err
		}
	} else if err := removeRestoreFile(legacyRetry); err != nil {
		return err
	}
	if err := writeRestoreFile("/"+bootPath, boot, 0o644); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := checkRestoreLayout(ctx); err != nil {
		return err
	}
	// Do not release the fence if something outside the saved unit (for
	// example a later systemd drop-in) would boot ordinary startup instead.
	out, err := systemctl(ctx, "show", "-p", "FragmentPath", "-p", "Type", "-p", "ExecStart", mainUnit)
	if err != nil {
		return err
	}
	if legacy {
		if !strings.Contains(out, "FragmentPath=/"+unitDir+mainUnit+"\n") ||
			!strings.Contains(out, "ExecStart={ path=/bin/false ; argv[]=/bin/false ;") {
			return errors.New("systemd did not fence the legacy Release; check pantalan.service overrides and retry")
		}
		return removeRestoreFile(pendingRestore)
	}
	if !strings.Contains(out, "FragmentPath=/"+unitDir+mainUnit+"\n") || !strings.Contains(out, "Type=notify\n") ||
		!strings.Contains(out, "ExecStart={ path=/"+binPath+" ; argv[]=/"+binPath+" recovery-boot ;") {
		return errors.New("systemd is not configured to boot the restored Release in Recovery Mode; check pantalan.service overrides and retry")
	}
	if _, err := systemctl(ctx, "reset-failed", mainUnit); err != nil {
		return err
	}
	for _, unit := range units {
		if _, ok := point.Files[unitDir+unit]; ok && (strings.HasSuffix(unit, ".socket") || unit == upgradePath) {
			if _, err := systemctl(ctx, "enable", "--now", unit); err != nil {
				return err
			}
		}
	}
	if err := removeRestoreFile(pendingRestore); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "enable", "--now", mainUnit); err != nil {
		return err
	}
	_, err = systemctl(ctx, "is-active", mainUnit)
	return err
}

// CheckBootstrapRetry only authorizes the target of an already restored
// legacy point. The caller must hold the installer lock.
func CheckBootstrapRetry(ctx context.Context, target string) error {
	if err := private(legacyRetry, 0o600); err != nil {
		return err
	}
	id, err := os.ReadFile(legacyRetry)
	if err != nil {
		return err
	}
	point, err := Validate(ctx, strings.TrimSuffix(string(id), "\n"))
	if err != nil {
		return err
	}
	if point.BootstrapTarget == "" || point.BootstrapTarget != target {
		return fmt.Errorf("the fenced installation can only retry bootstrap Release %s", point.BootstrapTarget)
	}
	if sum, err := digest("/" + binPath); err != nil || sum != point.Files[binPath].SHA256 {
		return errors.New("the fenced installation no longer matches the restored Release")
	}
	release, err := installationstate.Lock(ctx, DataDir)
	if err != nil {
		return err
	}
	defer release()
	_, err = installationstate.RequireRecovery(DataDir)
	return err
}

func checkRestoreLayout(ctx context.Context) error {
	if body, err := os.ReadFile("/" + envPath); err == nil {
		if strings.Contains(string(body), "PANTALAN_DATA_DIR") {
			return errors.New("Local recovery cannot preserve a custom data directory in the installed environment file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	environment, err := systemctl(ctx, "show-environment")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(environment, "\n") {
		if strings.HasPrefix(line, "PANTALAN_DATA_DIR=") {
			return errors.New("Local recovery cannot preserve a custom systemd data directory")
		}
	}
	unit, err := systemctl(ctx, "show", "-p", "EnvironmentFiles", "-p", "Environment", "-p", "PassEnvironment",
		"-p", "RootDirectory", "-p", "RootImage", "-p", "BindPaths", "-p", "BindReadOnlyPaths", "-p", "TemporaryFileSystem", mainUnit)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(unit, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "EnvironmentFiles":
			if value == "" || value == "/"+envPath+" (ignore_errors=no)" {
				continue
			}
		case "Environment", "PassEnvironment":
			if !strings.Contains(value, "PANTALAN_DATA_DIR") {
				continue
			}
		default:
			if value == "" {
				continue
			}
		}
		return errors.New("Local recovery cannot preserve an overridden systemd data directory, environment file or mount layout")
	}
	return nil
}

func publishPoint(ctx context.Context, point Point, owner *syscall.Stat_t) error {
	release, err := installationstate.Lock(ctx, DataDir)
	if err != nil {
		return err
	}
	defer release()
	// Each new attempt gets its own generation, even for an older point
	// that itself already contains a completed Recovery Mode checklist.
	var nonce [16]byte
	rand.Read(nonce[:])
	scratch, err := os.MkdirTemp(Directory, ".handoff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := prepareHandoff(scratch, nonce); err != nil {
		return err
	}
	if err := copyRestoreFile(filepath.Join(scratch, "recovery-mode"), DataDir+"/recovery-mode", Member{Mode: 0o644}); err != nil {
		return err
	}
	for _, name := range []string{dbPath + "-wal", dbPath + "-shm", dbPath + "-journal", dataPath + "upgrade-request", dataPath + "upgrade-resume-request", dataPath + "upgrade-automatic", dataPath + "upgrade-suspension-notified"} {
		if err := removeRestoreFile("/" + name); err != nil {
			return err
		}
	}
	if err := removeNewerUnits(ctx, point); err != nil {
		return err
	}
	for name, meta := range point.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		uid, gid := 0, 0
		switch {
		case strings.HasPrefix(name, dataPath):
			uid, gid = int(owner.Uid), int(owner.Gid)
		case name == envPath || name == "etc/pantalan/installed":
			gid = int(owner.Gid)
		}
		if err := ensureParent("/"+name, uid, gid); err != nil {
			return err
		}
		if err := copyRestoreFile(pointFile(point, name), "/"+name, meta); err != nil {
			return fmt.Errorf("restore %s: %w", name, err)
		}
	}
	if point.BootstrapTarget != "" {
		// Invalidate sessions even though an old controller will not boot.
		db, err := sql.Open("sqlite", "file:/"+dbPath+"?mode=rw")
		if err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, "DELETE FROM sessions")
		return errors.Join(err, db.Close())
	}
	return nil
}

func prepareHandoff(dir string, nonce [16]byte) error {
	release, err := installationstate.Lock(context.Background(), dir)
	if err != nil {
		return err
	}
	defer release()
	return installationstate.StageRecovery(dir, nonce)
}

func pointFile(p Point, name string) string { return filepath.Join(Directory, p.ID, filesDir, name) }

func stopUnits(ctx context.Context, names ...string) error {
	for _, name := range names {
		state, err := systemctl(ctx, "show", "-p", "LoadState", "--value", name)
		if err != nil {
			return err
		}
		if state != "not-found\n" {
			if _, err := systemctl(ctx, "stop", name); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeNewerUnits(ctx context.Context, point Point) error {
	for _, unit := range units {
		base := unitDir + unit
		if _, saved := point.Files[base]; !saved {
			if strings.HasSuffix(unit, ".socket") {
				if err := stopUnits(ctx, unit); err != nil {
					return err
				}
			}
			if err := removeRestoreFile("/" + base); err != nil {
				return err
			}
		}
		dir := base + ".d"
		info, err := os.Lstat("/" + dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return fmt.Errorf("%s is not a systemd drop-in directory", dir)
		}
		entries, err := os.ReadDir("/" + dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := dir + "/" + entry.Name()
			if _, saved := point.Files[name]; !saved && allowed(name) {
				if err := removeRestoreFile("/" + name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Paths are limited by the manifest. Never publish through a linked parent.
func ensureParent(path string, uid, gid int) error {
	var dir string
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(path), "/"), "/") {
		dir += "/" + part
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(dir, 0o750); err != nil {
				return err
			}
			if err := os.Chown(dir, uid, gid); err != nil {
				return err
			}
			if err := syncDirectory(filepath.Dir(dir)); err != nil {
				return err
			}
		} else if err != nil || !info.IsDir() {
			return fmt.Errorf("%s is not an installation directory", dir)
		}
	}
	return nil
}

func copyRestoreFile(from, to string, meta Member) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	return replaceRestoreFile(to, f, meta)
}

func writeRestoreFile(path, contents string, mode uint32) error {
	return replaceRestoreFile(path, strings.NewReader(contents), Member{Mode: mode})
}

func replaceRestoreFile(path string, src io.Reader, meta Member) error {
	// A fixed sibling lets retry remove a partial copy after SIGKILL.
	tmp := path + ".local-recovery-new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	defer os.Remove(tmp)
	if err := writeFile(tmp, 0o600, func(f *os.File) error {
		if _, err := io.Copy(f, src); err != nil {
			return err
		}
		if err := f.Chown(int(meta.UID), int(meta.GID)); err != nil {
			return err
		}
		return f.Chmod(fs.FileMode(meta.Mode))
	}); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func removeRestoreFile(path string) error {
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", args...)
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
