package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const installationBackupColumns = `id, destination, scheduled, started_at, completed_at, error, release, recipient_fingerprint, bucket, object_key, endpoint, region`

func (s *Store) InstallationBackupDaily(ctx context.Context) (bool, error) {
	var daily bool
	err := s.db.QueryRowContext(ctx, `SELECT daily FROM installation_backup_schedule WHERE id = 1`).Scan(&daily)
	return daily, err
}

func (s *Store) SetInstallationBackupDaily(ctx context.Context, daily bool, revision string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE installation_backup_schedule SET daily = ? WHERE id = 1 AND (
		NOT ? OR (EXISTS (SELECT 1 FROM installation_backup_keys WHERE id = 1 AND confirmed = 1 AND revision = ?)
		AND EXISTS (SELECT 1 FROM backup_destination WHERE id = 1)))`, daily, daily, revision)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("%w: Backup readiness changed; check the Recovery Kit and S3 destination, then try again", domain.ErrConflict))
}

func (s *Store) SaveInstallationBackup(ctx context.Context, b domain.InstallationBackup) error {
	completed := ""
	if b.CompletedAt != nil {
		completed = formatTime(*b.CompletedAt)
	}
	_, err := s.execDurableBackup(ctx, `INSERT INTO installation_backups (`+installationBackupColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET
		completed_at = excluded.completed_at, error = excluded.error, release = excluded.release,
		recipient_fingerprint = excluded.recipient_fingerprint, bucket = excluded.bucket, object_key = excluded.object_key,
		endpoint = excluded.endpoint, region = excluded.region`, b.ID, b.Destination, b.Scheduled, formatTime(b.StartedAt),
		completed, b.Error, b.Release, b.RecipientFingerprint, b.Bucket, b.ObjectKey, b.Endpoint, b.Region)
	return err
}

func (s *Store) InstallationBackup(ctx context.Context, id string) (domain.InstallationBackup, error) {
	return scanInstallationBackup(s.db.QueryRowContext(ctx, `SELECT `+installationBackupColumns+` FROM installation_backups WHERE id = ?`, id))
}

func (s *Store) LatestScheduledInstallationBackup(ctx context.Context) (domain.InstallationBackup, error) {
	return scanInstallationBackup(s.db.QueryRowContext(ctx, `SELECT `+installationBackupColumns+` FROM installation_backups
		WHERE scheduled = 1 ORDER BY started_at DESC, rowid DESC LIMIT 1`))
}

func (s *Store) ListInstallationBackups(ctx context.Context) ([]domain.InstallationBackup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+installationBackupColumns+` FROM installation_backups ORDER BY started_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	backups := []domain.InstallationBackup{}
	for rows.Next() {
		b, err := scanInstallationBackup(rows)
		if err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func (s *Store) DeleteInstallationBackup(ctx context.Context, id string) error {
	res, err := s.execDurableBackup(ctx, `DELETE FROM installation_backups WHERE id = ? AND destination = 'local'`, id)
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ErrNotFound)
}

func scanInstallationBackup(row scanner) (domain.InstallationBackup, error) {
	var b domain.InstallationBackup
	var started, completed string
	err := row.Scan(&b.ID, &b.Destination, &b.Scheduled, &started, &completed, &b.Error, &b.Release,
		&b.RecipientFingerprint, &b.Bucket, &b.ObjectKey, &b.Endpoint, &b.Region)
	if errors.Is(err, sql.ErrNoRows) {
		return b, domain.ErrNotFound
	}
	if err != nil {
		return b, err
	}
	b.StartedAt, err = parseTime(started)
	if err == nil && completed != "" {
		var at time.Time
		at, err = parseTime(completed)
		b.CompletedAt = &at
	}
	return b, err
}
