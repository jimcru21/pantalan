package main

import (
	"bytes"
	"context"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestInstallationRestoreStagesVerifiedState(t *testing.T) {
	const webhook = " a '$`\"\\\nsecond line "
	env := append(adminEnv(t), "PANTALAN_ADMIN_TOKEN=test-private-token", "PANTALAN_WEBHOOK_SECRET="+webhook,
		"PANTALAN_PUBLIC_IP=192.0.2.1", "PANTALAN_DASHBOARD_ADDR=:9443", "PANTALAN_FIREWALL=ufw")
	createAdmin(t, env, "Alice")
	source := lookupIn(env)("PANTALAN_DATA_DIR")
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	cli := func(args ...string) string {
		t.Helper()
		got := runCLI(t, t.Context(), env, args...)
		if got.code != 0 {
			t.Fatalf("%s: %s %s", args[0], got.stdout, got.stderr)
		}
		return got.stdout
	}
	cli("tls", "regenerate")
	kit := cli("installation-backup-keys", "set-recipient", key.Recipient().String())
	dir := t.TempDir()
	write := func(name, contents string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	// Schema 69 has the signing identity but requires pending migrations to
	// verify the backup. Build it from historical SQL, not by rewinding the
	// current schema, so future migrations cannot leak into this fixture.
	const backupSchema = 69
	prepareInstallationBackupSchema(t, source, backupSchema)
	artifact := filepath.Join(dir, "installation.backup")
	cli("installation-backup", "create", "--from-env", artifact)
	kitPath, keyPath := write("kit.json", kit), write("key.txt", key.String())
	stage := filepath.Join(dir, "new")
	for _, tc := range []struct{ artifact, key, want string }{
		{artifact, write("wrong.txt", "not an age private key"), "invalid Recovery Key"},
		{write("damaged.backup", string(read(artifact)[:8])), keyPath, "truncated"},
	} {
		if got := runCLI(t, t.Context(), nil, "installation-backup", "restore-stage", stage, tc.artifact, kitPath, tc.key); got.code != 1 ||
			!strings.Contains(got.stderr, tc.want) || strings.Contains(got.stderr, key.String()) {
			t.Fatalf("stage invalid input: %+v", got)
		}
		if _, err := os.Lstat(stage); !os.IsNotExist(err) {
			t.Fatalf("invalid input left a restore stage: %v", err)
		}
	}
	cli("installation-backup", "restore-stage", stage, artifact, kitPath, keyPath)
	retry := filepath.Join(dir, "retry")
	cli("installation-backup", "restore-stage", retry, artifact, kitPath, keyPath)
	restored := filepath.Join(stage, "data")
	if !bytes.Equal(read(filepath.Join(restored, "recovery-mode")), read(filepath.Join(retry, "data", "recovery-mode"))) {
		t.Fatal("retrying the same artifact changed the recovery handoff")
	}
	if !bytes.Equal(read(filepath.Join(source, "tls/key.pem")), read(filepath.Join(restored, "tls/key.pem"))) {
		t.Fatal("restore did not preserve the Dashboard TLS identity")
	}
	settings, err := config.InstalledSettings(filepath.Join(stage, "pantalan.env"), "/var/lib/pantalan")
	if err != nil || settings["PANTALAN_ADMIN_TOKEN"] != "test-private-token" || settings["PANTALAN_WEBHOOK_SECRET"] != webhook ||
		settings["PANTALAN_DASHBOARD_ADDR"] != ":9443" || settings["PANTALAN_PUBLIC_IP"] != "" {
		t.Fatal("restored environment did not preserve portable settings")
	}
	if err := filepath.WalkDir(stage, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && bytes.Contains(read(path), []byte(key.String())) {
			t.Error("restore stage contains the private Recovery Key")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	bootEnv := []string{
		"PANTALAN_DATA_DIR=" + restored, "PANTALAN_ADMIN_TOKEN=test-private-token",
		"PANTALAN_DASHBOARD_ADDR=127.0.0.1:0", "PANTALAN_ADMIN_TOOLS_ADDR=127.0.0.1:0",
		"PANTALAN_PROXY_ADDR=127.0.0.1:0", "PANTALAN_PROXY_TLS_ADDR=127.0.0.1:0",
	}
	if got := runCLI(t, t.Context(), bootEnv, "admin", "show"); got.code != 0 || strings.TrimSpace(got.stdout) != "alice" {
		t.Fatalf("read restored Admin: %+v", got)
	}
	dbPath := filepath.Join(restored, "pantalan.db")
	if got := userVersion(t, dbPath); got != backupSchema {
		t.Fatalf("staged schema version = %d, want original version %d", got, backupSchema)
	}
	before := read(dbPath)
	if got := runCLI(t, t.Context(), bootEnv, "admin", "enrollment-code"); got.code == 0 || got.stdout != "" {
		t.Fatal("an Enrollment code was issued before the restored database entered Recovery Mode")
	}
	if got := runCLI(t, t.Context(), bootEnv, "serve"); got.code != 1 || !strings.Contains(got.stdout, "Recovery Mode") {
		t.Fatalf("ordinary startup not blocked: %+v", got)
	}
	if !bytes.Equal(before, read(dbPath)) {
		t.Fatal("ordinary startup changed the restored database")
	}
	// Restart twice through the installer's entry point, using a real
	// systemd-style notification socket.
	socket := "@pantalan-restore-" + filepath.Base(dir) + "-" + key.Recipient().String()
	listener, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	boot := func(want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		done := make(chan int, 1)
		go func() { done <- runCLI(t, ctx, append(bootEnv, "NOTIFY_SOCKET="+socket), "recovery-boot").code }()
		if err := listener.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			cancel()
			t.Fatal(err)
		}
		var reply [256]byte
		n, _, err := listener.ReadFromUnix(reply[:])
		cancel()
		if code := <-done; code != 0 || err != nil || string(reply[:n]) != want {
			t.Fatalf("unexpected readiness: code=%d, error=%v, reply=%q, want %q", code, err, reply[:n], want)
		}
	}
	const recoveryReady = "READY=1\nSTATUS=Recovery Mode: normal startup is disabled"
	boot(recoveryReady)
	if got := runCLI(t, t.Context(), bootEnv, "admin", "enrollment-code"); got.code != 0 {
		t.Fatalf("issue Enrollment code during Recovery Mode: %s", got.stderr)
	} else {
		passwordLine(t, got.stdout)
	}
	boot(recoveryReady)
	if got := runCLI(t, t.Context(), bootEnv, "serve"); got.code != 1 || !strings.Contains(got.stdout, "Recovery Mode") {
		t.Fatalf("ordinary startup not blocked after recovery boots: %+v", got)
	}
	// The API's complete action is tested at the HTTP seam. Here verify
	// that the installed unit consumes its durable completion exactly once.
	store, err := sqlite.Open(t.Context(), restored)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.RecoveryState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state.AccessReviewed, state.OriginalFenced, state.Activated, state.Complete = true, true, true, true
	if err := store.SaveRecoveryState(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(restored+".restore", 0o700); err != nil {
		t.Fatal(err)
	}
	boot("READY=1\nSTATUS=Recovery Mode: normal startup is disabled")
	if err := os.Remove(restored + ".restore"); err != nil {
		t.Fatal(err)
	}
	boot("READY=1")
	if _, err := os.Stat(filepath.Join(restored, "recovery-mode")); !os.IsNotExist(err) {
		t.Fatalf("fully reconciled installation retained recovery handoff: %v", err)
	}
	boot("READY=1")
}

func prepareInstallationBackupSchema(t *testing.T, dataDir string, version int) {
	t.Helper()
	current := filepath.Join(dataDir, sqlite.FileName)
	historical := filepath.Join(t.TempDir(), sqlite.FileName)
	db, err := sql.Open("sqlite", historical)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := filepath.Glob("../../internal/store/sqlite/migrations/*.sql")
	if err != nil || len(files) < version {
		t.Fatalf("find migrations through schema %d: %d files, error %v", version, len(files), err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, file := range files[:version] {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(t.Context(), string(body)); err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
	}
	if _, err := tx.ExecContext(t.Context(), "ATTACH DATABASE ? AS current_installation", current); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO admin
		SELECT id, username, password_hash, failed_logins, last_failed_at, created_at, password_changed_at FROM current_installation.admin;
		INSERT INTO installation_backup_keys SELECT * FROM current_installation.installation_backup_keys;
		PRAGMA user_version = `+strconv.Itoa(version)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(historical, current); err != nil {
		t.Fatal(err)
	}
}
