package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) CloudflareConnection(ctx context.Context) (domain.CloudflareConnection, error) {
	var c domain.CloudflareConnection
	var zones, missing string
	err := s.db.QueryRowContext(ctx, `SELECT token, account_id, account_name, zones, missing_permissions FROM cloudflare_connection`).
		Scan(&c.Token, &c.AccountID, &c.AccountName, &zones, &missing)
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("the Cloudflare Connection: %w", domain.ErrNotFound)
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(zones), &c.Zones); err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(missing), &c.MissingPermissions)
}

func (s *Store) SaveCloudflareConnection(ctx context.Context, c domain.CloudflareConnection) error {
	zones, err := json.Marshal(c.Zones)
	if err != nil {
		return err
	}
	missing, err := json.Marshal(c.MissingPermissions)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO cloudflare_connection (id, token, account_id, account_name, zones, missing_permissions)
		VALUES (1, ?, ?, ?, ?, ?)`, c.Token, c.AccountID, c.AccountName, string(zones), string(missing))
	return err
}

func (s *Store) DeleteCloudflareConnection(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM cloudflare_connection`)
	return err
}
