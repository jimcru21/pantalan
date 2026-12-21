package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

const backupColumns = `id, database_id, kind, state, size, error, created_at, bucket, object_key, staging_path, cleanup_error, endpoint, region`

func (s *Store) CreateBackup(ctx context.Context, b domain.Backup) error {
	exec := s.db.ExecContext
	if b.Bucket != "" {
		exec = s.execDurableBackup
	}
	_, err := exec(ctx, `INSERT INTO backups (`+backupColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.DatabaseID, string(b.Kind), string(b.State), b.Size, b.Error, formatTime(b.CreatedAt), b.Bucket, b.ObjectKey, b.StagingPath, b.CleanupError, b.Endpoint, b.Region)
	if isForeignKeyViolation(err) {
		return databaseNotFound(b.DatabaseID)
	}
	return err
}

func (s *Store) ConfirmBackupUpload(ctx context.Context, id, key string, size int64) error {
	res, err := s.execDurableBackup(ctx, `UPDATE backups SET object_key = ?, size = ? WHERE id = ?`, key, size, id)
	if err != nil {
		return err
	}
	return touchedRow(res, backupNotFound(id))
}

// The S3 row must outlive a staged file, and the receipt must outlive its unlink.
func (s *Store) execDurableBackup(ctx context.Context, query string, args ...any) (sql.Result, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return nil, err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`)
	return conn.ExecContext(ctx, query, args...)
}

func (s *Store) FinishBackup(ctx context.Context, b domain.Backup) error {
	res, err := s.db.ExecContext(ctx, `UPDATE backups SET state = ?, size = ?, error = ?, staging_path = ?, cleanup_error = ? WHERE id = ?`,
		string(b.State), b.Size, b.Error, b.StagingPath, b.CleanupError, b.ID)
	if err != nil {
		return err
	}
	return touchedRow(res, backupNotFound(b.ID))
}

func (s *Store) DeleteBackup(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM backups WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return touchedRow(res, backupNotFound(id))
}

func (s *Store) GetBackup(ctx context.Context, id string) (domain.Backup, error) {
	b, err := scanBackup(s.db.QueryRowContext(ctx, `SELECT `+backupColumns+` FROM backups WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Backup{}, backupNotFound(id)
	}
	return b, err
}

func (s *Store) ListBackups(ctx context.Context, databaseID string) ([]domain.Backup, error) {
	return s.queryBackups(ctx, `SELECT `+backupColumns+` FROM backups WHERE database_id = ? ORDER BY created_at DESC, rowid DESC`, databaseID)
}

func (s *Store) RunningBackups(ctx context.Context) ([]domain.Backup, error) {
	return s.queryBackups(ctx, `SELECT `+backupColumns+` FROM backups WHERE state = 'running'`)
}

func (s *Store) queryBackups(ctx context.Context, query string, args ...any) ([]domain.Backup, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	backups := []domain.Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func scanBackup(row scanner) (domain.Backup, error) {
	var (
		b               domain.Backup
		kind, state, at string
	)
	if err := row.Scan(&b.ID, &b.DatabaseID, &kind, &state, &b.Size, &b.Error, &at, &b.Bucket, &b.ObjectKey, &b.StagingPath, &b.CleanupError, &b.Endpoint, &b.Region); err != nil {
		return domain.Backup{}, err
	}
	b.Kind, b.State = domain.BackupKind(kind), domain.BackupState(state)
	var err error
	if b.CreatedAt, err = parseTime(at); err != nil {
		return domain.Backup{}, fmt.Errorf("backup %s created_at: %w", b.ID, err)
	}
	return b, nil
}

func backupNotFound(id string) error { return fmt.Errorf("backup %s: %w", id, domain.ErrNotFound) }
