package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// BeginRecovery interrupts unfinished work without touching its runtime or files.
// A new restore also invalidates copied sessions and abandons copied jobs.
func (s *Store) BeginRecovery(ctx context.Context, generation string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO installation_recovery (id, generation, state) VALUES (1, ?, '{}')
			ON CONFLICT(id) DO UPDATE SET generation = excluded.generation, state = excluded.state
			WHERE installation_recovery.generation <> excluded.generation`, generation)
		if err != nil {
			return fmt.Errorf("initialize Recovery Mode: %w", err)
		}
		entered, err := res.RowsAffected()
		if err != nil {
			return err
		}
		const reason = "Interrupted by installation recovery."
		now := formatTime(time.Now())
		for _, op := range []struct {
			name  string
			query string
			args  []any
		}{
			{"interrupt Deployments", `UPDATE deployments SET status = 'failed', error = ?, finished_at = ?
				WHERE status IN ('queued', 'building', 'starting')`, []any{reason, now}},
			{"interrupt Database starts", `UPDATE databases SET state = 'failed', error = ?, first_start_pending = 0
				WHERE state = 'starting' OR first_start_pending = 1`, []any{reason}},
			{"interrupt Database Backups", `UPDATE backups SET state = 'failed', error = ? WHERE state = 'running'`, []any{reason}},
			{"interrupt Installation Backups", `UPDATE installation_backups SET error = ?, completed_at = ? WHERE completed_at = ''`, []any{reason, now}},
		} {
			if _, err := tx.ExecContext(ctx, op.query, op.args...); err != nil {
				return fmt.Errorf("%s: %w", op.name, err)
			}
		}
		if entered == 0 {
			return nil
		}
		// Abandoning a Template Setup releases its reservations without changing its plan.
		// Keep incomplete Nodes non-ready, so their registrations and secrets survive.
		for _, op := range []struct {
			name  string
			query string
			args  []any
		}{
			{"abandon incomplete Template Setups", `UPDATE template_setups SET status = 'abandoned', blocker = ?, database_blocker = ''
				WHERE status IN ('pending', 'blocked')`, []any{reason}},
			{"interrupt Node setups", `UPDATE nodes SET refresh_error = ? WHERE state = 'setting-up'`, []any{reason}},
			{"invalidate copied sessions", `DELETE FROM sessions`, nil},
			{"cancel copied Volume removals", `UPDATE volumes SET removed = 0 WHERE removed = 1`, nil},
			{"retire copied App Move cleanup jobs", `DELETE FROM app_move_retirements`, nil},
			{"forget copied App Volume capture reservations", `DELETE FROM volume_capture`, nil},
		} {
			if _, err := tx.ExecContext(ctx, op.query, op.args...); err != nil {
				return fmt.Errorf("%s: %w", op.name, err)
			}
		}
		return nil
	})
}

// RecoveryStarted reports whether this handoff's first boot has initialized recovery.
func (s *Store) RecoveryStarted(ctx context.Context, generation string) (bool, error) {
	return recoveryStarted(ctx, s.db, generation)
}

func (s *ReadOnlyStore) RecoveryStarted(ctx context.Context, generation string) (bool, error) {
	return recoveryStarted(ctx, s.db, generation)
}

func recoveryStarted(ctx context.Context, db queryer, generation string) (bool, error) {
	var started bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM installation_recovery WHERE id = 1 AND generation = ?)`, generation).Scan(&started)
	return started, err
}

// RecoveryState returns the current restore checklist and grants.
func (s *Store) RecoveryState(ctx context.Context) (domain.RecoveryState, error) {
	var state domain.RecoveryState
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT state FROM installation_recovery WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return state, domain.ErrNotFound
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

// SaveRecoveryState updates the checklist of a restore that has begun.
func (s *Store) SaveRecoveryState(ctx context.Context, state domain.RecoveryState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE installation_recovery SET state = ? WHERE id = 1`, string(data))
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ErrNotFound)
}
