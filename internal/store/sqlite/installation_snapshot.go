package sqlite

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	sqlitedriver "modernc.org/sqlite"
)

const installationImageLimit = 256 << 20

var errInstallationImageTooLarge = errors.New("installation SQLite image exceeds 256 MiB")

// CaptureInstallation copies a committed SQLite view, including WAL changes,
// without writing a plaintext file or migrating the source database.
func CaptureInstallation(ctx context.Context, dataDir string) ([]byte, error) {
	path, err := filepath.Abs(filepath.Join(dataDir, FileName))
	if err != nil {
		return nil, installationSQLiteError(ctx, "locate the installation database")
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, installationSQLiteError(ctx, "open the installation database read-only")
	}
	defer db.Close()
	var image []byte
	err = retryBusy(ctx, func() error {
		var err error
		image, err = copyInstallationSQLite(ctx, db)
		return err
	})
	if errors.Is(err, errInstallationImageTooLarge) {
		return nil, err
	}
	if err != nil || len(image) < 100 || ctx.Err() != nil {
		return nil, installationSQLiteError(ctx, "capture the installation database")
	}
	// Deserialize requires rollback-mode header bytes even though the
	// online backup has already incorporated every page from the WAL view.
	image[18], image[19] = 1, 1
	return image, nil
}

func copyInstallationSQLite(ctx context.Context, db *sql.DB) ([]byte, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Pin a WAL read view across all backup steps while writers keep committing.
	var pages, pageSize int64
	if err := tx.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		return nil, err
	}
	if pages*pageSize > installationImageLimit {
		return nil, errInstallationImageTooLarge
	}

	var image []byte
	err = conn.Raw(func(raw any) error {
		backup, err := raw.(interface {
			NewBackup(string) (*sqlitedriver.Backup, error)
		}).NewBackup(":memory:")
		if err != nil {
			return err
		}
		defer func() {
			if backup != nil {
				_ = backup.Finish()
			}
		}()
		for more := true; more; {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err = backup.Step(128)
			if err != nil {
				return err
			}
		}
		dst, err := backup.Commit()
		backup = nil
		if err != nil {
			return err
		}
		defer dst.Close()
		if err := ctx.Err(); err != nil {
			return err
		}
		image, err = dst.(interface{ Serialize() ([]byte, error) }).Serialize()
		return err
	})
	return image, err
}

// CheckInstallation verifies an Installation Backup image entirely in memory,
// including pending migrations on a scratch copy. The signing identity comes
// from the original image, not the migrated scratch database.
func CheckInstallation(ctx context.Context, image []byte, validAdminHash func(string) bool) (domain.InstallationBackupKeyRecord, error) {
	var empty domain.InstallationBackupKeyRecord
	if len(image) > installationImageLimit {
		return empty, errInstallationImageTooLarge
	}
	migrations, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return empty, installationSQLiteError(ctx, "load installation schema migrations")
	}
	steps, err := loadMigrations(migrations)
	if err != nil {
		return empty, installationSQLiteError(ctx, "load installation schema migrations")
	}
	db, err := sql.Open("sqlite", installationScratchDSN)
	if err != nil {
		return empty, installationSQLiteError(ctx, "open the scratch database")
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // Only the connection that deserializes the image has its contents.
	conn, err := db.Conn(ctx)
	if err != nil {
		return empty, installationSQLiteError(ctx, "open the scratch database")
	}
	err = conn.Raw(func(raw any) error {
		return raw.(interface{ Deserialize([]byte) error }).Deserialize(image)
	})
	conn.Close()
	if err != nil {
		return empty, installationSQLiteError(ctx, "read the installation SQLite image")
	}
	version, err := userVersion(ctx, db)
	if err != nil {
		return empty, installationSQLiteError(ctx, "read the installation SQLite schema")
	}
	if version <= 0 {
		return empty, errors.New("installation SQLite schema is not initialized")
	}
	if version > len(steps) {
		return empty, fmt.Errorf("installation SQLite schema %d is newer than this Release supports (%d); use a newer Release", version, len(steps))
	}
	if err := checkInstallationIntegrity(ctx, db); err != nil {
		return empty, err
	}
	admin, err := getAdmin(ctx, db)
	if err != nil || strings.TrimSpace(admin.Username) == "" || !validAdminHash(admin.PasswordHash) {
		return empty, installationSQLiteError(ctx, "validate the required Admin credentials in the installation database")
	}
	keys, err := (&Store{db: db}).InstallationBackupKeyRecord(ctx)
	if err != nil || strings.TrimSpace(keys.InstallationID) == "" || len(keys.SigningSeed) != ed25519.SeedSize {
		return empty, installationSQLiteError(ctx, "read the required installation signing identity")
	}
	if version < len(steps) {
		if err := applyMigrations(ctx, db, steps); err != nil {
			return empty, installationSQLiteError(ctx, "migrate the installation SQLite schema on a scratch database")
		}
		if err := checkInstallationIntegrity(ctx, db); err != nil {
			return empty, err
		}
	}
	if err := checkInstallationSchema(ctx, db, steps); err != nil {
		return empty, err
	}
	return keys, nil
}

const installationScratchDSN = "file::memory:?_pragma=temp_store(MEMORY)&_pragma=foreign_keys(ON)&_pragma=trusted_schema(OFF)"

// Integrity checks alone cannot tell an intact but incomplete Pantalan schema
// from a usable installation. Derive the expected objects and columns from the
// Release's migrations rather than carrying a second list of required tables.
func checkInstallationSchema(ctx context.Context, db *sql.DB, steps []migration) error {
	reference, err := sql.Open("sqlite", installationScratchDSN)
	if err != nil {
		return installationSQLiteError(ctx, "open a reference installation schema")
	}
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	if err := applyMigrations(ctx, reference, steps); err != nil {
		return installationSQLiteError(ctx, "build a reference installation schema")
	}

	type object struct{ kind, table, name string }
	read := func(db *sql.DB, record func(object)) error {
		rows, err := db.QueryContext(ctx, `
			SELECT type, tbl_name, name FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'
			UNION ALL
			SELECT 'column', s.name, c.name FROM sqlite_schema AS s
			JOIN pragma_table_xinfo(s.name) AS c
			WHERE s.type = 'table' AND s.name NOT GLOB 'sqlite_*'
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entry object
			if err := rows.Scan(&entry.kind, &entry.table, &entry.name); err != nil {
				return err
			}
			record(entry)
		}
		return rows.Err()
	}
	required := make(map[object]struct{})
	if err := read(reference, func(o object) { required[o] = struct{}{} }); err != nil {
		return installationSQLiteError(ctx, "read the reference installation schema")
	}
	if err := read(db, func(o object) { delete(required, o) }); err != nil {
		return installationSQLiteError(ctx, "read the restored installation schema")
	}
	if len(required) != 0 {
		return errors.New("installation SQLite schema is incomplete; required Pantalan tables, columns or other schema objects are missing")
	}
	return ctx.Err()
}

func checkInstallationIntegrity(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil || result != "ok" {
		return installationSQLiteError(ctx, "verify installation SQLite integrity")
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return installationSQLiteError(ctx, "verify installation SQLite foreign keys")
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		return installationSQLiteError(ctx, "verify installation SQLite foreign keys")
	}
	return nil
}

func installationSQLiteError(ctx context.Context, operation string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// SQLite diagnostics can include SQL or data from the database.
	return fmt.Errorf("could not %s", operation)
}
