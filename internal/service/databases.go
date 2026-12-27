package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// How a Database's start is watched: its health check runs every
// healthPoll until it passes, or the Database fails once its container
// stops or startTimeout passes. A first start runs initdb, which takes a
// while on a slow disk.
const (
	healthPoll   = time.Second
	startTimeout = 2 * time.Minute
	// failedLogTail is how many of its last Database Log lines a failed
	// Database shows.
	failedLogTail = 20
	// stopTimeout is how long a Database's engine has to shut down
	// cleanly on a stop: Docker's 10 seconds is too short for PostgreSQL,
	// whose manual says even 90 may not be enough.
	stopTimeout = 2 * time.Minute
)

type DatabaseDeps struct {
	Databases DatabaseRepository
	// Apps' memory Limits count toward the Capacity.
	Apps interface {
		ListApps(ctx context.Context) ([]domain.App, error)
	}
	// Runtime is the first Node's, and AppNodes resolves a Database's assignment.
	Runtime  Runtime
	AppNodes *AppNodes
	Private  *PrivateApps
	// AdminTools is told of each Database created, deleted or given a
	// new password, so its Project's admin tool lists it as it is.
	AdminTools *AdminToolService
	// BackupDir is where Backups are kept, one folder per Database.
	BackupDir          string
	BackupDestinations BackupDestinations
	BackupUpload       BackupUploader
	BackupDownload     BackupObjectDownload
	RecoveryBackup     func(context.Context, string, domain.BackupKind) error
	// Projects names a Database's Project in its Notifications.
	Projects ProjectRepository
	// Notifications records a Notification for each scheduled Backup that
	// fails or can't start, and each out-of-memory kill; nil records none.
	Notifications *NotificationService
	// Nodes keep the App Nodes the Databases run on.
	Nodes *NodeService
	// Turns has a Node refresh of an added App Node wait for the work on
	// its Databases, and an Upgrade for the Backups and restores running,
	// and refuses new work meanwhile.
	Turns *Turns
	Log   *slog.Logger
	// Now and After are the clock a start is watched by; nil means
	// time.Now and time.After.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
}

// DatabaseService creates Databases and runs them. Pantalan reaches a
// Database only through the runtime (ADR 0008): its health check runs
// inside its container, and it publishes no port.
type DatabaseService struct {
	deps             DatabaseDeps
	runs             *databaseRuns
	templateStarts   sync.WaitGroup
	restoreContext   context.Context
	restoreRecovered bool
}

// databaseRuns are the starts running in the background, by Database
// ID. mu is held through each action, so actions run one at a time and
// each first ends the start before it.
// shortcut: one lock for every Database, so a Stop's up to 2 minutes holds up actions on others; lock per Database if that bites.
type databaseRuns struct {
	mu sync.Mutex
	m  map[string]databaseRun
	// activity is what Pantalan does to a Database beside its state, by
	// ID; set under mu, read under actMu alone.
	actMu          sync.Mutex
	activity       map[string]domain.DatabaseActivity
	restorePending map[string]bool
}

type databaseRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func NewDatabaseService(deps DatabaseDeps) *DatabaseService {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.After == nil {
		deps.After = time.After
	}
	return &DatabaseService{deps: deps, restoreContext: context.Background(), runs: &databaseRuns{m: map[string]databaseRun{}, activity: map[string]domain.DatabaseActivity{}, restorePending: map[string]bool{}}}
}

// Create stores the Database as starting and returns it; its container
// starts in the background (pulling the image may take minutes), and its
// state goes on to running, or failed with why.
func (s *DatabaseService) Create(ctx context.Context, db domain.Database) (domain.Database, error) {
	db, err := s.prepareNewDatabase(ctx, db)
	if err != nil {
		return domain.Database{}, err
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, err
	}
	release, err := s.deps.Turns.DatabaseWork(node)
	if err != nil {
		return domain.Database{}, err
	}
	if err := s.prepareDatabaseStart(ctx, d.Runtime, db); err != nil {
		release()
		return domain.Database{}, err
	}
	if err := s.deps.Databases.CreateDatabase(ctx, db); err != nil {
		release()
		return domain.Database{}, fmt.Errorf("create database: %w", err)
	}
	s.deps.AdminTools.Changed(ctx, db.ProjectID, db.Engine)
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	s.launch(context.WithoutCancel(ctx), db, release, func(ctx context.Context) { s.start(ctx, d.Runtime, db) })
	return db, nil
}

func (s *DatabaseService) prepareNewDatabase(ctx context.Context, db domain.Database) (domain.Database, error) {
	if db.Size == "" {
		db.Size = domain.SizeSmall
	}
	if err := db.Validate(); err != nil {
		return domain.Database{}, err
	}
	if _, err := s.deps.Projects.GetProject(ctx, db.ProjectID); errors.Is(err, domain.ErrNotFound) {
		return domain.Database{}, domain.InvalidField("project_id", fmt.Sprintf("no Project has ID %s", db.ProjectID))
	} else if err != nil {
		return domain.Database{}, err
	}
	id, err := s.deps.Nodes.SelectAppNode(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, err
	}
	db.ID, db.CreatedAt, db.State = domain.NewID(), s.deps.Now().UTC(), domain.DatabaseStarting
	db.NodeID = id
	db.DailyBackups, db.KeepBackups = hasBackups(db), domain.DefaultKeepBackups
	if engineOf(db.Engine).rootPassword {
		db.RootPassword = generatePassword()
	}
	return db, nil
}

func (s *DatabaseService) prepareDatabaseStart(ctx context.Context, rt Runtime, db domain.Database) error {
	if err := s.fitsNode(ctx, rt, db.Size); err != nil {
		return err
	}
	return s.deps.Private.Prepare(ctx, db.NodeID, db.ProjectID)
}

// runtimeOf reaches the Database's assigned App Node. An offline Node
// fails at once (ErrNotConnected).
func (s *DatabaseService) runtimeOf(ctx context.Context, db domain.Database) (Runtime, error) {
	d, err := s.dockerOf(ctx, db)
	return d.Runtime, err
}

func (s *DatabaseService) dockerOf(ctx context.Context, db domain.Database) (NodeDocker, error) {
	_, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	return d, err
}

// Recover watches again every Database that was starting when Pantalan
// stopped, and fails the Backups it cut off. Call it once at startup.
func (s *DatabaseService) Recover(ctx context.Context) error {
	if err := s.RecoverRestoreFences(ctx); err != nil {
		return err
	}
	if err := s.recoverBackups(ctx); err != nil {
		return err
	}
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return fmt.Errorf("list databases: %w", err)
	}
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	for _, db := range dbs {
		if db.RestoreFence.Operation != "" {
			continue
		}
		if db.State != domain.DatabaseStarting {
			continue
		}
		// Its App Node's Node agent isn't connected yet.
		node, err := s.deps.Nodes.Get(ctx, db.NodeID)
		if err != nil {
			return err
		}
		release, err := s.deps.Turns.DatabaseWork(node) // no Node refresh runs yet
		if err != nil {
			return err
		}
		if db.FirstStartPending {
			s.launchTemplateDatabase(ctx, db, release)
		} else {
			s.launch(context.WithoutCancel(ctx), db, release, func(ctx context.Context) { s.watch(ctx, db) })
		}
	}
	return nil
}

// Stop stops the Database's container, giving its engine stopTimeout to
// shut down. It stays stopped, also when the Node restarts, until Start.
func (s *DatabaseService) Stop(ctx context.Context, id string) (domain.Database, error) {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return domain.Database{}, err
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, err
	}
	rt, err := s.runtimeOf(ctx, db)
	if err != nil {
		return domain.Database{}, err
	}
	s.halt(id)
	if err := rt.Stop(context.WithoutCancel(ctx), databaseContainerName(id)); err != nil {
		return domain.Database{}, fmt.Errorf("stop the container: %w", err)
	}
	return s.record(ctx, db, domain.DatabaseStopped)
}

// Start starts a Database that is stopped or failed in a new container
// on its volume; one starting or running is left as it is. A Database
// that failed before it ever ran starts from an empty volume, since its
// first start may have left a half-made data directory behind.
func (s *DatabaseService) Start(ctx context.Context, id string) (domain.Database, error) {
	return s.restart(ctx, id, false)
}

// Restart stops the Database, as Stop does, and starts it again in a new
// container on its volume, whatever its state.
func (s *DatabaseService) Restart(ctx context.Context, id string) (domain.Database, error) {
	return s.restart(ctx, id, true)
}

func (s *DatabaseService) restart(ctx context.Context, id string, always bool) (domain.Database, error) {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return domain.Database{}, err
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, err
	}
	if !always && (db.State == domain.DatabaseStarting || db.State == domain.DatabaseRunning) {
		return withActivity(db, s.activity(db.ID)), nil
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, err
	}
	release, err := s.deps.Turns.DatabaseWork(node)
	if err != nil {
		return domain.Database{}, err
	}
	return s.relaunch(ctx, d.Runtime, db, release)
}

var errSizeStarting = fmt.Errorf("%w: the Database is starting; change its Size once it runs or has failed", domain.ErrConflict)

// ChangeSize gives the Database another Size: a new container on its
// volume, with the Size's limits and engine settings. A stopped Database
// stays stopped, and Start gives it the new container; a running or
// failed one starts again as Restart does; one starting is refused.
// Shrinking isn't checked against what it uses.
func (s *DatabaseService) ChangeSize(ctx context.Context, id string, size domain.Size) (domain.Database, error) {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return domain.Database{}, err
	}
	if err := domain.CheckSize(size); err != nil {
		return domain.Database{}, err
	}
	if err := s.refuseBusy(id); err != nil {
		return domain.Database{}, err
	}
	if db.State == domain.DatabaseStarting {
		return domain.Database{}, errSizeStarting
	}
	if size == db.Size {
		return db, nil
	}
	node, d, err := s.deps.AppNodes.Docker(ctx, db.NodeID)
	if err != nil {
		return domain.Database{}, err
	}
	if db.State == domain.DatabaseStopped {
		return s.setSize(ctx, d.Runtime, db, size)
	}
	release, err := s.deps.Turns.DatabaseWork(node)
	if err != nil {
		return domain.Database{}, err
	}
	if db, err = s.setSize(ctx, d.Runtime, db, size); err != nil {
		release()
		return domain.Database{}, err
	}
	return s.relaunch(ctx, d.Runtime, db, release)
}

// setSize stores size, which rt's Node must fit, as db's and returns db
// so; its container keeps the Size it was made with.
func (s *DatabaseService) setSize(ctx context.Context, rt Runtime, db domain.Database, size domain.Size) (domain.Database, error) {
	if err := s.fitsNode(ctx, rt, size); err != nil {
		return domain.Database{}, err
	}
	if err := s.deps.Databases.SetDatabaseSize(ctx, db.ID, size); err != nil {
		return domain.Database{}, err
	}
	// The out-of-memory notice suggests another Size: this is it.
	if err := s.deps.Databases.SetDatabaseOutOfMemory(ctx, db.ID, nil); err != nil {
		return domain.Database{}, err
	}
	db.Size, db.OutOfMemoryAt = size, nil
	return db, nil
}

// fitsNode refuses a Size whose CPUs or memory exceed those of rt's Node.
func (s *DatabaseService) fitsNode(ctx context.Context, rt Runtime, size domain.Size) error {
	cpus, memory, err := rt.NodeTotals(ctx)
	if err != nil {
		return fmt.Errorf("read the Node's totals: %w", err)
	}
	if limits := domain.DatabaseSizes[size]; limits.CPUs > float64(cpus) || limits.Memory > memory {
		return domain.InvalidField("size", fmt.Sprintf("size %s needs more than the Node has: %d CPUs and %d MB of memory", size, cpus, memory>>20))
	}
	return nil
}

// relaunch ends db's start, if any, records it as starting and starts it
// in a new container on rt in the background; release is called once that
// start has ended, or at once on an error. s.runs.mu must be held.
func (s *DatabaseService) relaunch(ctx context.Context, rt Runtime, db domain.Database, release func()) (domain.Database, error) {
	s.halt(db.ID)
	wipe := db.State == domain.DatabaseFailed && !db.Ran
	db, err := s.record(ctx, db, domain.DatabaseStarting)
	if err != nil {
		release()
		return domain.Database{}, err
	}
	s.launch(context.WithoutCancel(ctx), db, release, func(ctx context.Context) { s.replace(ctx, rt, db, wipe) })
	return db, nil
}

// Delete removes the Database's container, its volume, if it has one,
// and so its data, its Backups, and then the Database.
func (s *DatabaseService) Delete(ctx context.Context, id string) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return err
	}
	if err := s.refuseBusy(id); err != nil {
		return err
	}
	rt, err := s.runtimeOf(ctx, db)
	if err != nil {
		return err
	}
	s.halt(id)
	ctx = context.WithoutCancel(ctx)
	if err := rt.RemoveLabelled(ctx, domain.DatabaseLabel, id); err != nil {
		return fmt.Errorf("remove the container: %w", err)
	}
	if err := rt.RemoveVolume(ctx, databaseContainerName(id)); err != nil {
		return fmt.Errorf("remove the volume: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(s.deps.BackupDir, id)); err != nil {
		return fmt.Errorf("remove the backups: %w", err)
	}
	if err := s.deps.Databases.DeleteDatabase(ctx, id); err != nil {
		return err
	}
	s.deps.AdminTools.Changed(ctx, db.ProjectID, db.Engine)
	return nil
}

// launch runs run in the background as db's start, until it ends or an
// action halts it, then calls release, which gives back the start's turn
// on its App Node. s.runs.mu must be held.
func (s *DatabaseService) launch(ctx context.Context, db domain.Database, release func(), run func(context.Context)) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.runs.m[db.ID] = databaseRun{cancel: cancel, done: done}
	go func() {
		defer close(done)
		defer release()
		defer cancel()
		run(ctx)
	}()
}

// halt ends the Database's start in the background, if any, and waits
// for it, so it records no state after this. s.runs.mu must be held.
func (s *DatabaseService) halt(id string) {
	if run, ok := s.runs.m[id]; ok {
		run.cancel()
		<-run.done
		delete(s.runs.m, id)
	}
}

// record stores db's new state, clearing any error, and returns db so.
func (s *DatabaseService) record(ctx context.Context, db domain.Database, state domain.DatabaseState) (domain.Database, error) {
	if err := s.deps.Databases.SetDatabaseState(ctx, db.ID, state, ""); err != nil {
		return domain.Database{}, err
	}
	db.State, db.Error = state, ""
	return db, nil
}

// replace stops and removes db's container on rt, empties its volume if
// wipe, and starts it in a new container.
func (s *DatabaseService) replace(ctx context.Context, rt Runtime, db domain.Database, wipe bool) {
	name := databaseContainerName(db.ID)
	err := rt.Stop(ctx, name)
	if err == nil {
		err = rt.RemoveLabelled(ctx, domain.DatabaseLabel, db.ID)
	}
	if err == nil && wipe {
		err = rt.RemoveVolume(ctx, name)
	}
	if err != nil {
		s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("replace the container: %v", err))
		return
	}
	s.start(ctx, rt, db)
}

// outOfMemoryRetry is how long the watch of out-of-memory kills waits
// to follow them again after it couldn't.
const outOfMemoryRetry = 10 * time.Second

// WatchOutOfMemory records each out-of-memory kill in a Database's
// container, which Docker then restarts, as its notice, until ctx ends.
// shortcut: a kill while Pantalan isn't watching (it is down, or Docker's event stream broke) is missed; replay docker events --since if that bites.
func (s *DatabaseService) WatchOutOfMemory(ctx context.Context) {
	s.WatchOutOfMemoryOn(ctx, s.deps.Runtime)
}

// WatchOutOfMemoryOn is WatchOutOfMemory on an App Node's Runtime rt.
func (s *DatabaseService) WatchOutOfMemoryOn(ctx context.Context, rt Runtime) {
	watchOutOfMemory(ctx, rt, s.deps.Log, s.deps.After, domain.DatabaseLabel, s.deps.Databases.SetDatabaseOutOfMemory, func(id string) {
		if db, err := s.deps.Databases.GetDatabase(ctx, id); err == nil {
			s.notify(domain.NotificationOutOfMemory, db, "was killed for running out of memory")
		}
	})
}

// watchOutOfMemory follows the out-of-memory kills of the containers
// labelled label until ctx ends, following again after outOfMemoryRetry
// when Docker's event stream breaks. Each kill is recorded on the thing
// whose ID is the container's label value, which is then notified of; a
// kill of one deleted since is skipped.
func watchOutOfMemory(ctx context.Context, rt Runtime, log *slog.Logger, after func(time.Duration) <-chan time.Time, label string, record func(ctx context.Context, id string, at *time.Time) error, notify func(id string)) {
	for {
		err := rt.OutOfMemoryKills(ctx, label, func(id string, at time.Time) {
			if err := record(ctx, id, &at); err != nil {
				if !errors.Is(err, domain.ErrNotFound) {
					log.Error("record an out-of-memory kill", label, id, "err", err)
				}
				return
			}
			notify(id)
		})
		if ctx.Err() != nil {
			return
		}
		log.Warn("follow out-of-memory kills", "label", label, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-after(outOfMemoryRetry):
		}
	}
}

// DismissOutOfMemory clears the Database's out-of-memory notice.
func (s *DatabaseService) DismissOutOfMemory(ctx context.Context, id string) error {
	return s.deps.Databases.SetDatabaseOutOfMemory(ctx, id, nil)
}

// StorageUsed returns how many bytes the Database's volume holds; 0 when
// it has none.
func (s *DatabaseService) StorageUsed(ctx context.Context, id string) (int64, error) {
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return 0, err
	}
	rt, err := s.runtimeOf(ctx, db)
	if err != nil {
		return 0, err
	}
	return rt.VolumeSize(ctx, databaseContainerName(id))
}

// ErrDatabaseNotRunning is a conflict: the Database is stopped or
// failed. It ends a Database Log, as its container writes no more.
var ErrDatabaseNotRunning = fmt.Errorf("%w: the Database isn't running", domain.ErrConflict)

// FollowLog sends the Database Log of the Database with ID id to send:
// its current container's last AppLogTail lines (or, given since, what
// it wrote after then), then each line as it writes it. While the
// Database is starting or running, a container that stops (Docker
// restarting it, or a Restart replacing it) is followed again.
//
// It returns domain.ErrNotFound when there is no such Database (or no
// longer), ErrDatabaseNotRunning once the Database is stopped or failed
// and everything its container wrote is sent, ctx's error when ctx ends,
// or send's error.
func (s *DatabaseService) FollowLog(ctx context.Context, id string, since time.Time, send func(LogLine) error) error {
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return err
	}
	node, err := s.dockerOf(ctx, db)
	if err != nil {
		return err
	}
	start := LogStart{Tail: AppLogTail, Since: since}
	for {
		// Following from a time starts with the line sent last: skip it.
		sent := start.Since
		err := node.Containers.FollowLogs(ctx, databaseContainerName(id), start, func(l LogLine) error {
			if !sent.IsZero() && !l.Time.After(sent) {
				return nil
			}
			sent = time.Time{}
			if err := send(l); err != nil {
				return err
			}
			start = LogStart{Since: l.Time}
			return nil
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		// An action stopping or replacing the container records its
		// state before it lets go of the lock: wait for that.
		s.runs.mu.Lock()
		db, err := s.deps.Databases.GetDatabase(ctx, id)
		s.runs.mu.Unlock()
		switch {
		case err != nil:
			return err
		case db.State != domain.DatabaseStarting && db.State != domain.DatabaseRunning:
			return ErrDatabaseNotRunning
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.deps.After(appLogRestartWait):
		}
	}
}

// Get and List read the activity before the store: a restore records
// how it ended before it lets go, so a Database seen with no activity
// shows that end, and one restoring no error yet.
func (s *DatabaseService) Get(ctx context.Context, id string) (domain.Database, error) {
	activity := s.activity(id)
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	return withActivity(db, activity), err
}

func (s *DatabaseService) List(ctx context.Context) ([]domain.Database, error) {
	s.runs.actMu.Lock()
	activity := maps.Clone(s.runs.activity)
	s.runs.actMu.Unlock()
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	for i := range dbs {
		dbs[i] = withActivity(dbs[i], activity[dbs[i].ID])
	}
	return dbs, err
}

// withActivity is db with what Pantalan is doing to it, activity; while
// it restores, the error recorded in case Pantalan stops isn't shown.
func withActivity(db domain.Database, activity domain.DatabaseActivity) domain.Database {
	db.Activity = activity
	if activity == domain.DatabaseRestoring {
		db.RestoreError = ""
	} else if db.RestoreFence.Operation != "" {
		db.Activity = domain.DatabaseRestoring
	}
	return db
}

// CapacityOnNode totals limits and sizes assigned to the given App Node.
func (s *DatabaseService) CapacityOnNode(ctx context.Context, id string) (domain.NodeCapacity, error) {
	var c domain.NodeCapacity
	node, d, err := s.deps.AppNodes.Docker(ctx, id)
	if err != nil {
		return c, err
	}
	if c.CPUs, c.Memory, err = d.Runtime.NodeTotals(ctx); err != nil {
		return c, fmt.Errorf("read the Node's totals: %w", err)
	}
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return c, err
	}
	for _, db := range dbs {
		if cmp.Or(db.NodeID, domain.FirstNodeID) == node.ID {
			c.CommittedMemory += domain.DatabaseSizes[db.Size].Memory
		}
	}
	apps, err := s.deps.Apps.ListApps(ctx)
	if err != nil {
		return c, err
	}
	for _, app := range apps {
		if cmp.Or(app.NodeID, domain.FirstNodeID) == node.ID {
			c.CommittedMemory += memoryLimit(app)
		}
	}
	return c, nil
}

// ConnectionURL is the URL the Project's Apps connect to db with, on the
// engine's usual port; a Redis Database has only its built-in user and no
// database name.
func ConnectionURL(db domain.Database) string {
	e := engineOf(db.Engine)
	url := fmt.Sprintf("%s://%s:%s@%s:%d", e.scheme, cmp.Or(db.Username, e.builtInUser), db.Password, domain.InternalName(db.Name), e.port)
	if db.DatabaseName != "" {
		url += "/" + db.DatabaseName
	}
	return url
}

// The engine settings Pantalan tunes for each Size, so the engine fits
// the Size's memory and accepts its connections. Never shown, never
// editable.
var (
	postgresSettings = map[domain.Size][]string{
		domain.SizeSmall:   {"shared_buffers=40MB", "effective_cache_size=128MB", "max_connections=30", "work_mem=4MB", "maintenance_work_mem=16MB", "autovacuum_work_mem=8MB", "max_parallel_workers_per_gather=0", "max_parallel_maintenance_workers=0"},
		domain.SizeMedium:  {"shared_buffers=80MB", "effective_cache_size=256MB", "max_connections=50", "work_mem=5MB", "maintenance_work_mem=32MB", "autovacuum_work_mem=16MB", "max_parallel_workers_per_gather=0", "max_parallel_maintenance_workers=0"},
		domain.SizeLarge:   {"shared_buffers=256MB", "effective_cache_size=768MB", "max_connections=100", "work_mem=5MB", "maintenance_work_mem=64MB", "autovacuum_work_mem=32MB", "max_parallel_workers_per_gather=0", "max_parallel_maintenance_workers=0"},
		domain.SizeXLarge:  {"shared_buffers=512MB", "effective_cache_size=1536MB", "max_connections=150", "work_mem=6MB", "maintenance_work_mem=128MB", "autovacuum_work_mem=64MB", "max_parallel_workers_per_gather=1", "max_parallel_maintenance_workers=1"},
		domain.Size2XLarge: {"shared_buffers=1GB", "effective_cache_size=3GB", "max_connections=200", "work_mem=10MB", "maintenance_work_mem=256MB", "autovacuum_work_mem=128MB", "max_parallel_workers_per_gather=1", "max_parallel_maintenance_workers=1"},
	}
	// postgresShm is /dev/shm for the Sizes whose parallel workers need
	// more than Docker's 64 MB.
	postgresShm     = map[domain.Size]int64{domain.SizeXLarge: 256 << 20, domain.Size2XLarge: 512 << 20}
	mariadbSettings = map[domain.Size][]string{
		domain.SizeSmall:   {"innodb_buffer_pool_size=64M", "max_connections=30", "aria_pagecache_buffer_size=8M", "key_buffer_size=1M", "innodb_log_buffer_size=4M", "tmp_memory_table_size=4M", "max_heap_table_size=4M", "sort_buffer_size=512K"},
		domain.SizeMedium:  {"innodb_buffer_pool_size=160M", "max_connections=50", "aria_pagecache_buffer_size=16M", "key_buffer_size=1M", "innodb_log_buffer_size=8M", "tmp_memory_table_size=8M", "max_heap_table_size=8M", "sort_buffer_size=1M"},
		domain.SizeLarge:   {"innodb_buffer_pool_size=384M", "max_connections=100", "aria_pagecache_buffer_size=32M", "key_buffer_size=8M", "innodb_log_buffer_size=16M", "tmp_memory_table_size=8M", "max_heap_table_size=8M", "sort_buffer_size=1M"},
		domain.SizeXLarge:  {"innodb_buffer_pool_size=896M", "max_connections=150", "aria_pagecache_buffer_size=64M", "key_buffer_size=16M", "innodb_log_buffer_size=16M", "tmp_memory_table_size=8M", "max_heap_table_size=8M", "sort_buffer_size=1M"},
		domain.Size2XLarge: {"innodb_buffer_pool_size=2048M", "max_connections=200", "aria_pagecache_buffer_size=128M", "key_buffer_size=16M", "innodb_log_buffer_size=16M", "tmp_memory_table_size=8M", "max_heap_table_size=8M", "sort_buffer_size=1M"},
	}
)

// DatabaseContainer is how db runs: the official image, unmodified, on
// a named volume, on its Project's network and its Databases network at
// its Internal name, with no port published, limited to its Size's CPU
// and memory and with its engine tuned for the Size by command-line
// flags.
func DatabaseContainer(db domain.Database) ContainerSpec {
	limits := domain.DatabaseSizes[db.Size]
	spec := ContainerSpec{
		Name:        databaseContainerName(db.ID),
		Labels:      map[string]string{domain.DatabaseLabel: db.ID},
		Network:     networkName(db.ProjectID),
		AlsoNetwork: databasesNetworkName(db.ProjectID),
		Alias:       domain.InternalName(db.Name),
		StopTimeout: stopTimeout,
		CPUs:        limits.CPUs,
		Memory:      limits.Memory,
	}
	engineOf(db.Engine).container(db, &spec)
	return spec
}

// DatabaseHealthCheck is the command that exits 0 inside db's container
// once the engine accepts connections.
func DatabaseHealthCheck(db domain.Database) []string { return engineOf(db.Engine).healthCheck(db) }

// databaseContainerName names a Database's container and its volume.
func databaseContainerName(id string) string { return domain.DatabaseContainerPrefix + id }

func ensureDatabaseNetworks(ctx context.Context, rt Runtime, project string) error {
	for _, network := range []string{networkName(project), databasesNetworkName(project)} {
		if err := rt.EnsureNetwork(ctx, network, map[string]string{domain.ProjectLabel: project}); err != nil {
			return fmt.Errorf("create the Project's network: %w", err)
		}
	}
	return nil
}

func (s *DatabaseService) start(ctx context.Context, rt Runtime, db domain.Database) {
	if err := ensureDatabaseNetworks(ctx, rt, db.ProjectID); err != nil {
		s.setState(ctx, db, domain.DatabaseFailed, err.Error())
		return
	}
	if _, err := rt.Start(ctx, DatabaseContainer(db)); err != nil {
		s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("start the container: %v", err))
		return
	}
	s.watch(ctx, db)
}

// watch runs db's health check until it passes, then records db as
// running. It records db as failed, with its last Database Log lines,
// once its container has stopped or the check hasn't passed in
// startTimeout. Its App Node's Node agent not connected, as just after
// Pantalan restarts, fails it only once startTimeout has passed.
func (s *DatabaseService) watch(ctx context.Context, db domain.Database) {
	name := databaseContainerName(db.ID)
	deadline := s.deps.Now().Add(startTimeout)
	for {
		rt, err := s.runtimeOf(ctx, db)
		if err == nil {
			if code, _, err := rt.Exec(ctx, name, DatabaseHealthCheck(db)); err == nil && code == 0 {
				s.setState(ctx, db, domain.DatabaseRunning, "")
				return
			}
		}
		var running bool
		if err == nil {
			running, err = rt.Running(ctx, name)
		}
		var reason string
		switch {
		case errors.Is(err, ErrNotConnected) && s.deps.Now().Before(deadline):
			// Its Node agent may yet connect, as it does after Pantalan restarts.
		case err != nil:
			reason = fmt.Sprintf("check the container: %v", err)
		case !running:
			reason = "the container stopped while starting"
		case !s.deps.Now().Before(deadline):
			reason = fmt.Sprintf("the health check didn't pass within %s", startTimeout)
		}
		if reason != "" {
			if rt != nil {
				if logs, err := rt.Logs(ctx, name, failedLogTail); err == nil && logs != "" {
					reason += "; its last lines:\n" + logs
				}
			}
			s.setState(ctx, db, domain.DatabaseFailed, reason)
			return
		}
		select {
		case <-s.deps.After(healthPoll):
		case <-ctx.Done():
			return
		}
	}
}

// setState records what a start in the background found, unless an
// action has halted it.
func (s *DatabaseService) setState(ctx context.Context, db domain.Database, state domain.DatabaseState, reason string) {
	if ctx.Err() != nil {
		return
	}
	// A Docker error can include the command and a Database Log can echo credentials.
	for _, secret := range []string{db.RootPassword, db.Password} {
		if secret != "" {
			reason = strings.ReplaceAll(reason, secret, "[redacted]")
		}
	}
	if err := s.deps.Databases.SetDatabaseState(ctx, db.ID, state, reason); err != nil {
		s.deps.Log.Error("record database state", "database", db.ID, "state", state, "err", err)
		return
	}
	s.deps.Log.Info("database "+string(state), "database", db.ID, "reason", reason)
}
