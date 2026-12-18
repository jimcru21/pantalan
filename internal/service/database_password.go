package service

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	errPasswordNotUp = fmt.Errorf("%w: the Database isn't running; start it to change its password", domain.ErrConflict)
	errPasswordFixed = fmt.Errorf("%w: changing a Redis Database's password isn't available yet", domain.ErrConflict)
)

// ChangePassword gives the running Database with ID id a new password:
// an SQL statement run inside its container, then the new value stored.
// Apps' env vars are left as they are. Refused while a Backup runs, and
// during a Node refresh of its App Node.
func (s *DatabaseService) ChangePassword(ctx context.Context, id, password string) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return err
	}
	if err := domain.CheckPassword(password); err != nil {
		return err
	}
	if engineOf(db.Engine).password == nil {
		return errPasswordFixed
	}
	if db.State != domain.DatabaseRunning {
		return errPasswordNotUp
	}
	if err := s.refuseBusy(id); err != nil {
		return err
	}
	node, d, err := s.deps.Runtimes.Project(ctx, db.ProjectID)
	if err != nil {
		return err
	}
	// A Node refresh cutting it off could leave the engine with a password
	// Pantalan doesn't have.
	release, err := s.deps.Nodes.tryShare(node)
	if err != nil {
		return err
	}
	defer release()
	// Once the engine has the new password, store it whatever the
	// request does: the engine and the store must not disagree.
	ctx = context.WithoutCancel(ctx)
	code, out, err := d.Runtime.Exec(ctx, databaseContainerName(id), PasswordCommand(db, password))
	switch {
	case err != nil:
		return fmt.Errorf("change the password: %w", err)
	case code != 0:
		return fmt.Errorf("changing the password exited with %d: %s", code, lastLines(out, backupErrorTail))
	}
	if err := s.deps.Databases.SetDatabasePassword(ctx, id, password); err != nil {
		return err
	}
	s.deps.AdminTools.Changed(ctx, db.ProjectID, db.Engine)
	return nil
}

// PasswordCommand is the command that gives db's user password inside
// its container: ALTER ROLE through local psql, or ALTER USER as root.
// The username is an identifier and the password letters and digits
// (domain.Validate), so neither needs escaping.
func PasswordCommand(db domain.Database, password string) []string {
	return engineOf(db.Engine).password(db, password)
}
