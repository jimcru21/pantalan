package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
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
)

var (
	errBackingUp = fmt.Errorf("%w: a Backup of this Database is running; wait for it to end", domain.ErrConflict)
	errNotUp     = fmt.Errorf("%w: the Database isn't running; start it to back it up", domain.ErrConflict)
)

// BackUp takes a manual Backup of the running Database with ID id: it
// returns the Backup as running, and the dump runs in the background,
// one at a time per Database. While it runs, Stop, Restart and Delete
// are refused.
func (s *DatabaseService) BackUp(ctx context.Context, id string) (domain.Backup, error) {
	db, b, err := s.startBackup(ctx, id, domain.BackupManual)
	if err != nil {
		return domain.Backup{}, err
	}
	go s.dump(db, b)
	return b, nil
}

// startBackup records a running Backup of kind of the running Database
// with ID id and makes it the Database's activity; the caller dumps it.
func (s *DatabaseService) startBackup(ctx context.Context, id string, kind domain.BackupKind) (domain.Database, domain.Backup, error) {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	switch {
	case err != nil:
		return domain.Database{}, domain.Backup{}, err
	case db.State != domain.DatabaseRunning:
		return domain.Database{}, domain.Backup{}, errNotUp
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, domain.Backup{}, err
	}
	b := domain.Backup{ID: domain.NewID(), DatabaseID: id, Kind: kind, State: domain.BackupRunning, CreatedAt: s.deps.Now().UTC()}
	if err := s.deps.Databases.CreateBackup(ctx, b); err != nil {
		return domain.Database{}, domain.Backup{}, fmt.Errorf("create backup: %w", err)
	}
	s.setActivity(id, domain.DatabaseBackingUp)
	return db, b, nil
}

// SetBackupSchedule switches the Database's daily Backup on or off and
// sets how many scheduled Backups it keeps; fewer are pruned at its next
// scheduled Backup.
func (s *DatabaseService) SetBackupSchedule(ctx context.Context, id string, daily bool, keep int) (domain.Database, error) {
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
	if _, err := s.deps.Databases.GetDatabase(ctx, id); err != nil {
		return nil, err
	}
	return s.deps.Databases.ListBackups(ctx, id)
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
	f, err := os.Open(s.backupPath(db, b))
	if err != nil {
		return nil, "", err
	}
	name := domain.InternalName(db.Name) + "-" + b.CreatedAt.UTC().Format("2006-01-02-150405") + backupExt(db)
	return f, name, nil
}

// DeleteBackup deletes a Backup of the Database with ID id, and its
// file. A running one is refused.
func (s *DatabaseService) DeleteBackup(ctx context.Context, id, backupID string) error {
	db, b, err := s.backupOf(ctx, id, backupID)
	if err != nil {
		return err
	}
	if b.State == domain.BackupRunning {
		return errBackingUp
	}
	if err := os.Remove(s.backupPath(db, b)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove the backup file: %w", err)
	}
	return s.deps.Databases.DeleteBackup(ctx, backupID)
}

// backupOf reads the Database with ID id and its Backup backupID; a
// Backup of another Database is not found.
func (s *DatabaseService) backupOf(ctx context.Context, id, backupID string) (domain.Database, domain.Backup, error) {
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return domain.Database{}, domain.Backup{}, err
	}
	b, err := s.deps.Databases.GetBackup(ctx, backupID)
	if err == nil && b.DatabaseID != id {
		err = fmt.Errorf("backup %s of database %s: %w", backupID, id, domain.ErrNotFound)
	}
	return db, b, err
}

// recoverBackups records the Backups that were running when Pantalan
// stopped as failed, and removes their partial files.
func (s *DatabaseService) recoverBackups(ctx context.Context) error {
	if err := s.deps.Databases.FailRunningBackups(ctx, "Pantalan stopped while the Backup ran"); err != nil {
		return fmt.Errorf("fail running backups: %w", err)
	}
	partial, _ := filepath.Glob(filepath.Join(s.deps.BackupDir, "*", "*.tmp"))
	for _, p := range partial {
		if err := os.Remove(p); err != nil {
			s.deps.Log.Error("remove a partial backup", "file", p, "err", err)
		}
	}
	return nil
}

// dump takes Backup b of db and records how it ended.
func (s *DatabaseService) dump(db domain.Database, b domain.Backup) {
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	size, reason := s.writeBackup(ctx, db, b)
	state := domain.BackupDone
	if reason != "" {
		state = domain.BackupFailed
	}
	// Let go of the Database first, so a Backup listed as ended no longer
	// holds it; and read s before recording, as setState does.
	s.setActivity(db.ID, "")
	repo, log := s.deps.Databases, s.deps.Log
	if err := repo.FinishBackup(context.Background(), b.ID, state, size, reason); err != nil {
		log.Error("record backup", "database", db.ID, "backup", b.ID, "err", err)
		return
	}
	log.Info("backup "+string(state), "database", db.ID, "backup", b.ID, "reason", reason)
}

// writeBackup streams db's dump out of its container into a temporary
// file, and renames it to b's file only once the dump exited 0 and
// passed its check. It returns the file's size, or why it failed.
func (s *DatabaseService) writeBackup(ctx context.Context, db domain.Database, b domain.Backup) (int64, string) {
	final := s.backupPath(db, b)
	if err := os.MkdirAll(filepath.Dir(final), 0o750); err != nil {
		return 0, fmt.Sprintf("make the backup folder: %v", err)
	}
	tmp := final + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, fmt.Sprintf("create the backup file: %v", err)
	}
	defer os.Remove(tmp) // after a rename, there is none
	check := &dumpEdges{}
	var out io.Writer = io.MultiWriter(f, check)
	var gz *gzip.Writer
	if db.Engine == domain.EngineMariaDB {
		// mariadb-dump writes plain SQL; gzipping here keeps its exit
		// code the command's own, with no shell pipeline.
		gz = gzip.NewWriter(f)
		out = io.MultiWriter(gz, check)
	}
	code, stderr, err := s.deps.Runtime.ExecStream(ctx, databaseContainerName(db.ID), BackupCommand(db), nil, out)
	if err == nil && gz != nil {
		err = gz.Close()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	var reason string
	switch {
	case ctx.Err() != nil:
		reason = fmt.Sprintf("the Backup didn't end within %s", backupTimeout)
	case err != nil:
		reason = fmt.Sprintf("write the Backup: %v", err)
	case code != 0:
		reason = fmt.Sprintf("the dump exited with %d", code)
	case !check.valid(db.Engine):
		reason = "the dump is incomplete"
	}
	if reason != "" {
		if tail := lastLines(stderr, backupErrorTail); tail != "" {
			reason += "; its last lines:\n" + tail
		}
		return 0, reason
	}
	if err := os.Rename(tmp, final); err != nil {
		return 0, fmt.Sprintf("keep the Backup: %v", err)
	}
	info, err := os.Stat(final)
	if err != nil {
		return 0, fmt.Sprintf("read the Backup's size: %v", err)
	}
	return info.Size(), ""
}

// BackupCommand is the command that writes a dump of db's database to
// stdout inside its container: pg_dump's custom format, or mariadb-dump
// as root, whose password the container has in its environment, so it
// is in no command line.
func BackupCommand(db domain.Database) []string {
	if db.Engine == domain.EngineMariaDB {
		return []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb-dump --user=root --single-transaction --routines --events --hex-blob --add-drop-database --databases "$1"`,
			"sh", db.DatabaseName}
	}
	return []string{"pg_dump", "--username=" + db.Username, "--dbname=" + db.DatabaseName, "--format=custom"}
}

// ValidDump reports whether dump, a whole dump as BackupCommand writes
// it, passes the check a Backup must pass.
func ValidDump(engine domain.Engine, dump []byte) bool {
	var e dumpEdges
	e.Write(dump)
	return e.valid(engine)
}

// dumpEdges keeps the start and the end of a dump as it streams past,
// enough to check it: a PostgreSQL archive starts with PGDMP, and
// mariadb-dump's last line says the dump completed.
type dumpEdges struct {
	head, tail []byte
}

const dumpTail = 512

func (e *dumpEdges) Write(p []byte) (int, error) {
	if n := 5 - len(e.head); n > 0 {
		e.head = append(e.head, p[:min(n, len(p))]...)
	}
	e.tail = append(e.tail, p...)
	if len(e.tail) > dumpTail {
		e.tail = e.tail[len(e.tail)-dumpTail:]
	}
	return len(p), nil
}

func (e *dumpEdges) valid(engine domain.Engine) bool {
	if engine == domain.EngineMariaDB {
		lines := strings.Split(strings.TrimSpace(string(e.tail)), "\n")
		return strings.HasPrefix(lines[len(lines)-1], "-- Dump completed")
	}
	return bytes.Equal(e.head, []byte("PGDMP"))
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
func backupExt(db domain.Database) string {
	if db.Engine == domain.EngineMariaDB {
		return ".sql.gz"
	}
	return ".dump"
}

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
	return nil
}
