package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) SaveVolumeBackup(ctx context.Context, b domain.VolumeBackup) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = s.execDurableBackup(ctx, `INSERT INTO volume_backups (id, app_id, outstanding, record) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET outstanding = excluded.outstanding, record = excluded.record`,
		b.ID, b.AppID, b.Outstanding(), data)
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: resolve the outstanding Volume Backup before starting another", domain.ErrConflict)
	}
	return err
}

func (s *Store) GetVolumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error) {
	return scanVolumeBackup(s.db.QueryRowContext(ctx, `SELECT record FROM volume_backups WHERE app_id = ? AND id = ?`, app, id))
}

func (s *Store) OutstandingVolumeBackup(ctx context.Context, app string) (domain.VolumeBackup, error) {
	return scanVolumeBackup(s.db.QueryRowContext(ctx, `SELECT record FROM volume_backups WHERE app_id = ? AND outstanding = 1`, app))
}

func (s *Store) OutstandingVolumeBackups(ctx context.Context) ([]domain.VolumeBackup, error) {
	return s.queryVolumeBackups(ctx, `SELECT record FROM volume_backups WHERE outstanding = 1`)
}

func (s *Store) ListVolumeBackups(ctx context.Context, app string) ([]domain.VolumeBackup, error) {
	return s.queryVolumeBackups(ctx, `SELECT record FROM volume_backups WHERE app_id = ? ORDER BY rowid DESC`, app)
}

func (s *Store) queryVolumeBackups(ctx context.Context, query string, args ...any) ([]domain.VolumeBackup, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	backups := []domain.VolumeBackup{}
	for rows.Next() {
		b, err := scanVolumeBackup(rows)
		if err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func (s *Store) DeleteVolumeBackup(ctx context.Context, app, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM volume_backups WHERE app_id = ? AND id = ? AND outstanding = 0`, app, id)
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ErrNotFound)
}

func scanVolumeBackup(row scanner) (b domain.VolumeBackup, err error) {
	var data []byte
	if err = row.Scan(&data); errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	} else if err == nil {
		err = json.Unmarshal(data, &b)
	}
	return b, err
}
