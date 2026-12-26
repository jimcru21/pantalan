package installationbackup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestVerifyInstallationBackup(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	data := t.TempDir()
	cert, err := dashtls.Generate(t.Context(), data, now.Add(-900*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	hash, err := (password.Hasher{}).Hash("test-retained-admin-credential")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAdmin(t.Context(), domain.Admin{Username: "admin", PasswordHash: hash}); err != nil {
		t.Fatal(err)
	}
	kit, err := service.NewInstallationBackupKeyService(store, store).Generate(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	trust := domain.InstallationBackupTrust{InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint, RecoveryKey: kit.RecoveryKey}
	state := State{Snapshot: sqlite.CaptureInstallation, Check: func(ctx context.Context, image []byte) (domain.InstallationBackupKeyRecord, error) {
		return sqlite.CheckInstallation(ctx, image, password.ValidHash)
	}}
	capture := Capture{DataDir: data, Release: "v1.2.3", State: state, Settings: func() (map[string]string, error) {
		return map[string]string{"PANTALAN_ADMIN_TOKEN": "test-private-admin-token", "PANTALAN_WEBHOOK_SECRET": "test-private-webhook"}, nil
	}}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(data, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write := func(name string, dataBytes []byte) {
		t.Helper()
		path := filepath.Join(data, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, dataBytes, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pair := append(read(dashboardKey), read(dashboardCert)...)
	for _, name := range []string{"certs/letsencrypt/example.test", "certs/letsencrypt-staging/example.test+rsa", "certs/cloudflare-origin-ca/example.test"} {
		write(name, pair)
	}
	for _, name := range []string{"certs/letsencrypt/acme_account+key", "certs/letsencrypt-staging/acme_account.key", "certs/cloudflare-origin-ca/example.test+request"} {
		write(name, read(dashboardKey))
	}
	excluded := []string{"certs/letsencrypt/example.test+token", "certs/letsencrypt/challenge+http-01", "certs/letsencrypt/.example.test.tmp", "volumes/private", "database-backups/private", "docker/private", "builds/private", "logs/private", "app-nodes/private", "host-security/private"}
	for _, name := range excluded {
		write(name, []byte("excluded-plain-data"))
	}
	out := filepath.Join(data, "copy.backup")
	gotMeta, err := capture.Create(t.Context(), out, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	artifact := read("copy.backup")
	got, err := state.Verify(t.Context(), bytes.NewReader(artifact), trust, "v1.3.0", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.InstallationBackupArtifact != gotMeta || got.InstallationID != kit.InstallationID || got.RecipientFingerprint != kit.RecipientFingerprint || !got.CreatedAt.Equal(now) {
		t.Fatalf("verified unexpected installation metadata: %+v", got.InstallationBackupArtifact)
	}
	if want := []string{dashboardCert, "certs/cloudflare-origin-ca/example.test", "certs/letsencrypt-staging/example.test+rsa", "certs/letsencrypt/example.test"}; !slices.Equal(got.ExpiredCertificates, want) {
		t.Fatalf("expired Certificates = %v, want %v", got.ExpiredCertificates, want)
	}
	for _, name := range []string{settingsName, databaseName, dashboardKey, "certs/letsencrypt/acme_account+key", "certs/letsencrypt-staging/acme_account.key", "certs/cloudflare-origin-ca/example.test+request"} {
		if data, ok := got.File(name); !ok || len(data) == 0 {
			t.Fatalf("verified artifact is missing %s", name)
		}
	}
	inventory := got.FileNames()
	for _, name := range excluded {
		if slices.Contains(inventory, name) {
			t.Fatalf("verified artifact contains excluded file %s", name)
		}
	}
	if actual, err := dashtls.Load(t.Context(), data); err != nil || actual.Fingerprint() != cert.Fingerprint() {
		t.Fatal("capture or verification changed the source TLS identity")
	}

	metadata, _, signer, recipient, err := capture.collect(t.Context(), now, "")
	if err != nil {
		t.Fatal(err)
	}
	_, otherSigner, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	tampered := slices.Clone(artifact)
	tampered[len(tampered)-20] ^= 0x80
	wrongKey := trust
	wrongKey.RecoveryKey = other.String()
	wrongInstallation := trust
	wrongInstallation.InstallationID = "other-installation"
	changedMetadata := metadata
	changedMetadata.Format++
	bad := func(meta domain.InstallationBackupArtifact, key ed25519.PrivateKey, change func(files)) []byte {
		t.Helper()
		entries := make(files, len(got.files))
		for k, v := range got.files {
			entries[k] = v
		}
		if change != nil {
			change(entries)
		}
		f, err := os.CreateTemp(t.TempDir(), "signed-*")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(seal(t.Context(), f, meta, entries, key, recipient), f.Close()); err != nil {
			t.Fatal(err)
		}
		payload, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	fresh := t.TempDir()
	if _, err := dashtls.Generate(t.Context(), fresh, now); err != nil {
		t.Fatal(err)
	}
	mismatch, err := os.ReadFile(filepath.Join(fresh, "tls", "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		artifact      []byte
		trust         domain.InstallationBackupTrust
		release, want string
	}{
		{"truncated header", artifact[:8], trust, "v1.2.3", "truncated"},
		{"truncated ciphertext", artifact[:len(artifact)-1], trust, "v1.2.3", "truncation"},
		{"tampered ciphertext", tampered, trust, "v1.2.3", "damage"},
		{"appended bytes", append(slices.Clone(artifact), 1), trust, "v1.2.3", "damage"},
		{"substituted signer", bad(metadata, otherSigner, nil), trust, "v1.2.3", "signing fingerprint"},
		{"wrong key", artifact, wrongKey, "v1.2.3", "wrong Recovery Key"},
		{"wrong installation", artifact, wrongInstallation, "v1.2.3", "installation ID"},
		{"older release", artifact, trust, "v1.2.2", "newer compatible Release"},
		{"newer format", bad(changedMetadata, signer, nil), trust, "v1.3.0", "unsupported Installation Backup format"},
		{"missing SQLite", bad(metadata, signer, func(f files) { delete(f, databaseName) }), trust, "v1.2.3", "missing pantalan.db"},
		{"invalid SQLite", bad(metadata, signer, func(f files) { f[databaseName] = []byte("test-private-invalid-sqlite") }), trust, "v1.2.3", "SQLite"},
		{"missing configuration", bad(metadata, signer, func(f files) { delete(f, settingsName) }), trust, "v1.2.3", "missing settings.json"},
		{"missing Admin Token", bad(metadata, signer, func(f files) { f[settingsName] = []byte(`{}`) }), trust, "v1.2.3", "missing PANTALAN_ADMIN_TOKEN"},
		{"secret in malformed settings", bad(metadata, signer, func(f files) {
			f[settingsName] = []byte(`{"PANTALAN_ADMIN_TOKEN":"token","PANTALAN_WORKERS":"test-private-config"}`)
		}), trust, "v1.2.3", "PANTALAN_WORKERS"},
		{"missing dashboard identity", bad(metadata, signer, func(f files) { delete(f, dashboardKey) }), trust, "v1.2.3", "missing tls/key.pem"},
		{"mismatched certificate key", bad(metadata, signer, func(f files) { f[dashboardKey] = mismatch }), trust, "v1.2.3", "mismatched Certificate and private key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := state.Verify(t.Context(), bytes.NewReader(tc.artifact), tc.trust, tc.release, now); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "test-private-") || strings.Contains(err.Error(), "AGE-SECRET-KEY") {
				t.Fatalf("Verify returned %v, want safe %q error", err, tc.want)
			}
		})
	}
}

func TestCaptureRejectsIncompleteIdentityWithoutPublishing(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "incomplete.backup")
	c := Capture{DataDir: dir, Release: "v1.0.0", Settings: func() (map[string]string, error) {
		return map[string]string{"PANTALAN_ADMIN_TOKEN": "test-private-admin-token"}, nil
	}, State: State{Snapshot: func(context.Context, string) ([]byte, error) { return []byte("unused"), nil }}}
	if _, err := c.Create(t.Context(), dest, time.Now(), nil); err == nil || !strings.Contains(err.Error(), "Dashboard TLS identity") {
		t.Fatalf("capture without Dashboard identity = %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("incomplete backup left files: %v, %v", entries, err)
	}
}
