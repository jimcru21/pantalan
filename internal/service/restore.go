package service

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	errRestoring     = fmt.Errorf("%w: a restore of this Database is running; wait for it to end", domain.ErrConflict)
	errRestoreNotUp  = fmt.Errorf("%w: the Database isn't running; start it to restore a Backup", domain.ErrConflict)
	errNothingToLoad = fmt.Errorf("%w: only a done Backup can be restored", domain.ErrConflict)
)

// Restore replaces the data of the running Database with ID id with its
// done Backup backupID's. It returns the Database as restoring, and the
// restore runs in the background: first a "Before restore" Backup, whose
// failure stops it, then the Backup's file loaded inside the container.
// How it ended is the Database's RestoreError.
func (s *DatabaseService) Restore(ctx context.Context, id, backupID string) (domain.Database, error) {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, from, err := s.backupOf(ctx, id, backupID)
	switch {
	case err != nil:
		return domain.Database{}, err
	case from.State != domain.BackupDone:
		return domain.Database{}, errNothingToLoad
	case db.State != domain.DatabaseRunning:
		return domain.Database{}, errRestoreNotUp
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, err
	}
	before := domain.Backup{ID: domain.NewID(), DatabaseID: id, Kind: domain.BackupBeforeRestore, State: domain.BackupRunning, CreatedAt: s.deps.Now().UTC()}
	if err := s.deps.Databases.CreateBackup(ctx, before); err != nil {
		return domain.Database{}, fmt.Errorf("create backup: %w", err)
	}
	if err := s.deps.Databases.SetDatabaseRestoreError(ctx, id, ""); err != nil {
		return domain.Database{}, err
	}
	db.RestoreError = ""
	s.setActivity(id, domain.DatabaseRestoring)
	go s.restore(db, from, before)
	return s.withActivity(db), nil
}

// restore takes Backup before of db, then, if it is done, loads Backup
// from into db, and records how both ended.
// shortcut: a restore cut off by a Pantalan restart records nothing (its Before restore Backup is failed by recoverBackups); persist the activity if that bites.
func (s *DatabaseService) restore(db domain.Database, from, before domain.Backup) {
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	size, reason := s.writeBackup(ctx, db, before)
	state := domain.BackupDone
	if reason != "" {
		state = domain.BackupFailed
	}
	repo, log := s.deps.Databases, s.deps.Log
	if err := repo.FinishBackup(context.Background(), before.ID, state, size, reason); err != nil {
		log.Error("record backup", "database", db.ID, "backup", before.ID, "err", err)
	}
	if reason != "" {
		reason = `The restore didn't start: its "Before restore" Backup failed, so the data is as it was.`
	} else {
		reason = s.load(ctx, db, from, before)
	}
	// Record first: a restore is seen to end when the activity goes.
	if err := repo.SetDatabaseRestoreError(context.Background(), db.ID, reason); err != nil {
		log.Error("record restore", "database", db.ID, "err", err)
	}
	log.Info("restore ended", "database", db.ID, "backup", from.ID, "reason", reason)
	s.setActivity(db.ID, "")
}

// load feeds Backup from's file to db's restore command, and returns why
// it failed, naming Backup before to get back with, or "".
func (s *DatabaseService) load(ctx context.Context, db domain.Database, from, before domain.Backup) string {
	why := func() string {
		f, err := os.Open(s.backupPath(db, from))
		if err != nil {
			return fmt.Sprintf("open the Backup: %v", err)
		}
		defer f.Close()
		var in io.Reader = f
		if db.Engine == domain.EngineMariaDB {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return fmt.Sprintf("read the Backup: %v", err)
			}
			in = gz
		}
		code, stderr, err := s.deps.Runtime.ExecStream(ctx, databaseContainerName(db.ID), RestoreCommand(db), in, io.Discard)
		var reason string
		switch {
		case ctx.Err() != nil:
			reason = fmt.Sprintf("the restore didn't end within %s", backupTimeout)
		case err != nil:
			reason = fmt.Sprintf("run the restore: %v", err)
		case code != 0:
			reason = fmt.Sprintf("the restore exited with %d", code)
		default:
			return ""
		}
		if tail := lastLines(stderr, backupErrorTail); tail != "" {
			reason += "; its last lines:\n" + tail
		}
		return reason
	}()
	if why == "" {
		return ""
	}
	taken := before.CreatedAt.UTC().Format("2006-01-02 15:04:05") + " UTC"
	if db.Engine == domain.EngineMariaDB {
		return fmt.Sprintf("The restore failed, and the Database is left as the restore left it; to get back, restore the \"Before restore\" Backup taken %s.\n%s", taken, why)
	}
	return fmt.Sprintf("The restore failed, and the data is as it was; the \"Before restore\" Backup taken %s holds it too.\n%s", taken, why)
}

// restoreScratch is the database a PostgreSQL restore loads into before
// it takes the real one's place.
const restoreScratch = "pantalan_restore"

// RestoreCommand is the command that loads a Backup's dump, fed on its
// stdin (MariaDB's gunzipped), into db's database inside its container.
// PostgreSQL: pg_restore into a scratch database, which then replaces
// the real one, so a failed restore leaves the data untouched. MariaDB:
// the dump drops and recreates the database itself, as root, whose
// password the container has in its environment.
func RestoreCommand(db domain.Database) []string {
	if db.Engine == domain.EngineMariaDB {
		return []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb --user=root`}
	}
	scratch := restoreScratch
	if db.DatabaseName == scratch {
		scratch += "_2"
	}
	// $1 user, $2 database, $3 scratch: identifiers (domain.Validate), so
	// quoting them is enough.
	return []string{"sh", "-c", `set -e
user=$1
sql() { PGOPTIONS='-c client_min_messages=warning' psql --username="$user" --dbname=postgres --set=ON_ERROR_STOP=1 --quiet "$@"; }
sql -c "DROP DATABASE IF EXISTS \"$3\"" -c "CREATE DATABASE \"$3\""
if ! pg_restore --username="$user" --dbname="$3" --exit-on-error; then
	sql -c "DROP DATABASE \"$3\""
	exit 1
fi
sql -c "DROP DATABASE \"$2\" WITH (FORCE)" -c "ALTER DATABASE \"$3\" RENAME TO \"$2\""`,
		"sh", db.Username, db.DatabaseName, scratch}
}
