package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) UpdateAdminAuth(ctx context.Context, sessionHash string, update func(*domain.Admin, *domain.AdminAuth, domain.Session) (domain.AdminSessionChange, error)) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		admin, err := getAdmin(ctx, tx)
		if err != nil {
			return err
		}
		var state []byte
		if err := tx.QueryRowContext(ctx, `SELECT auth_state FROM admin WHERE id = 1`).Scan(&state); err != nil {
			return err
		}
		var auth domain.AdminAuth
		if err := json.Unmarshal(state, &auth); err != nil {
			return fmt.Errorf("decode Admin authenticator state: %w", err)
		}
		var session domain.Session
		if sessionHash != "" {
			session, err = getSession(ctx, tx, sessionHash)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		change, err := update(&admin, &auth, session)
		if err != nil {
			return err
		}
		state, err = json.Marshal(auth)
		if err != nil {
			return err
		}
		var failedAt any
		if !admin.LastFailedAt.IsZero() {
			failedAt = formatTime(admin.LastFailedAt)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE admin SET password_hash = ?, password_changed_at = ?,
			failed_logins = ?, last_failed_at = ?, auth_state = ? WHERE id = 1`,
			admin.PasswordHash, formatTime(admin.PasswordChangedAt), admin.FailedLogins, failedAt, string(state)); err != nil {
			return err
		}
		if change.Keep != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash != ?`, *change.Keep); err != nil {
				return err
			}
		}
		if start := change.Start; start != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash, created_at, last_seen_at) VALUES (?, ?, ?)`,
				start.TokenHash, formatTime(start.CreatedAt), formatTime(start.LastSeenAt)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE rowid NOT IN
				(SELECT rowid FROM sessions ORDER BY created_at DESC, rowid DESC LIMIT ?)`, domain.MaxSessions); err != nil {
				return err
			}
		}
		if change.Notification != nil {
			return addAdminNotification(ctx, tx, *change.Notification)
		}
		return nil
	})
}
