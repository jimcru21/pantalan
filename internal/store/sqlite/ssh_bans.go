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
	err := s.readBanSnapshot(ctx, "ssh_bans", &state)
	return state, err
}

func (s *Store) WriteSSHBans(ctx context.Context, state domain.SSHBanState) error {
	return s.writeBanSnapshot(ctx, "ssh_bans", state)
}

func (s *Store) readBanSnapshot(ctx context.Context, table string, state any) error {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT state FROM `+table+` WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, state)
}

func (s *Store) writeBanSnapshot(ctx context.Context, table string, state any) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO `+table+` (id, state) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET state = excluded.state`, raw)
	return err
}
