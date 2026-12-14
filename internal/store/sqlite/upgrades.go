package sqlite

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) AutomaticUpgrades(ctx context.Context) (bool, error) {
	var on bool
	err := s.db.QueryRowContext(ctx, `SELECT automatic FROM automatic_upgrades`).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

func (s *Store) SetAutomaticUpgrades(ctx context.Context, on bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO automatic_upgrades (id, automatic) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET automatic = excluded.automatic`, on)
	return err
}
