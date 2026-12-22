package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) ReadSSHBans(ctx context.Context) (domain.SSHBanState, error) {
	var state domain.SSHBanState
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT state FROM ssh_bans WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}

func (s *Store) WriteSSHBans(ctx context.Context, state domain.SSHBanState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO ssh_bans (id, state) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET state = excluded.state`, raw)
	return err
}
