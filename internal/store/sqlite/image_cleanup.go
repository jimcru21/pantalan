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
		if _, err := tx.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND (
			image_id NOT IN (SELECT value FROM json_each(?)) OR EXISTS (SELECT 1 FROM git_retained_images AS retained
				WHERE retained.node_id = local_image_observations.node_id AND retained.image_id = local_image_observations.image_id)
		)`, node, string(ids)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO local_image_observations (node_id, image_id, unused_since)
			SELECT ?1, value, ?2 FROM json_each(?3)
			WHERE NOT EXISTS (SELECT 1 FROM git_retained_images WHERE node_id = ?1 AND image_id = value)`, node, formatTime(now), string(ids)); err != nil {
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

func refreshGitImageRetention(ctx context.Context, tx *sql.Tx, appID string, at time.Time) error {
	const keep = `WITH keep AS (
		SELECT node_id, image_id FROM (
			SELECT node_id, image_id, on_current_node FROM git_rollback_images WHERE app_id = ?1
			ORDER BY live DESC, last_success DESC, image_id DESC LIMIT 5
		) WHERE on_current_node
	) `
	const evicted = `app_id = ?1 AND (node_id, image_id) NOT IN (SELECT node_id, image_id FROM keep)`
	// The grace period starts on eviction, unless another App still retains the image.
	if _, err := tx.ExecContext(ctx, keep+`INSERT INTO local_image_observations (node_id, image_id, unused_since)
		SELECT node_id, image_id, ?2 FROM git_retained_images AS retiring
		WHERE `+evicted+` AND NOT EXISTS (SELECT 1 FROM git_retained_images AS other
			WHERE other.node_id = retiring.node_id AND other.image_id = retiring.image_id AND other.app_id != ?1)
		ON CONFLICT (node_id, image_id) DO UPDATE SET unused_since = excluded.unused_since`, appID, formatTime(at)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, keep+`DELETE FROM git_retained_images WHERE `+evicted, appID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, keep+`INSERT OR IGNORE INTO git_retained_images (app_id, node_id, image_id)
		SELECT ?1, node_id, image_id FROM keep`, appID)
	return err
}

func (s *Store) RetainedLocalImages(ctx context.Context, node string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT image_id FROM git_retained_images WHERE node_id = ?`, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out map[string]bool
	for rows.Next() {
		var image string
		if err := rows.Scan(&image); err != nil {
			return nil, err
		}
		if out == nil {
			out = make(map[string]bool)
		}
		out[image] = true
	}
	return out, rows.Err()
}

func (s *Store) LocalImageRetained(ctx context.Context, node, id string) (bool, error) {
	var retained bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM git_retained_images
		WHERE node_id = ? AND image_id = ?)`, node, id).Scan(&retained)
	return retained, err
}

func (s *Store) MarkLocalImageRemoved(ctx context.Context, node, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO removed_local_images (node_id, image_id)
			SELECT ?1, ?2 WHERE EXISTS (SELECT 1 FROM git_retained_images WHERE node_id = ?1 AND image_id = ?2)
				OR EXISTS (SELECT 1 FROM managed_local_images WHERE node_id = ?1 AND image_id = ?2)`, node, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND image_id = ?`, node, id)
		return err
	})
}

// RecordManagedLocalImage records observed use, and immutable tag provenance if tag is nonempty.
func (s *Store) RecordManagedLocalImage(ctx context.Context, node, id, tag string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if tag != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO managed_local_images (node_id, image_id, tag) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, node, id, tag); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM removed_local_images WHERE node_id = ? AND image_id = ?`, node, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM local_image_observations WHERE node_id = ? AND image_id = ?`, node, id)
		return err
	})
}

func (s *Store) LocalImageUnusedSince(ctx context.Context, node, id string, before time.Time) (bool, error) {
	var unused bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM local_image_observations
		WHERE node_id = ?1 AND image_id = ?2 AND unused_since <= ?3)
		AND NOT EXISTS (SELECT 1 FROM git_retained_images WHERE node_id = ?1 AND image_id = ?2)`, node, id, formatTime(before)).Scan(&unused)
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
	return s.queryDeployments(ctx, `SELECT `+deploymentReadColumns+` FROM deployments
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
