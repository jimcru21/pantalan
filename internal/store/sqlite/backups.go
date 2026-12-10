package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

const backupColumns = `id, database_id, kind, state, size, error, created_at`

func (s *Store) CreateBackup(ctx context.Context, b domain.Backup) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO backups (`+backupColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.DatabaseID, string(b.Kind), string(b.State), b.Size, b.Error, formatTime(b.CreatedAt))
	if isForeignKeyViolation(err) {
		return databaseNotFound(b.DatabaseID)
	}
	return err
}

func (s *Store) FinishBackup(ctx context.Context, id string, state domain.BackupState, size int64, reason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE backups SET state = ?, size = ?, error = ? WHERE id = ?`, string(state), size, reason, id)
	if err != nil {
		return err
	}
	return touchedRow(res, backupNotFound(id))
}

func (s *Store) FailRunningBackups(ctx context.Context, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE backups SET state = 'failed', error = ? WHERE state = 'running'`, reason)
	return err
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+backupColumns+` FROM backups WHERE database_id = ? ORDER BY created_at DESC, rowid DESC`, databaseID)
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
	if err := row.Scan(&b.ID, &b.DatabaseID, &kind, &state, &b.Size, &b.Error, &at); err != nil {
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
