package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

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
	return s.withDurableVolumeSet(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO volume_set (app_id, status) VALUES (?, ?)
			ON CONFLICT(app_id) DO UPDATE SET status = excluded.status
			WHERE volume_set.status ->> 'id' = excluded.status ->> 'id'`, state.AppID, data)
		if err != nil {
			return err
		}
		if err := touchedRow(res, service.ErrVolumeSetRetained); err != nil {
			return err
		}
		if state.SourceNodeID != "" {
			if err := saveReplacementAssignment(ctx, tx, state); err != nil {
				return err
			}
		}
		if state.Phase == service.VolumeSetStaging || state.Phase == service.VolumeSetSwitching {
			if err := clearVolumeRecoveryGrant(ctx, tx, state.AppID); err != nil {
				return err
			}
		}
		// Hold scheduled captures and unattended startup until explicit activation.
		if state.Phase == service.VolumeSetRetained || state.SourceNodeID != "" && state.Phase == service.VolumeSetStaging {
			if err := setVolumeBackupScheduleHold(ctx, tx.ExecContext, state.AppID, true); err != nil {
				return err
			}
		}
		if state.Phase == service.VolumeSetRetained && state.Restored {
			_, err := tx.ExecContext(ctx, `UPDATE volumes SET restored = 1 WHERE app_id = ? AND
				id IN (SELECT value ->> 'id' FROM json_each(?, '$.volumes'))`, state.AppID, string(data))
			return err
		}
		return nil
	})
}

func saveReplacementAssignment(ctx context.Context, tx *sql.Tx, state service.VolumeSetStatus) error {
	switch state.Phase {
	case service.VolumeSetStaging:
		return fenceVolumeSetNode(ctx, tx, state.AppID, state.SourceNodeID, state.SourceNodeID)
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
		if _, err := tx.ExecContext(ctx, `UPDATE deployments SET status = 'superseded'
			WHERE app_id = ? AND status = 'live'`, state.AppID); err != nil {
			return err
		}
		return refreshGitImageRetention(ctx, tx, state.AppID, time.Now())
	default:
		return nil
	}
}

func (s *Store) DeleteVolumeSet(ctx context.Context, appID string) error {
	_, err := s.execDurableBackup(ctx, `DELETE FROM volume_set WHERE app_id = ?`, appID)
	return err
}

func (s *Store) AbandonVolumeSet(ctx context.Context, state service.VolumeSetStatus) error {
	return s.withDurableVolumeSet(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM volume_set WHERE app_id = ?1 AND status ->> 'id' = ?2
			AND status ->> 'node_id' = ?3 AND status ->> 'phase' != 'retained'`, state.AppID, state.ID, state.NodeID)
		if err != nil {
			return err
		}
		if err := touchedRow(res, domain.ErrConflict); err != nil {
			return err
		}
		assigned := state.NodeID
		if state.SourceNodeID != "" && state.Phase != service.VolumeSetDiscarding {
			assigned = state.SourceNodeID
		}
		if err := fenceVolumeSetNode(ctx, tx, state.AppID, state.NodeID, assigned); err != nil {
			return err
		}
		if err := setVolumeBackupScheduleHold(ctx, tx.ExecContext, state.AppID, true); err != nil {
			return err
		}
		return clearVolumeRecoveryGrant(ctx, tx, state.AppID)
	})
}

func fenceVolumeSetNode(ctx context.Context, tx *sql.Tx, appID, node, assigned string) error {
	res, err := tx.ExecContext(ctx, `UPDATE apps SET run_state = 'stopped',
		fenced_volume_nodes = CASE WHEN ?2 IN (SELECT value FROM json_each(fenced_volume_nodes))
			THEN fenced_volume_nodes ELSE json_insert(fenced_volume_nodes, '$[#]', ?2) END
		WHERE id = ?1 AND COALESCE(NULLIF(node_id, ''), ?4) = ?3`, appID, node, assigned, domain.FirstNodeID)
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ErrConflict)
}

func clearVolumeRecoveryGrant(ctx context.Context, tx *sql.Tx, appID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE installation_recovery
		SET state = json_remove(state, '$.resolutions."app/' || ? || '"') WHERE id = 1`, appID)
	return err
}

func (s *Store) withDurableVolumeSet(ctx context.Context, op func(*sql.Tx) error) error {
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
	if err := op(tx); err != nil {
		return err
	}
	return tx.Commit()
}
