package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *Store) GetVolumeSet(ctx context.Context, appID string) (state service.VolumeSetStatus, err error) {
	var data []byte
	err = s.db.QueryRowContext(ctx, `SELECT status FROM volume_set WHERE app_id = ?`, appID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return state, domain.ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	return state, err
}

func (s *Store) SaveVolumeSet(ctx context.Context, state service.VolumeSetStatus) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	// Mount policy must be durable before a completed switch admits a Deployment.
	if state.Phase == service.VolumeSetRetained && state.Restored {
		if _, err := s.execDurableBackup(ctx, `UPDATE volumes SET restored = 1 WHERE app_id = ? AND
			id IN (SELECT value ->> 'id' FROM json_each(?, '$.volumes'))`, state.AppID, string(data)); err != nil {
			return err
		}
	}
	_, err = s.execDurableBackup(ctx, `INSERT INTO volume_set (app_id, status) VALUES (?, ?)
  ON CONFLICT(app_id) DO UPDATE SET status = excluded.status`, state.AppID, data)
	return err
}

func (s *Store) DeleteVolumeSet(ctx context.Context, appID string) error {
	_, err := s.execDurableBackup(ctx, `DELETE FROM volume_set WHERE app_id = ?`, appID)
	return err
}
