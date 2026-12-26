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
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if state.SourceNodeID != "" {
		if err := saveReplacementAssignment(ctx, tx, state); err != nil {
			return err
		}
	}
	// Hold both scheduled captures and unattended startup until explicit activation.
	if state.Phase == service.VolumeSetRetained || state.SourceNodeID != "" && state.Phase == service.VolumeSetStaging {
		if err := setVolumeBackupScheduleHold(ctx, tx.ExecContext, state.AppID, true); err != nil {
			return err
		}
	}
	// Mount policy and placement commit with the completed checkpoint.
	if state.Phase == service.VolumeSetRetained && state.Restored {
		if _, err := tx.ExecContext(ctx, `UPDATE volumes SET restored = 1 WHERE app_id = ? AND
			id IN (SELECT value ->> 'id' FROM json_each(?, '$.volumes'))`, state.AppID, string(data)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO volume_set (app_id, status) VALUES (?, ?)
		ON CONFLICT(app_id) DO UPDATE SET status = excluded.status`, state.AppID, data); err != nil {
		return err
	}
	return tx.Commit()
}

func saveReplacementAssignment(ctx context.Context, tx *sql.Tx, state service.VolumeSetStatus) error {
	switch state.Phase {
	case service.VolumeSetStaging:
		res, err := tx.ExecContext(ctx, `UPDATE apps SET run_state = 'stopped',
			fenced_volume_nodes = CASE WHEN ?2 IN (SELECT value FROM json_each(fenced_volume_nodes))
				THEN fenced_volume_nodes ELSE json_insert(fenced_volume_nodes, '$[#]', ?2) END
			WHERE id = ?1 AND COALESCE(NULLIF(node_id, ''), ?3) = ?2`, state.AppID, state.SourceNodeID, domain.FirstNodeID)
		if err != nil {
			return err
		}
		if err := touchedRow(res, domain.ErrConflict); err != nil {
			return err
		}
		// Old adoption/empty-data decisions cannot authorize the new assignment.
		_, err = tx.ExecContext(ctx, `UPDATE installation_recovery
			SET state = json_remove(state, '$.resolutions."app/' || ? || '"') WHERE id = 1`, state.AppID)
		return err
	case service.VolumeSetRetained:
		res, err := tx.ExecContext(ctx, `UPDATE apps SET node_id = ?3, out_of_memory_at = ''
			WHERE id = ?1 AND COALESCE(NULLIF(node_id, ''), ?4) = ?2
			AND EXISTS (SELECT 1 FROM nodes WHERE id = ?3 AND role = 'app' AND state = 'ready')`,
			state.AppID, state.SourceNodeID, state.NodeID, domain.FirstNodeID)
		if err != nil {
			return err
		}
		if err := touchedRow(res, unavailableAppNode(state.NodeID)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE deployments SET status = 'superseded'
			WHERE app_id = ? AND status = 'live'`, state.AppID)
		return err
	default:
		return nil
	}
}

func (s *Store) DeleteVolumeSet(ctx context.Context, appID string) error {
	_, err := s.execDurableBackup(ctx, `DELETE FROM volume_set WHERE app_id = ?`, appID)
	return err
}
