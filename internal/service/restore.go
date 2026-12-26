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
	rt, done, err := s.restoreTurn(ctx, db)
	if err != nil {
		return domain.Database{}, err
	}
	before, destination, err := s.recordBackup(ctx, id, domain.BackupBeforeRestore)
	if err != nil {
		done()
		return domain.Database{}, err
	}
	if err := s.recordRestoreCutoff(ctx, db, before); err != nil {
		before.State, before.Error = domain.BackupFailed, "The restore couldn't start."
		_ = s.finishBackup(context.Background(), db, before)
		done()
		return domain.Database{}, err
	}
	return s.launchRestore(db, done, func(ctx context.Context) string {
		if reason := s.protectRestore(ctx, rt, db, before, destination, false); reason != "" {
			return reason
		}
		return s.load(ctx, rt, db, s.backupPath(db, from), nil, before)
	}), nil
}

// restoreTurn reserves the App Node and Database; the caller holds runs.mu.
func (s *DatabaseService) restoreTurn(ctx context.Context, db domain.Database) (Runtime, func(), error) {
	if err := s.refuseBusy(db.ID); err != nil {
		return nil, nil, err
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return nil, nil, err
	}
	done, err := s.deps.Turns.Restore(node)
	return d.Runtime, done, err
}

// A restart leaves this message until the Admin dismisses it or retries.
func (s *DatabaseService) recordRestoreCutoff(ctx context.Context, db domain.Database, before domain.Backup) error {
	recovery := "restore it to get back"
	if before.Bucket != "" {
		recovery = "restore it from its S3 bucket with authorized read credentials"
	}
	cutOff := fmt.Sprintf(`Pantalan stopped while the restore ran, so it may have left the data half restored; if the "Before restore" Backup taken %s is done, %s.`, before.CreatedAt.Format(restoreTimes), recovery)
	return s.deps.Databases.SetDatabaseRestoreError(ctx, db.ID, cutOff)
}

func (s *DatabaseService) launchRestore(db domain.Database, done func(), work func(context.Context) string) domain.Database {
	s.setActivity(db.ID, domain.DatabaseRestoring)
	go func() {
		defer done()
		ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
		defer cancel()
		reason := work(ctx)
		// Record first: a restore is seen to end when the activity goes.
		if err := s.deps.Databases.SetDatabaseRestoreError(context.Background(), db.ID, reason); err != nil {
			s.deps.Log.Error("record restore", "database", db.ID, "err", err)
		}
		s.deps.Log.Info("restore ended", "database", db.ID, "reason", reason)
		s.setActivity(db.ID, "")
	}()
	return withActivity(db, domain.DatabaseRestoring)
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

func (s *DatabaseService) protectRestore(ctx context.Context, rt Runtime, db domain.Database, before domain.Backup, destination domain.BackupDestinationConfig, redact bool) string {
	before = s.performBackup(ctx, rt, db, before, destination)
	if redact && before.State == domain.BackupFailed {
		before.Error = "The Backup failed. Check the target Database, backup storage, and configured destination."
	}
	if err := s.finishBackup(context.Background(), db, before); err != nil || before.State != domain.BackupDone {
		return `The restore didn't start: its "Before restore" Backup failed, so the data is as it was.`
	}
	return ""
}

// load feeds a local path or a validated S3 staging file to the restore command.
func (s *DatabaseService) load(ctx context.Context, rt Runtime, db domain.Database, path string, staged *os.File, before domain.Backup) string {
	engine := engineOf(db.Engine)
	why := func() string {
		f := staged
		if f == nil {
			var err error
			f, err = os.Open(path)
			if err != nil {
				return fmt.Sprintf("open the Backup: %v", err)
			}
			defer f.Close()
		}
		var in io.Reader = f
		if engine.gzipped {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return fmt.Sprintf("read the Backup: %v", err)
			}
			defer gz.Close()
			in = gz
		}
		cmd := RestoreCommand(db)
		if staged != nil {
			cmd = s3DatabaseRestoreCommand(db)
		}
		code, stderr, err := rt.ExecStream(ctx, databaseContainerName(db.ID), cmd, in, io.Discard)
		return execFailure(ctx, "restore", code, stderr, err)
	}()
	if why == "" {
		return ""
	}
	if staged != nil {
		why = "Pantalan couldn't load the Backup. Check engine and version compatibility and the target Database's health."
	}
	at := before.CreatedAt.Format(restoreTimes)
	if before.Bucket != "" {
		return fmt.Sprintf("The restore failed. Restore the \"Before restore\" Backup taken %s from its S3 bucket with authorized read credentials.\n%s", at, why)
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
