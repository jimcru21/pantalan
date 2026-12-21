package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) BackupDestination(ctx context.Context) (domain.BackupDestinationConfig, error) {
	var c domain.BackupDestinationConfig
	d := &c.Destination
	err := s.db.QueryRowContext(ctx, `SELECT provider, endpoint, bucket, region, access_key, secret_key FROM backup_destination`).
		Scan(&d.Provider, &d.Endpoint, &d.Bucket, &d.Region, &c.AccessKey, &c.SecretKey)
	if errors.Is(err, sql.ErrNoRows) {
		return c, domain.ErrNotFound
	}
	return c, err
}

func (s *Store) SaveBackupDestination(ctx context.Context, c domain.BackupDestinationConfig) error {
	d := c.Destination
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO backup_destination (id, provider, endpoint, bucket, region, access_key, secret_key)
		VALUES (1, ?, ?, ?, ?, ?, ?)`, d.Provider, d.Endpoint, d.Bucket, d.Region, c.AccessKey, c.SecretKey)
	return err
}

func (s *Store) DeleteBackupDestination(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM backup_destination`)
	return err
}
