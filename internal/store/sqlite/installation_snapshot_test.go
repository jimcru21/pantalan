package sqlite

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/password"
)

func installationSnapshotFixture(t *testing.T) (string, *Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now()
	const fixtureHash = "$argon2id$v=19$m=65536,t=3,p=4$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := store.CreateAdmin(t.Context(), domain.Admin{Username: "admin", PasswordHash: fixtureHash, CreatedAt: now, PasswordChangedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceInstallationBackupRecipient(t.Context(), "", domain.InstallationBackupKeyRecord{
		InstallationID: "installation", SigningSeed: bytes.Repeat([]byte{1}, 32), Recipient: "fixture-recipient", Revision: "committed",
	}); err != nil {
		t.Fatal(err)
	}
	return dir, store
}

func TestCaptureInstallationIncludesCommittedWALDuringWrite(t *testing.T) {
	dir, store := installationSnapshotFixture(t)
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `UPDATE installation_backup_keys SET revision = 'uncommitted', signing_seed = zeroblob(32)`); err != nil {
		t.Fatal(err)
	}

	image, err := CaptureInstallation(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := CheckInstallation(t.Context(), image, password.ValidHash)
	if err != nil {
		t.Fatal(err)
	}
	if keys.InstallationID != "installation" || keys.Revision != "committed" || !bytes.Equal(keys.SigningSeed, bytes.Repeat([]byte{1}, 32)) {
		t.Fatal("snapshot omitted the committed signing identity or included uncommitted changes")
	}
}

func TestCheckInstallationRejectsInvalidImages(t *testing.T) {
	if _, err := CheckInstallation(t.Context(), []byte("not a database"), password.ValidHash); err == nil {
		t.Fatal("accepted an invalid SQLite image")
	}
	for _, tc := range []struct{ query, want string }{
		{`PRAGMA user_version = 99999`, "newer"},
		{`PRAGMA user_version = 0`, "initialized"},
		{`DELETE FROM admin`, "Admin"},
		{`UPDATE admin SET password_hash = 'secret-not-a-valid-hash'`, "Admin credentials"},
		{`DELETE FROM installation_backup_keys`, "identity"},
		{`DROP TABLE ssh_bans`, "schema is incomplete"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir, store := installationSnapshotFixture(t)
			if _, err := store.db.ExecContext(t.Context(), tc.query); err != nil {
				t.Fatal(err)
			}
			image, err := CaptureInstallation(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := CheckInstallation(t.Context(), image, password.ValidHash); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret-not-a-valid-hash") {
				t.Fatalf("expected %q diagnostic, got %v", tc.want, err)
			}
		})
	}
}

func TestCheckInstallationRejectsBrokenForeignKeys(t *testing.T) {
	dir, store := installationSnapshotFixture(t)
	conn, err := store.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), `
		PRAGMA foreign_keys = OFF;
		CREATE TABLE orphan_fixture (owner INTEGER REFERENCES admin(id));
		INSERT INTO orphan_fixture (owner) VALUES (2);
	`); err != nil {
		t.Fatal(err)
	}
	image, err := CaptureInstallation(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CheckInstallation(t.Context(), image, password.ValidHash); err == nil || !strings.Contains(err.Error(), "foreign keys") || strings.Contains(err.Error(), "orphan_fixture") {
		t.Fatalf("expected a sanitized foreign-key failure, got %v", err)
	}
}

func TestCheckInstallationRunsPendingMigrationsWithoutChangingImage(t *testing.T) {
	dir, store := installationSnapshotFixture(t)
	// The identity table is already present, so replaying the migration
	// that creates it must fail despite an otherwise intact database.
	if _, err := store.db.ExecContext(t.Context(), `PRAGMA user_version = 68`); err != nil {
		t.Fatal(err)
	}
	image, err := CaptureInstallation(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(image)
	if _, err := CheckInstallation(t.Context(), image, password.ValidHash); err == nil || !strings.Contains(err.Error(), "migrate") || strings.Contains(err.Error(), "installation_backup_keys") {
		t.Fatalf("expected a sanitized migration failure, got %v", err)
	}
	if !bytes.Equal(image, original) {
		t.Fatal("migration changed the input image")
	}
	if got := snapshots(t, dir); len(got) != 0 {
		t.Fatalf("verification created disk snapshots: %v", got)
	}
}

func TestCaptureInstallationHonorsCancellation(t *testing.T) {
	dir, _ := installationSnapshotFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CaptureInstallation(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("capture on canceled context: %v", err)
	}
}
