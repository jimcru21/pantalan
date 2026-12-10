package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// PgAdminImage is the pgAdmin every Project's PostgreSQL Databases are
// browsed with: fixed by each Pantalan release, pulled on first use.
const PgAdminImage = "dpage/pgadmin4:9.19"

// pgAdminMemory is pgAdmin's own memory limit: it idles near 230 MiB.
const pgAdminMemory = 512 << 20

type AdminToolDeps struct {
	Databases DatabaseRepository
	Runtime   Runtime
	Log       *slog.Logger
}

// AdminToolService runs each Project's pgAdmin: one for all its
// PostgreSQL Databases, logged in to each as its own user, on the
// Project's Databases network (which no App joins), its port published
// on the Node's loopback for the Dashboard's second port to proxy to.
type AdminToolService struct {
	deps  AdminToolDeps
	mu    sync.Mutex
	tools map[string]*adminTool // by Project ID
}

// adminTool is what Pantalan knows of a Project's pgAdmin: where it
// answers, or that it is being started, or why its start failed.
type adminTool struct {
	upstream string
	starting bool
	err      error
}

func NewAdminToolService(deps AdminToolDeps) *AdminToolService {
	return &AdminToolService{deps: deps, tools: map[string]*adminTool{}}
}

// PgAdmin returns the address the Project's pgAdmin answers on, starting
// it in the background (pulling its image may take minutes) when it
// isn't running: then, and until it is, the address is "". It returns
// domain.ErrNotFound when the Project has no PostgreSQL Database, and
// once why the last start failed, the next call trying again.
func (s *AdminToolService) PgAdmin(ctx context.Context, projectID string) (string, error) {
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return "", err
	}
	var postgres []domain.Database
	for _, db := range dbs {
		if db.ProjectID == projectID && db.Engine == domain.EnginePostgreSQL {
			postgres = append(postgres, db)
		}
	}
	if len(postgres) == 0 {
		return "", fmt.Errorf("%w: the Project has no PostgreSQL Database", domain.ErrNotFound)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tools[projectID]
	if t == nil {
		t = &adminTool{}
		s.tools[projectID] = t
	}
	switch {
	case t.upstream != "":
		return t.upstream, nil
	case t.starting:
		return "", nil
	case t.err != nil:
		err, t.err = t.err, nil
		return "", err
	}
	name := pgAdminContainerName(projectID)
	running, err := s.deps.Runtime.Running(ctx, name)
	if ctx.Err() != nil {
		// The browser gave up on the request: that says nothing about pgAdmin.
		return "", ctx.Err()
	}
	if err == nil && running {
		if t.upstream, err = s.deps.Runtime.Upstream(ctx, name, pgAdminPort); err != nil {
			return "", err
		}
		return t.upstream, nil
	}
	t.starting = true
	go s.start(context.WithoutCancel(ctx), projectID, postgres, t)
	return "", nil
}

// Forget drops where the Project's pgAdmin answers, once it didn't: Docker
// may have restarted it on another port. The next PgAdmin asks again.
func (s *AdminToolService) Forget(projectID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tools[projectID]; t != nil {
		t.upstream = ""
	}
}

// start replaces whatever is left of the Project's pgAdmin with a new
// one listing dbs.
func (s *AdminToolService) start(ctx context.Context, projectID string, dbs []domain.Database, t *adminTool) {
	err := s.deps.Runtime.RemoveLabelled(ctx, domain.PgAdminLabel, projectID)
	if err == nil {
		err = s.deps.Runtime.EnsureNetwork(ctx, databasesNetworkName(projectID), map[string]string{domain.ProjectLabel: projectID})
	}
	var c Container
	if err == nil {
		c, err = s.deps.Runtime.Start(ctx, PgAdminContainer(projectID, dbs))
	}
	if err != nil {
		s.deps.Log.Error("start pgAdmin", "project", projectID, "err", err)
		err = fmt.Errorf("pgAdmin didn't start: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.starting, t.upstream, t.err = false, c.Upstream, err
}

// PgAdminPath is where the Project's pgAdmin is served on the
// Dashboard's second port; pgAdmin itself serves under it.
func PgAdminPath(projectID string) string { return "/pgadmin/" + projectID + "/" }

const pgAdminPort = 80

// pgAdminStart writes the server list and the passwords pgAdmin's
// entrypoint loads at its first start from the environment into files,
// then runs that entrypoint.
const pgAdminStart = `printf '%s' "$PANTALAN_SERVERS" > /tmp/servers.json && printf '%s\n' "$PANTALAN_PGPASS" > /tmp/pgpass && unset PANTALAN_SERVERS PANTALAN_PGPASS && exec /entrypoint.sh`

// PgAdminContainer is how the Project's pgAdmin runs: in desktop mode,
// so with no login and no master password, listing dbs, each reached at
// its Internal name as its own user with the password from a pgpass file.
func PgAdminContainer(projectID string, dbs []domain.Database) ContainerSpec {
	type server struct {
		Name, Group, Host, MaintenanceDB, Username string
		Port                                       int
		ConnectionParameters                       map[string]string
	}
	servers := map[string]server{}
	var pgpass []string
	for i, db := range dbs {
		host := domain.InternalName(db.Name)
		servers[strconv.Itoa(i+1)] = server{Name: db.Name, Group: "Servers", Host: host, Port: 5432, MaintenanceDB: db.DatabaseName, Username: db.Username,
			ConnectionParameters: map[string]string{"sslmode": "prefer", "passfile": "/var/lib/pgadmin/.pgpass"}}
		pgpass = append(pgpass, fmt.Sprintf("%s:5432:*:%s:%s", host, db.Username, db.Password))
	}
	list, _ := json.Marshal(map[string]any{"Servers": servers})
	return ContainerSpec{
		Name:       pgAdminContainerName(projectID),
		Image:      PgAdminImage,
		Port:       pgAdminPort,
		Labels:     map[string]string{domain.PgAdminLabel: projectID},
		Network:    databasesNetworkName(projectID),
		Alias:      "pgadmin",
		Memory:     pgAdminMemory,
		Entrypoint: "/bin/sh",
		Args:       []string{"-c", pgAdminStart},
		Env: map[string]string{
			"PANTALAN_SERVERS": string(list),
			"PANTALAN_PGPASS":  strings.Join(pgpass, "\n"),
			// Required by the entrypoint, never used in desktop mode.
			"PGADMIN_DEFAULT_EMAIL":                   "pgadmin@example.com",
			"PGADMIN_DEFAULT_PASSWORD":                rand.Text(),
			"PGADMIN_CONFIG_SERVER_MODE":              "False",
			"PGADMIN_CONFIG_MASTER_PASSWORD_REQUIRED": "False",
			"PGADMIN_CONFIG_UPGRADE_CHECK_ENABLED":    "False",
			"PGADMIN_DISABLE_POSTFIX":                 "1",
			"PGADMIN_SERVER_JSON_FILE":                "/tmp/servers.json",
			"PGPASS_FILE":                             "/tmp/pgpass",
			"SCRIPT_NAME":                             strings.TrimSuffix(PgAdminPath(projectID), "/"),
		},
	}
}

func pgAdminContainerName(projectID string) string { return "pantalan-pgadmin-" + projectID }

// databasesNetworkName is the Docker network a Project's Databases and
// admin tools share, and no App joins: the admin tools ask for no
// password, so only the Dashboard's proxy may reach them.
func databasesNetworkName(projectID string) string { return networkName(projectID) + "-databases" }
