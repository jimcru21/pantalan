package service

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	// backupTimeout is how long one Backup may take before it fails.
	backupTimeout = time.Hour
	// backupErrorTail is how many of its last lines of output a failed
	// Backup shows.
	backupErrorTail = 20

	localBackupUnavailable = "the local Backup file isn't available on this Node"
)

var (
	errBackingUp              = fmt.Errorf("%w: a Backup of this Database is running; wait for it to end", domain.ErrConflict)
	errNotUp                  = fmt.Errorf("%w: the Database isn't running; start it to back it up", domain.ErrConflict)
	errNoBackups              = fmt.Errorf("%w: a Redis Database has no Backups", domain.ErrConflict)
	errLocalBackupUnavailable = fmt.Errorf("%w: %s", domain.ErrConflict, localBackupUnavailable)
)

// BackUp takes a manual Backup of the running Database with ID id: it
// returns the Backup as running, and takes it in the background, one at
// a time per Database. While it runs, Stop, Restart and Delete
// are refused.
func (s *DatabaseService) BackUp(ctx context.Context, id string) (domain.Backup, error) {
	_, b, take, err := s.startBackup(ctx, id, domain.BackupManual)
	if err != nil {
		return domain.Backup{}, err
	}
	go take()
	return b, nil
}

// startBackup records a running Backup of kind of the running Database
// with ID id and makes it the Database's activity; the caller takes it
// with take. Its App Node must be reachable.
func (s *DatabaseService) startBackup(ctx context.Context, id string, kind domain.BackupKind) (db domain.Database, b domain.Backup, take func(), err error) {
	if s.deps.RecoveryBackup != nil {
		if err := s.deps.RecoveryBackup(ctx, id, kind); err != nil {
			return domain.Database{}, domain.Backup{}, nil, err
		}
	}
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err = s.databaseWithBackups(ctx, id)
	switch {
	case err != nil:
		return domain.Database{}, domain.Backup{}, nil, err
	case db.State != domain.DatabaseRunning:
		return domain.Database{}, domain.Backup{}, nil, errNotUp
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, domain.Backup{}, nil, err
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, domain.Backup{}, nil, err
	}
	done, err := s.deps.Turns.Backup(node)
	if err != nil {
		return domain.Database{}, domain.Backup{}, nil, err
	}
	b, destination, err := s.recordBackup(ctx, id, kind)
	if err != nil {
		done()
		return domain.Database{}, domain.Backup{}, nil, err
	}
	s.setActivity(id, domain.DatabaseBackingUp)
	return db, b, func() {
		defer done()
		s.takeBackup(d.Runtime, db, b, destination)
	}, nil
}

func (s *DatabaseService) recordBackup(ctx context.Context, id string, kind domain.BackupKind) (domain.Backup, domain.BackupDestinationConfig, error) {
	destination, err := s.backupDestination(ctx)
	if err != nil {
		return domain.Backup{}, destination, err
	}
	d := destination.Destination
	b := domain.Backup{
		ID: domain.NewID(), DatabaseID: id, Kind: kind, State: domain.BackupRunning,
		CreatedAt: s.deps.Now().UTC(), Bucket: d.Bucket, Endpoint: d.Endpoint, Region: d.Region,
	}
	if err := s.deps.Databases.CreateBackup(ctx, b); err != nil {
		return domain.Backup{}, destination, fmt.Errorf("create backup: %w", err)
	}
	return b, destination, nil
}

// SetBackupSchedule switches the Database's daily Backup on or off and
// sets how many scheduled Backups it keeps; fewer are pruned at its next
// scheduled Backup.
func (s *DatabaseService) SetBackupSchedule(ctx context.Context, id string, daily bool, keep int) (domain.Database, error) {
	if _, err := s.databaseWithBackups(ctx, id); err != nil {
		return domain.Database{}, err
	}
	if err := domain.CheckKeepBackups(keep); err != nil {
		return domain.Database{}, err
	}
	if err := s.deps.Databases.SetDatabaseBackupSchedule(ctx, id, daily, keep); err != nil {
		return domain.Database{}, err
	}
	return s.Get(ctx, id)
}

// Backups lists the Database's Backups, newest first.
func (s *DatabaseService) Backups(ctx context.Context, id string) ([]domain.Backup, error) {
	db, err := s.databaseWithBackups(ctx, id)
	if err != nil {
		return nil, err
	}
	backups, err := s.deps.Databases.ListBackups(ctx, id)
	for i := range backups {
		b := &backups[i]
		switch {
		case b.State == domain.BackupRunning:
			b.ObjectKey = ""
			b.Size = 0
		case b.State == domain.BackupDone && b.Bucket == "" && s.checkLocalBackup(db, *b) != nil:
			// A restored installation retains the history, not the file.
			b.State, b.Error = domain.BackupFailed, localBackupUnavailable
		}
	}
	return backups, err
}

func (s *DatabaseService) checkLocalBackup(db domain.Database, b domain.Backup) error {
	info, err := os.Lstat(s.backupPath(db, b))
	if os.IsNotExist(err) || (err == nil && !info.Mode().IsRegular()) {
		return errLocalBackupUnavailable
	}
	return err
}

// BackupFile opens the file of a done Backup of the Database with ID id,
// and names it for a download after the Database and the Backup's time.
// The caller closes it.
func (s *DatabaseService) BackupFile(ctx context.Context, id, backupID string) (*os.File, string, error) {
	db, b, err := s.backupOf(ctx, id, backupID)
	if err != nil {
		return nil, "", err
	}
	if b.State != domain.BackupDone {
		return nil, "", fmt.Errorf("%w: the Backup is %s, so it has no file", domain.ErrConflict, b.State)
	}
	if b.Bucket != "" {
		return nil, "", fmt.Errorf("%w: retrieve the S3 Backup from its bucket", domain.ErrConflict)
	}
	if err := s.checkLocalBackup(db, b); err != nil {
		return nil, "", err
	}
	f, err := os.Open(s.backupPath(db, b))
	if os.IsNotExist(err) {
		return nil, "", errLocalBackupUnavailable
	}
	if err != nil {
		return nil, "", err
	}
	name := domain.InternalName(db.Name) + "-" + b.CreatedAt.UTC().Format("2006-01-02-150405") + backupExt(db)
	return f, name, nil
}

// DeleteBackup deletes a Backup of the Database with ID id, and its
// file. Running Backups and Backups of a restoring Database are protected.
func (s *DatabaseService) DeleteBackup(ctx context.Context, id, backupID string) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, b, err := s.backupOf(ctx, id, backupID)
	if err != nil {
		return err
	}
	if s.activity(id) == domain.DatabaseRestoring {
		return errRestoring
	}
	if s.restorePending(id) {
		return errRestoreUnconfirmed
	}
	if b.State == domain.BackupRunning {
		return errBackingUp
	}
	if b.Bucket == "" || b.StagingPath != "" {
		if err := os.Remove(s.backupPath(db, b)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove the backup file: %w", err)
		}
	}
	return s.deps.Databases.DeleteBackup(ctx, backupID)
}

// backupOf reads the Database with ID id and its Backup backupID; a
// Backup of another Database is not found.
func (s *DatabaseService) backupOf(ctx context.Context, id, backupID string) (domain.Database, domain.Backup, error) {
	db, err := s.databaseWithBackups(ctx, id)
	if err != nil {
		return domain.Database{}, domain.Backup{}, err
	}
	b, err := s.deps.Databases.GetBackup(ctx, backupID)
	if err == nil && b.DatabaseID != id {
		err = fmt.Errorf("backup %s of database %s: %w", backupID, id, domain.ErrNotFound)
	}
	return db, b, err
}

// recoverBackups finishes a recorded upload or keeps the validated file
// when confirmation was not recorded. Temporary dumps never count.
func (s *DatabaseService) recoverBackups(ctx context.Context) error {
	partial, _ := fs.Glob(os.DirFS(s.deps.BackupDir), "*/*.tmp")
	for _, file := range partial {
		p := filepath.Join(s.deps.BackupDir, file)
		if err := os.Remove(p); err != nil {
			s.deps.Log.Error("remove a partial backup", "file", p, "err", err)
		}
	}
	running, err := s.deps.Databases.RunningBackups(ctx)
	if err != nil {
		return fmt.Errorf("list running backups: %w", err)
	}
	for _, b := range running {
		db, err := s.deps.Databases.GetDatabase(ctx, b.DatabaseID)
		if err != nil {
			return err
		}
		b.State, b.Error = domain.BackupFailed, "Pantalan stopped while the Backup ran"
		if b.Bucket != "" {
			staged := s.backupPath(db, b)
			if b.ObjectKey != "" {
				b.State, b.Error = domain.BackupDone, ""
				cleanBackupStage(&b, staged)
			} else if info, err := os.Stat(staged); !os.IsNotExist(err) {
				b.Error = "Pantalan stopped before the S3 upload was confirmed"
				b.StagingPath = staged
				if err == nil {
					b.Size = info.Size()
				}
			}
		}
		if err := s.finishBackup(ctx, db, b); err != nil {
			return err
		}
	}
	return nil
}

func (s *DatabaseService) takeBackup(rt Runtime, db domain.Database, b domain.Backup, destination domain.BackupDestinationConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	b = s.performBackup(ctx, rt, db, b, destination)
	// Let go before the Backup is listed as ended.
	s.setActivity(db.ID, "")
	_ = s.finishBackup(context.Background(), db, b)
}

func (s *DatabaseService) finishBackup(ctx context.Context, db domain.Database, b domain.Backup) error {
	if err := s.deps.Databases.FinishBackup(ctx, b); err != nil {
		s.deps.Log.Error("record backup", "database", db.ID, "backup", b.ID, "err", err)
		return err
	}
	s.deps.Log.Info("backup "+string(b.State), "database", db.ID, "backup", b.ID, "reason", b.Error, "cleanup_error", b.CleanupError)
	if b.State == domain.BackupFailed && b.Kind == domain.BackupScheduled {
		s.notify(domain.NotificationBackupFailed, db, "failed its scheduled Backup: "+b.Error)
	}
	return nil
}

func (s *DatabaseService) performBackup(ctx context.Context, rt Runtime, db domain.Database, b domain.Backup, c domain.BackupDestinationConfig) domain.Backup {
	b.Size, b.Error = s.writeBackup(ctx, rt, db, b)
	if b.Error != "" {
		b.State = domain.BackupFailed
		return b
	}
	b.State = domain.BackupDone
	if b.Bucket == "" {
		return b
	}

	staged := s.backupPath(db, b)
	key := path.Join("backups", db.ID, filepath.Base(staged))
	if reason := s.uploadBackup(ctx, c, key, staged); reason != "" {
		b.State, b.StagingPath, b.Error = domain.BackupFailed, staged, reason
		return b
	}
	// The durable receipt must precede unlinking the only local copy.
	if err := s.deps.Databases.ConfirmBackupUpload(context.Background(), b.ID, key, b.Size); err != nil {
		s.deps.Log.Error("record S3 upload confirmation", "backup", b.ID, "err", err)
		b.State, b.StagingPath = domain.BackupFailed, staged
		b.Error = "Pantalan couldn't record the S3 upload confirmation."
		return b
	}
	b.ObjectKey = key
	cleanBackupStage(&b, staged)
	return b
}

func (s *DatabaseService) uploadBackup(ctx context.Context, c domain.BackupDestinationConfig, key, staged string) string {
	f, err := os.Open(staged)
	if err != nil {
		return fmt.Sprintf("open the local staging file: %v", err)
	}
	defer f.Close()
	if err := syncBackupStageDirs(staged, s.deps.BackupDir); err != nil {
		return fmt.Sprintf("sync the local staging file: %v", err)
	}
	if err := s.deps.BackupUpload(ctx, c, key, f); err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return "The S3 upload was not confirmed before the Backup timed out."
	}
	return "The S3 upload was not confirmed. Check the destination and bucket permissions."
}

func syncBackupStageDirs(staged, root string) error {
	// The Database's folder and the Backups folder may both be new.
	for _, path := range []string{filepath.Dir(staged), root, filepath.Dir(root)} {
		dir, err := os.Open(path)
		if err != nil {
			return err
		}
		err = dir.Sync()
		dir.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func cleanBackupStage(b *domain.Backup, staged string) {
	if err := os.Remove(staged); err != nil && !os.IsNotExist(err) {
		b.StagingPath = staged
		b.CleanupError = "Pantalan couldn't remove the local staging file."
	}
}

// notify records a Notification of kind about db, its message db's name
// and Project followed by what.
func (s *DatabaseService) notify(kind domain.NotificationKind, db domain.Database, what string) {
	if s.deps.Notifications == nil {
		return
	}
	ctx := context.Background()
	project := projectName(ctx, s.deps.Projects, db.ProjectID)
	subject := domain.NotificationSubject{ID: db.ID, Name: db.Name, ProjectID: db.ProjectID, ProjectName: project}
	if err := s.deps.Notifications.Notify(ctx, kind, subject, db.Name+" in "+project+" "+what); err != nil {
		s.deps.Log.Error("notify", "kind", kind, "database", db.ID, "err", err)
	}
}

// writeBackup streams the engine's dump of db out of its container on
// rt, through its App Node's link for an added one, into a temporary
// file, and renames it to b's file only once the dump exited
// 0 and passed its check. It returns the file's size, or why it failed.
func (s *DatabaseService) writeBackup(ctx context.Context, rt Runtime, db domain.Database, b domain.Backup) (int64, string) {
	final := s.backupPath(db, b)
	if err := os.MkdirAll(filepath.Dir(final), 0o750); err != nil {
		return 0, fmt.Sprintf("make the backup folder: %v", err)
	}
	tmp := final + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Sprintf("create the backup file: %v", err)
	}
	defer os.Remove(tmp) // after a rename, there is none
	engine := engineOf(db.Engine)
	check := &dumpEdges{}
	var out io.Writer = io.MultiWriter(f, check)
	var gz *gzip.Writer
	if engine.gzipped {
		// Gzipping here keeps the dump's exit code the command's own, with
		// no shell pipeline.
		gz = gzip.NewWriter(f)
		out = io.MultiWriter(gz, check)
	}
	code, stderr, err := rt.ExecStream(ctx, databaseContainerName(db.ID), BackupCommand(db), nil, out)
	if err == nil && gz != nil {
		err = gz.Close()
	}
	reason := execFailure(ctx, "Backup", code, stderr, err)
	if reason == "" && !engine.validDump(check.head, check.tail) {
		reason = withLastLines("the Backup is incomplete", stderr)
	}
	if reason == "" && b.Bucket != "" {
		if err := f.Sync(); err != nil {
			reason = fmt.Sprintf("sync the local staging file: %v", err)
		}
	}
	if err := f.Close(); reason == "" && err != nil {
		reason = fmt.Sprintf("close the backup file: %v", err)
	}
	if reason != "" {
		return 0, reason
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return 0, fmt.Sprintf("read the Backup's size: %v", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		return 0, fmt.Sprintf("keep the Backup: %v", err)
	}
	return info.Size(), ""
}

// execFailure is why the command a Backup or a restore (what) ran in the
// container failed, with the last lines it wrote to stderr, or "" when
// it exited 0 in time.
func execFailure(ctx context.Context, what string, code int, stderr string, err error) string {
	var reason string
	switch {
	case ctx.Err() != nil:
		reason = fmt.Sprintf("the %s didn't end within %s", what, backupTimeout)
	case err != nil:
		reason = fmt.Sprintf("run the %s: %v", what, err)
	case code != 0:
		reason = fmt.Sprintf("the %s exited with %d", what, code)
	default:
		return ""
	}
	return withLastLines(reason, stderr)
}

// withLastLines is reason followed by the last lines of output, if any.
func withLastLines(reason, output string) string {
	if tail := lastLines(output, backupErrorTail); tail != "" {
		reason += "; its last lines:\n" + tail
	}
	return reason
}

// hasBackups reports whether db's engine can be backed up.
func hasBackups(db domain.Database) bool { return engineOf(db.Engine).backup != nil }

// databaseWithBackups reads the Database with ID id, and refuses one whose
// engine has no Backups.
func (s *DatabaseService) databaseWithBackups(ctx context.Context, id string) (domain.Database, error) {
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return domain.Database{}, err
	}
	if !hasBackups(db) {
		return domain.Database{}, errNoBackups
	}
	return db, nil
}

// BackupCommand is the command that writes the engine's dump of db's
// database to stdout inside its container: pg_dump's custom format, or
// mariadb-dump as root.
func BackupCommand(db domain.Database) []string { return engineOf(db.Engine).backup(db) }

// ValidDump reports whether dump, all a BackupCommand wrote, passes the
// check a Backup must pass.
func ValidDump(engine domain.Engine, dump []byte) bool {
	var e dumpEdges
	e.Write(dump)
	return engineOf(engine).validDump(e.head, e.tail)
}

// dumpEdges keeps the start and the end of the engine's dump as it
// streams past, enough for its engine's validDump.
type dumpEdges struct {
	head, tail []byte
}

const dumpTail = 512

func (e *dumpEdges) Write(p []byte) (int, error) {
	if n := 5 - len(e.head); n > 0 {
		e.head = append(e.head, p[:min(n, len(p))]...)
	}
	if len(p) >= dumpTail {
		e.tail = append(e.tail[:0], p[len(p)-dumpTail:]...)
	} else {
		if excess := len(e.tail) + len(p) - dumpTail; excess > 0 {
			e.tail = e.tail[:copy(e.tail, e.tail[excess:])]
		}
		e.tail = append(e.tail, p...)
	}
	return len(p), nil
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// backupPath is where Backup b of db is kept: one folder per Database.
func (s *DatabaseService) backupPath(db domain.Database, b domain.Backup) string {
	return filepath.Join(s.deps.BackupDir, db.ID, b.ID+backupExt(db))
}

// backupExt is what a Backup of db's file is: a PostgreSQL custom-format
// archive, or gzipped SQL.
func backupExt(db domain.Database) string { return engineOf(db.Engine).backupExt }

// activity is what Pantalan is doing to the Database with ID id now.
func (s *DatabaseService) activity(id string) domain.DatabaseActivity {
	s.runs.actMu.Lock()
	defer s.runs.actMu.Unlock()
	return s.runs.activity[id]
}

func (s *DatabaseService) setActivity(id string, a domain.DatabaseActivity) {
	s.runs.actMu.Lock()
	defer s.runs.actMu.Unlock()
	if a == "" {
		delete(s.runs.activity, id)
		return
	}
	s.runs.activity[id] = a
}

// refuseBusy refuses an action on the Database with ID id while a
// Backup or a restore of it runs. s.runs.mu must be held.
func (s *DatabaseService) refuseBusy(id string) error {
	switch s.activity(id) {
	case domain.DatabaseBackingUp:
		return errBackingUp
	case domain.DatabaseRestoring:
		return errRestoring
	}
	if s.restorePending(id) {
		return errRestoreUnconfirmed
	}
	return nil
}
