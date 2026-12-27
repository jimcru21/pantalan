package service

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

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
	return s.launchRestore(db, done, func(ctx context.Context) restoreResult {
		if reason := s.protectRestore(ctx, rt, db, before, destination, false); reason != "" {
			return restoreResult{reason: reason}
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

func (s *DatabaseService) launchRestore(db domain.Database, done func(), work func(context.Context) restoreResult) domain.Database {
	s.setActivity(db.ID, domain.DatabaseRestoring)
	go func() {
		defer done()
		ctx, cancel := context.WithTimeout(s.restoreContext, backupTimeout)
		defer cancel()
		result := work(ctx)
		if result.fence.Operation != "" {
			// A confirmed result is recorded before the activity goes. An
			// unconfirmed result already has a durable cutoff message.
			if result.confirmed && !result.beginFailed {
				check, stop := context.WithTimeout(s.restoreContext, restoreProbeTimeout)
				if err := s.finishRestore(check, db.ID, result); err == nil {
					s.setActivity(db.ID, "")
					if rt, err := s.runtimeOf(check, db); err == nil {
						cleanupRestoreMarker(check, rt, result.fence)
					}
					stop()
					return
				}
				stop()
			}
			s.setActivity(db.ID, "")
			s.reconcileRestore(s.restoreContext, db, result)
			return
		}
		// Record first: a restore is seen to end when the activity goes.
		// During shutdown leave the pre-dispatch cutoff message in place.
		if s.restoreContext.Err() == nil {
			if err := s.deps.Databases.SetDatabaseRestoreError(s.restoreContext, db.ID, result.reason); err != nil {
				s.deps.Log.Error("record restore", "database", db.ID, "err", err)
			}
			s.deps.Log.Info("restore ended", "database", db.ID, "reason", result.reason)
		}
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
	if s.restorePending(id) {
		return errRestoreUnconfirmed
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

type restoreInput struct {
	io.Reader
	eof bool
}

func (r *restoreInput) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		if n != 0 {
			// Observe EOF only after the caller has accepted the final bytes.
			return n, nil
		}
		r.eof = true
	}
	return n, err
}

// load feeds a local path or a validated S3 staging file to the restore command.
func (s *DatabaseService) load(ctx context.Context, rt Runtime, db domain.Database, path string, staged *os.File, before domain.Backup) restoreResult {
	engine := engineOf(db.Engine)
	f := staged
	if f == nil {
		var err error
		f, err = os.Open(path)
		if err != nil {
			return restoreResult{reason: fmt.Sprintf("The restore didn't start: open the Backup: %v", err)}
		}
		defer f.Close()
	}
	in := &restoreInput{Reader: f}
	if engine.gzipped {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return restoreResult{reason: "The restore didn't start: Pantalan couldn't read the Backup."}
		}
		defer gz.Close()
		in.Reader = gz
	}
	cmd := RestoreCommand(db)
	if staged != nil {
		cmd = s3DatabaseRestoreCommand(db)
	}
	at := before.CreatedAt.Format(restoreTimes)
	recovery := fmt.Sprintf(` Check the Database and use its "Before restore" Backup taken %s if needed.`, at)
	if before.Bucket != "" {
		recovery = fmt.Sprintf(` Check the Database and, if needed, restore its "Before restore" Backup taken %s from S3 with authorized read credentials.`, at)
	}
	id, generation, err := rt.ContainerGeneration(ctx, databaseContainerName(db.ID))
	if err != nil || id == "" || generation == "" {
		return restoreResult{reason: "The restore didn't start: Pantalan couldn't identify the target Database container."}
	}
	op := domain.NewID()
	code, _, err := rt.Exec(ctx, id, restoreMarkerCommand(restoreArm, "arm", op))
	if err != nil || code != 0 || ctx.Err() != nil {
		return restoreResult{reason: "The restore didn't start: Pantalan couldn't arm it on the App Node."}
	}
	fence := domain.DatabaseRestoreFence{Operation: op, Container: id, Generation: generation, Before: before.ID}
	s.setRestorePending(db.ID, true)
	if err := s.deps.Databases.BeginDatabaseRestore(ctx, db.ID, fence, restoreUnconfirmed+recovery); err != nil {
		s.deps.Log.Error("persist restore fence; not dispatching", "database", db.ID, "err", err)
		return restoreResult{fence: fence, confirmed: true, beginFailed: true, reason: "The restore didn't start: Pantalan couldn't record its fence."}
	}
	code, stderr, err := rt.ExecStream(ctx, id, append(restoreMarkerCommand(restoreRun, "run", op), cmd...), in, io.Discard)
	result := restoreResult{fence: fence}
	if err != nil || ctx.Err() != nil || code < 0 || code >= 128 {
		return result
	}
	if code == 0 && db.Engine == domain.EngineMariaDB && !in.eof {
		return result
	}
	if code != 0 {
		check, cancel := context.WithTimeout(s.restoreContext, restoreProbeTimeout)
		status, _ := s.probeRestore(check, db, fence)
		cancel()
		terminal, ok := terminalRestoreCode(status)
		if !ok || terminal != code {
			return result
		}
	}
	result.confirmed = true
	if code == 0 {
		return result
	}
	if staged != nil && db.Engine == domain.EnginePostgreSQL && code == s3PostgresCleanupExitCode {
		result.reason = "The replacement succeeded, but PostgreSQL could not remove the previous Database."
		if previous, ok := s3PostgresPreviousDatabase(stderr); ok {
			result.reason = fmt.Sprintf("The replacement succeeded, but PostgreSQL could not remove the previous Database %q.", previous)
		}
		return result
	}
	why := "Pantalan couldn't load the Backup. Check engine and version compatibility and the target Database's health."
	if staged == nil {
		why = execFailure(ctx, "restore", code, stderr, nil)
		for _, secret := range []string{db.RootPassword, db.Password} {
			if secret != "" {
				why = strings.ReplaceAll(why, secret, "[redacted]")
			}
		}
	}
	result.reason = "The restore failed." + recovery + "\n" + why
	return result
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
// the real one. MariaDB:
// the dump drops and recreates the database itself, as root.
func RestoreCommand(db domain.Database) []string { return engineOf(db.Engine).restore(db) }
