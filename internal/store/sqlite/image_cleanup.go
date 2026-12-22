package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) ImageCleanupEnabled(ctx context.Context) (bool, error) {
	var enabled bool
	err := s.db.QueryRowContext(ctx, `SELECT enabled FROM local_image_cleanup WHERE id = 1`).Scan(&enabled)
	return enabled, err
}

func (s *Store) SetImageCleanup(ctx context.Context, enabled bool) (bool, error) {
	var changed bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE local_image_cleanup SET enabled = ? WHERE id = 1 AND enabled != ?`, enabled, enabled)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		changed = true
		_, err = tx.ExecContext(ctx, `DELETE FROM local_image_observations`)
		return err
	})
	return changed, err
}

func (s *Store) ObserveUnusedLocalImages(ctx context.Context, node string, unused []string, now, eligibleBefore time.Time) ([]string, error) {
	ids, err := json.Marshal(unused)
	if err != nil {
		return nil, err
	}
	var eligible []string
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND image_id NOT IN (SELECT value FROM json_each(?))`, node, string(ids)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO local_image_observations (node_id, image_id, unused_since)
			SELECT ?, value, ? FROM json_each(?)`, node, formatTime(now), string(ids)); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT image_id FROM local_image_observations WHERE node_id = ? AND unused_since <= ? ORDER BY image_id`, node, formatTime(eligibleBefore))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			eligible = append(eligible, id)
		}
		return rows.Err()
	})
	return eligible, err
}

func (s *Store) ForgetUnusedLocalImage(ctx context.Context, node, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND image_id = ?`, node, id)
	return err
}

// RecordManagedLocalImage records observed use as well as immutable provenance.
func (s *Store) RecordManagedLocalImage(ctx context.Context, node, id, tag string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO managed_local_images (node_id, image_id, tag) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, node, id, tag); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND image_id = ?`, node, id)
		return err
	})
}

func (s *Store) LocalImageUnusedSince(ctx context.Context, node, id string, before time.Time) (bool, error) {
	var unused bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM local_image_observations
		WHERE node_id = ? AND image_id = ? AND unused_since <= ?)`, node, id, formatTime(before)).Scan(&unused)
	return unused, err
}

func (s *Store) ManagedLocalImageTags(ctx context.Context, node, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tag FROM managed_local_images WHERE node_id = ? AND image_id = ?`, node, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

func (s *Store) LocalImageDeployments(ctx context.Context, node string) ([]domain.Deployment, error) {
	return s.queryDeployments(ctx, `SELECT `+deploymentColumns+` FROM deployments
		WHERE node_id = ? AND image != '' AND container_id != ''`, node)
}

func (s *Store) ImageCleanupOutcomes(ctx context.Context) (map[string]domain.ImageCleanupOutcome, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, at, status, reason, removed FROM local_image_cleanup_outcomes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	outcomes := map[string]domain.ImageCleanupOutcome{}
	for rows.Next() {
		var node, at string
		var outcome domain.ImageCleanupOutcome
		if err := rows.Scan(&node, &at, &outcome.Status, &outcome.Reason, &outcome.Removed); err != nil {
			return nil, err
		}
		outcome.At, err = parseTime(at)
		if err != nil {
			return nil, err
		}
		outcomes[node] = outcome
	}
	return outcomes, rows.Err()
}

func (s *Store) SaveImageCleanupOutcome(ctx context.Context, node string, outcome domain.ImageCleanupOutcome) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO local_image_cleanup_outcomes (node_id, at, status, reason, removed)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (node_id) DO UPDATE SET at = excluded.at, status = excluded.status, reason = excluded.reason, removed = excluded.removed`,
		node, formatTime(outcome.At), outcome.Status, outcome.Reason, outcome.Removed)
	return err
}
