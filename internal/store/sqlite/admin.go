package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The admin table holds at most one row, pinned to id 1. Each method here
// that writes more than one statement runs in one transaction that takes
// the write lock when it begins (BEGIN IMMEDIATE, see dsn), so the CLI and
// a running service sharing the file serialise on it.

func (s *Store) CreateAdmin(ctx context.Context, admin domain.Admin) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO admin (id, username, password_hash, created_at, password_changed_at)
		VALUES (1, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		admin.Username, admin.PasswordHash, formatTime(admin.CreatedAt), formatTime(admin.PasswordChangedAt))
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("%w: an Admin already exists", domain.ErrConflict))
}

func (s *Store) GetAdmin(ctx context.Context) (domain.Admin, error) {
	return getAdmin(ctx, s.db)
}

func (s *Store) AdminIdentity(ctx context.Context) (username string, authenticatorEnabled bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT username,
		COALESCE(length(json_extract(auth_state, '$.seed')), 0) > 0
		FROM admin WHERE id = 1`).Scan(&username, &authenticatorEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	}
	return
}

// ResetPassword runs in one transaction, so a running service sees either
// the old password and sessions or the new password and none.
func (s *Store) ResetPassword(ctx context.Context, hash string, at time.Time) error {
	return s.UpdateAdminAuth(ctx, "", func(admin *domain.Admin, auth *domain.AdminAuth, _ domain.Session) (domain.AdminSessionChange, error) {
		admin.PasswordHash, admin.PasswordChangedAt = hash, at
		admin.FailedLogins, admin.LastFailedAt = 0, time.Time{}
		auth.Epoch++
		auth.Pending = nil
		auth.EnrollmentRequired = auth.EnrollmentRequired || !auth.EnrollmentExpires.IsZero()
		auth.EnrollmentHash, auth.EnrollmentExpires = "", time.Time{}
		keep := ""
		n := domain.AdminPasswordReset.Notification(domain.NewID(), at)
		return domain.AdminSessionChange{Keep: &keep, Notification: &n}, nil
	})
}

// inTx runs f in a transaction and commits it unless f fails.
func (s *Store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil) // BEGIN IMMEDIATE (see dsn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// queryer is what reading the Admin needs: a database or a transaction.
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getAdmin(ctx context.Context, q queryer) (domain.Admin, error) {
	var (
		a                            domain.Admin
		lastFailed                   sql.NullString
		createdAt, passwordChangedAt string
	)
	err := q.QueryRowContext(ctx, `SELECT username, password_hash, failed_logins, last_failed_at, created_at, password_changed_at
		FROM admin WHERE id = 1`).Scan(&a.Username, &a.PasswordHash, &a.FailedLogins, &lastFailed, &createdAt, &passwordChangedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Admin{}, fmt.Errorf("admin: %w", domain.ErrNotFound)
	}
	if err != nil {
		return domain.Admin{}, err
	}
	if a.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.Admin{}, err
	}
	if a.PasswordChangedAt, err = parseTime(passwordChangedAt); err != nil {
		return domain.Admin{}, err
	}
	if lastFailed.Valid {
		if a.LastFailedAt, err = parseTime(lastFailed.String); err != nil {
			return domain.Admin{}, err
		}
	}
	return a, nil
}
