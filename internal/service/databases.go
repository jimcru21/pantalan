package service

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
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
)

type DatabaseDeps struct {
	Databases DatabaseRepository
	Runtime   Runtime
	Log       *slog.Logger
	// Now and After are the clock a start is watched by; nil means
	// time.Now and time.After.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
}

// DatabaseService creates Databases and runs them. Pantalan reaches a
// Database only through the runtime (ADR 0008): its health check runs
// inside its container, and it publishes no port.
type DatabaseService struct{ deps DatabaseDeps }

func NewDatabaseService(deps DatabaseDeps) *DatabaseService {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.After == nil {
		deps.After = time.After
	}
	return &DatabaseService{deps: deps}
}

// Create stores the Database as starting and returns it; its container
// starts in the background (pulling the image may take minutes), and its
// state goes on to running, or failed with why.
func (s *DatabaseService) Create(ctx context.Context, db domain.Database) (domain.Database, error) {
	if db.Size == "" {
		db.Size = domain.SizeSmall
	}
	if err := db.Validate(); err != nil {
		return domain.Database{}, err
	}
	db.ID, db.CreatedAt, db.State = domain.NewID(), s.deps.Now().UTC(), domain.DatabaseStarting
	if err := s.deps.Databases.CreateDatabase(ctx, db); err != nil {
		return domain.Database{}, fmt.Errorf("create database: %w", err)
	}
	go s.start(context.WithoutCancel(ctx), db)
	return db, nil
}

// Recover watches again every Database that was starting when Pantalan
// stopped. Call it once at startup.
func (s *DatabaseService) Recover(ctx context.Context) error {
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return fmt.Errorf("list databases: %w", err)
	}
	for _, db := range dbs {
		if db.State == domain.DatabaseStarting {
			go s.watch(context.WithoutCancel(ctx), db)
		}
	}
	return nil
}

func (s *DatabaseService) Get(ctx context.Context, id string) (domain.Database, error) {
	return s.deps.Databases.GetDatabase(ctx, id)
}

func (s *DatabaseService) List(ctx context.Context) ([]domain.Database, error) {
	return s.deps.Databases.ListDatabases(ctx)
}

// ConnectionURL is the URL the Project's Apps connect to db with.
func ConnectionURL(db domain.Database) string {
	return fmt.Sprintf("postgresql://%s:%s@%s:%d/%s", db.Username, db.Password, domain.InternalName(db.Name), postgresPort, db.DatabaseName)
}

const postgresPort = 5432

// DatabaseContainer is how db runs: the official image, unmodified, on
// a named volume, on its Project's network at its Internal name, with no
// port published.
func DatabaseContainer(db domain.Database) ContainerSpec {
	// From 18 the image keeps its data under a version's folder of
	// /var/lib/postgresql; before, a mount there loses the data on a new
	// container.
	mount := "/var/lib/postgresql/data"
	if major, _ := strconv.Atoi(db.Version); major >= 18 {
		mount = "/var/lib/postgresql"
	}
	return ContainerSpec{
		Name:    databaseContainerName(db.ID),
		Image:   "postgres:" + db.Version,
		Env:     map[string]string{"POSTGRES_USER": db.Username, "POSTGRES_PASSWORD": db.Password, "POSTGRES_DB": db.DatabaseName},
		Labels:  map[string]string{domain.DatabaseLabel: db.ID},
		Network: networkName(db.ProjectID),
		Alias:   domain.InternalName(db.Name),
		Mounts:  []Mount{{Volume: databaseContainerName(db.ID), Path: mount}},
	}
}

// DatabaseHealthCheck is the command that exits 0 inside db's container
// once the engine accepts connections. Over TCP, not the socket: during
// the first start a temporary server answers on the socket only.
func DatabaseHealthCheck(db domain.Database) []string {
	return []string{"pg_isready", "-h", "127.0.0.1", "-U", db.Username, "-d", db.DatabaseName}
}

// databaseContainerName names a Database's container and its volume.
func databaseContainerName(id string) string { return "pantalan-db-" + id }

func (s *DatabaseService) start(ctx context.Context, db domain.Database) {
	if err := s.deps.Runtime.EnsureNetwork(ctx, networkName(db.ProjectID), map[string]string{domain.ProjectLabel: db.ProjectID}); err != nil {
		s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("create the Project's network: %v", err))
		return
	}
	if _, err := s.deps.Runtime.Start(ctx, DatabaseContainer(db)); err != nil {
		s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("start the container: %v", err))
		return
	}
	s.watch(ctx, db)
}

// watch runs db's health check until it passes, then records db as
// running. It records db as failed, with its last Database Log lines,
// once its container has stopped or the check hasn't passed in
// startTimeout.
func (s *DatabaseService) watch(ctx context.Context, db domain.Database) {
	name := databaseContainerName(db.ID)
	deadline := s.deps.Now().Add(startTimeout)
	for {
		if code, _, err := s.deps.Runtime.Exec(ctx, name, DatabaseHealthCheck(db)); err == nil && code == 0 {
			s.setState(ctx, db, domain.DatabaseRunning, "")
			return
		}
		running, err := s.deps.Runtime.Running(ctx, name)
		var reason string
		switch {
		case err != nil:
			reason = fmt.Sprintf("check the container: %v", err)
		case !running:
			reason = "the container stopped while starting"
		case !s.deps.Now().Before(deadline):
			reason = fmt.Sprintf("the health check didn't pass within %s", startTimeout)
		}
		if reason != "" {
			if logs, err := s.deps.Runtime.Logs(ctx, name, failedLogTail); err == nil && logs != "" {
				reason += "; its last lines:\n" + logs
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

func (s *DatabaseService) setState(ctx context.Context, db domain.Database, state domain.DatabaseState, reason string) {
	if err := s.deps.Databases.SetDatabaseState(ctx, db.ID, state, reason); err != nil {
		s.deps.Log.Error("record database state", "database", db.ID, "state", state, "err", err)
		return
	}
	s.deps.Log.Info("database "+string(state), "database", db.ID, "reason", reason)
}
