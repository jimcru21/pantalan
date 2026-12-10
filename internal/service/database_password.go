package service

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

var errPasswordNotUp = fmt.Errorf("%w: the Database isn't running; start it to change its password", domain.ErrConflict)

// ChangePassword gives the running Database with ID id a new password:
// an SQL statement run inside its container, then the new value stored.
// Apps' env vars are left as they are. Refused while a Backup runs.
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
	if db.State != domain.DatabaseRunning {
		return errPasswordNotUp
	}
	if err := s.refuseBusy(id); err != nil {
		return err
	}
	// Once the engine has the new password, store it whatever the
	// request does: the engine and the store must not disagree.
	ctx = context.WithoutCancel(ctx)
	code, out, err := s.deps.Runtime.Exec(ctx, databaseContainerName(id), PasswordCommand(db, password))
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
// its container: ALTER ROLE through local psql, or ALTER USER as root,
// whose password the container has in its environment. The username is
// an identifier and the password letters and digits (domain.Validate),
// so neither needs escaping.
func PasswordCommand(db domain.Database, password string) []string {
	if db.Engine == domain.EngineMariaDB {
		return []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb --user=root -e "$1"`,
			"sh", fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s'", db.Username, password)}
	}
	return []string{"psql", "--username=" + db.Username, "--dbname=" + db.DatabaseName, "--set=ON_ERROR_STOP=1",
		"--command=" + fmt.Sprintf(`ALTER ROLE "%s" PASSWORD '%s'`, db.Username, password)}
}
