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

const notificationColumns = `id, kind, subject_id, subject_name, project_id, project_name, app_id, message, seen, created_at`

func (s *Store) AddNotification(ctx context.Context, n domain.Notification, limit string, since time.Time, keep int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil) // BEGIN IMMEDIATE (see dsn)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var recent bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM notification_limits WHERE kind = ? AND subject_id = ? AND notified_at > ?)`,
		string(n.Kind), limit, formatTime(since)).Scan(&recent); err != nil || recent {
		return false, err
	}
	if err := insertNotification(ctx, tx, n); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_limits (kind, subject_id, notified_at) VALUES (?, ?, ?)
		ON CONFLICT (kind, subject_id) DO UPDATE SET notified_at = excluded.notified_at`,
		string(n.Kind), limit, formatTime(n.CreatedAt)); err != nil {
		return false, err
	}
	if err := pruneNotifications(ctx, tx, keep); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func insertNotification(ctx context.Context, tx *sql.Tx, n domain.Notification) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notifications (`+notificationColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, string(n.Kind), n.Subject.ID, n.Subject.Name, n.Subject.ProjectID, n.Subject.ProjectName, n.Subject.AppID, n.Message, n.Seen, formatTime(n.CreatedAt))
	return err
}

func pruneNotifications(ctx context.Context, tx *sql.Tx, keep int) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE id NOT IN (SELECT id FROM notifications ORDER BY created_at DESC, rowid DESC LIMIT ?)`, keep)
	return err
}

func addAdminNotification(ctx context.Context, tx *sql.Tx, n domain.Notification) error {
	if err := insertNotification(ctx, tx, n); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_notification_outbox (id, message, created_at)
		SELECT ?, ?, ? FROM notification_webhook WHERE id = 1`, n.ID, n.Message, formatTime(n.CreatedAt)); err != nil {
		return err
	}
	return pruneNotifications(ctx, tx, domain.MaxNotifications)
}

// ImportAdminTokenRotations copies the installed settings journal exactly once
// even when a notification is cleared before the next import.
func (s *Store) ImportAdminTokenRotations(ctx context.Context, ns []domain.Notification) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, n := range ns {
			res, err := tx.ExecContext(ctx, `INSERT INTO imported_admin_token_rotations (id) VALUES (?) ON CONFLICT DO NOTHING`, n.ID)
			if err != nil {
				return err
			}
			inserted, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if inserted == 1 {
				if err := addAdminNotification(ctx, tx, n); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) LatestAdminNotification(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT id FROM notifications WHERE kind = ? ORDER BY rowid DESC LIMIT 1), '')`,
		domain.NotificationAdminSecurity).Scan(&id)
	return id, err
}

func (s *Store) NextAdminWebhookDelivery(ctx context.Context, now time.Time) (domain.Notification, string, error) {
	var id, message, created, destination string
	err := s.db.QueryRowContext(ctx, `SELECT o.id, o.message, o.created_at, w.url
		FROM admin_notification_outbox o CROSS JOIN notification_webhook w
		WHERE w.id = 1 AND o.retry_at <= ? ORDER BY o.retry_at, o.rowid LIMIT 1`,
		formatTime(now)).Scan(&id, &message, &created, &destination)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Notification{}, "", nil
	}
	if err != nil {
		return domain.Notification{}, "", err
	}
	at, err := parseTime(created)
	return domain.AdminSecurityEvent(message).Notification(id, at), destination, err
}

func (s *Store) FinishAdminWebhookDelivery(ctx context.Context, id string, retryAt time.Time) error {
	if retryAt.IsZero() {
		_, err := s.db.ExecContext(ctx, `DELETE FROM admin_notification_outbox WHERE id = ?`, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE admin_notification_outbox SET retry_at = ? WHERE id = ?`, formatTime(retryAt), id)
	return err
}

func (s *Store) ListNotifications(ctx context.Context) ([]domain.Notification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+notificationColumns+` FROM notifications ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ns := []domain.Notification{}
	for rows.Next() {
		var (
			n        domain.Notification
			kind, at string
		)
		if err := rows.Scan(&n.ID, &kind, &n.Subject.ID, &n.Subject.Name, &n.Subject.ProjectID, &n.Subject.ProjectName, &n.Subject.AppID, &n.Message, &n.Seen, &at); err != nil {
			return nil, err
		}
		n.Kind = domain.NotificationKind(kind)
		if n.CreatedAt, err = parseTime(at); err != nil {
			return nil, fmt.Errorf("notification %s created_at: %w", n.ID, err)
		}
		ns = append(ns, n)
	}
	return ns, rows.Err()
}

func (s *Store) CountUnseenNotifications(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE seen = 0`).Scan(&n)
	return n, err
}

func (s *Store) MarkNotificationsSeen(ctx context.Context, ids []string) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE notifications SET seen = 1 WHERE seen = 0 AND id IN (SELECT value FROM json_each(?))`, string(list))
	return err
}

func (s *Store) ClearNotifications(ctx context.Context, ids []string) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM notifications WHERE id IN (SELECT value FROM json_each(?))`, string(list))
	return err
}

func (s *Store) NotificationWebhook(ctx context.Context) (string, error) {
	var url string
	err := s.db.QueryRowContext(ctx, `SELECT url FROM notification_webhook`).Scan(&url)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return url, err
}

func (s *Store) SetNotificationWebhook(ctx context.Context, url string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		// Pending deliveries belong to the previous destination, not a new one.
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_notification_outbox
			WHERE EXISTS (SELECT 1 FROM notification_webhook WHERE url != ?)`, url); err != nil {
			return err
		}
		if url == "" {
			_, err := tx.ExecContext(ctx, `DELETE FROM notification_webhook`)
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO notification_webhook (id, url) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET url = excluded.url`, url)
		return err
	})
}
