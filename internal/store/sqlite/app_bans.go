package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) ReadAppBans(ctx context.Context) (domain.AppBanState, error) {
	var state domain.AppBanState
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT state FROM app_bans WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}

func (s *Store) WriteAppBans(ctx context.Context, state domain.AppBanState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_bans (id, state) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET state = excluded.state`, raw)
	return err
}
