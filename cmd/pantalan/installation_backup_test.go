package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/service"
)

func TestInstallationBackupCLIRoundTripAndRotation(t *testing.T) {
	env := append(adminEnv(t), "PANTALAN_ADMIN_TOKEN=test-private-admin-token", "PANTALAN_WEBHOOK_SECRET=test-private-hook")
	createAdmin(t, env, "Alice")
	if got := runCLI(t, t.Context(), env, "tls", "regenerate"); got.code != 0 {
		t.Fatal(got.stderr)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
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
	setup := func(previous string) (*age.X25519Identity, service.RecoveryKit, string) {
		t.Helper()
		key, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"installation-backup-keys", "set-recipient", key.Recipient().String()}
		if previous != "" {
			args = append(args, previous)
		}
		got := runCLI(t, t.Context(), env, args...)
		var kit service.RecoveryKit
		if got.code != 0 || json.Unmarshal([]byte(got.stdout), &kit) != nil {
			t.Fatalf("set recipient (exit %d): %s", got.code, got.stderr)
		}
		return key, kit, got.stdout
	}
	create := func(dst string) cli {
		return runCLI(t, t.Context(), env, "installation-backup", "create", "--from-env", dst)
	}
	state := lookupIn(env)("PANTALAN_DATA_DIR")
	first := filepath.Join(dir, "first.backup")
	if got := create(first); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "signing identity") {
		t.Fatalf("capture without signing identity: %+v", got)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("failed capture left its destination: %v", err)
	}
	key1, kit1, _ := setup("")
	if got := create(first); got.code != 0 || !strings.Contains(got.stdout, kit1.RecipientFingerprint) {
		t.Fatalf("create first copy: %+v", got)
	}
	original := read(first)
	if bytes.Contains(original, []byte("SQLite format")) || bytes.Contains(original, []byte("test-private-")) || bytes.Contains(original, []byte(key1.String())) {
		t.Fatal("artifact contains plaintext secrets or SQLite data")
	}
	info, err := os.Stat(first)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("artifact is not private")
	}
	if got := create(first); got.code != 1 || !bytes.Equal(read(first), original) {
		t.Fatal("capture overwrote an existing artifact")
	}
	key2, kit2, external := setup(kit1.Revision)
	second := filepath.Join(dir, "second.backup")
	if got := create(second); got.code != 0 || !strings.Contains(got.stdout, kit2.RecipientFingerprint) {
		t.Fatalf("create rotated copy: %+v", got)
	}

	kitPath := write("dashboard.txt", fmt.Appendf(nil, "# Pantalan Recovery Kit\n# Installation ID: %s\n# Trusted signing fingerprint: %s\n%s\n", kit1.InstallationID, kit1.SigningFingerprint, key1.String()))
	externalPath := write("external.json", []byte(external))
	keyPath := write("age-key.txt", []byte("# managed separately\n"+key2.String()+"\n"))
	db := filepath.Join(state, "pantalan.db")
	before := read(db)
	offlineDir := filepath.Join(dir, "no-installation")
	verify := func(args ...string) cli {
		return runCLI(t, t.Context(), []string{"PANTALAN_DATA_DIR=" + offlineDir}, append([]string{"installation-backup", "verify"}, args...)...)
	}
	for _, tc := range []struct {
		args        []string
		fingerprint string
	}{
		{[]string{first, kitPath}, kit1.RecipientFingerprint},
		{[]string{second, externalPath, keyPath}, kit2.RecipientFingerprint},
	} {
		got := verify(tc.args...)
		var result installationbackup.Metadata
		if got.code != 0 || json.Unmarshal([]byte(got.stdout), &result) != nil || result.InstallationID != kit1.InstallationID || result.RecipientFingerprint != tc.fingerprint {
			t.Fatalf("verify copy: %+v", got)
		}
		if strings.Contains(got.stdout, "test-private-") || strings.Contains(got.stdout, "AGE-SECRET-KEY") {
			t.Fatal("verification leaked secrets")
		}
	}
	if got := verify(second, kitPath); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "wrong Recovery Key") || strings.Contains(got.stderr, key1.String()) {
		t.Fatal("rotated copy did not safely reject the old key")
	}
	if got := verify(filepath.Join(dir, "missing.backup"), kitPath); got.code != 1 || got.stdout != "" {
		t.Fatal("verification accepted a missing artifact")
	}
	if _, err := os.Stat(offlineDir); !os.IsNotExist(err) || !bytes.Equal(before, read(db)) || !bytes.Equal(original, read(first)) {
		t.Fatal("offline verification modified an input or installation")
	}
}
