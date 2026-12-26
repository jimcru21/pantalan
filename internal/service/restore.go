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
	errNothingToLoad = fmt.Errorf("%w: only a completed local Backup can be restored", domain.ErrConflict)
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
	case from.State != domain.BackupDone || from.Bucket != "":
		return domain.Database{}, errNothingToLoad
	case db.State != domain.DatabaseRunning:
		return domain.Database{}, errRestoreNotUp
	}
	if err := s.checkLocalBackup(db, from); err != nil {
		return domain.Database{}, err
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, err
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, err
	}
	done, err := s.deps.Turns.Restore(node)
	if err != nil {
		return domain.Database{}, err
	}
	before, destination, err := s.recordBackup(ctx, id, domain.BackupBeforeRestore)
	if err != nil {
		done()
		return domain.Database{}, err
	}
	// Recorded up front, so a restore cut off by a Pantalan restart shows
	// as failed; how it ends replaces it, and until then Get hides it.
	recovery := "restore it to get back"
	if before.Bucket != "" {
		recovery = "retrieve it from its S3 bucket; Dashboard restore isn't available for S3 Backups"
	}
	cutOff := fmt.Sprintf(`Pantalan stopped while the restore ran, so it may have left the data half restored; if the "Before restore" Backup taken %s is done, %s.`, before.CreatedAt.Format(restoreTimes), recovery)
	if err := s.deps.Databases.SetDatabaseRestoreError(ctx, id, cutOff); err != nil {
		before.State, before.Error = domain.BackupFailed, "The restore couldn't start."
		_ = s.finishBackup(context.Background(), db, before)
		done()
		return domain.Database{}, err
	}
	s.setActivity(id, domain.DatabaseRestoring)
	go func() {
		defer done()
		s.restore(d.Runtime, db, from, before, destination)
	}()
	return withActivity(db, s.activity(db.ID)), nil
}

// DismissRestoreError clears why the Database's last restore failed.
// Refused while a restore runs: its error is the one in case Pantalan
// stops.
func (s *DatabaseService) DismissRestoreError(ctx context.Context, id string) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	if s.activity(id) == domain.DatabaseRestoring {
		return errRestoring
	}
	return s.deps.Databases.SetDatabaseRestoreError(ctx, id, "")
}

// restore takes Backup before of db, which runs on rt, then, if it is
// done, loads Backup from into db, and records how both ended.
func (s *DatabaseService) restore(rt Runtime, db domain.Database, from, before domain.Backup, destination domain.BackupDestinationConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	before = s.performBackup(ctx, rt, db, before, destination)
	var reason string
	if err := s.finishBackup(context.Background(), db, before); err != nil || before.State != domain.BackupDone {
		reason = `The restore didn't start: its "Before restore" Backup failed, so the data is as it was.`
	} else {
		reason = s.load(ctx, rt, db, from, before)
	}
	// Record first: a restore is seen to end when the activity goes.
	if err := s.deps.Databases.SetDatabaseRestoreError(context.Background(), db.ID, reason); err != nil {
		s.deps.Log.Error("record restore", "database", db.ID, "err", err)
	}
	s.deps.Log.Info("restore ended", "database", db.ID, "backup", from.ID, "reason", reason)
	s.setActivity(db.ID, "")
}

// load feeds Backup from's file to db's restore command, and returns why
// it failed, naming Backup before to get back with, or "".
func (s *DatabaseService) load(ctx context.Context, rt Runtime, db domain.Database, from, before domain.Backup) string {
	engine := engineOf(db.Engine)
	why := func() string {
		f, err := os.Open(s.backupPath(db, from))
		if err != nil {
			return fmt.Sprintf("open the Backup: %v", err)
		}
		defer f.Close()
		var in io.Reader = f
		if engine.gzipped {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return fmt.Sprintf("read the Backup: %v", err)
			}
			in = gz
		}
		code, stderr, err := rt.ExecStream(ctx, databaseContainerName(db.ID), RestoreCommand(db), in, io.Discard)
		return execFailure(ctx, "restore", code, stderr, err)
	}()
	if why == "" {
		return ""
	}
	at := before.CreatedAt.Format(restoreTimes)
	if before.Bucket != "" {
		return fmt.Sprintf("The restore failed. Retrieve the \"Before restore\" Backup taken %s from its S3 bucket; Dashboard restore isn't available for it.\n%s", at, why)
	}
	return fmt.Sprintf(engine.restoreFailed, at, why)
}

// restoreTimes is how a restore's error names when its "Before restore"
// Backup was taken (in UTC, as Backups are recorded).
const restoreTimes = "2006-01-02 15:04:05 UTC"

// restoreScratch is the database a PostgreSQL restore loads into before
// it takes the real one's place.
const restoreScratch = "pantalan_restore"

// RestoreCommand is the command that loads a Backup's dump, fed on its
// stdin (gunzipped), into db's database inside its container.
// PostgreSQL: pg_restore into a scratch database, which then replaces
// the real one, so a failed restore leaves the data untouched. MariaDB:
// the dump drops and recreates the database itself, as root.
func RestoreCommand(db domain.Database) []string { return engineOf(db.Engine).restore(db) }
