package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The admin tools every Project's Databases are browsed with, one per
// engine: fixed by each Pantalan release, pulled on first use.
const (
	PgAdminImage    = "dpage/pgadmin4:9.19"
	PhpMyAdminImage = "phpmyadmin:5.2.3"
)

const (
	// Each tool's own memory limit: pgAdmin idles near 230 MiB,
	// phpMyAdmin near 39 MiB.
	pgAdminMemory    = 512 << 20
	phpMyAdminMemory = 256 << 20
	// adminToolIdle is how long a tool runs without a request before it
	// is stopped.
	adminToolIdle = 30 * time.Minute
	adminToolPort = 80
)

type AdminToolDeps struct {
	Databases DatabaseRepository
	// Projects give phpMyAdmin its Project's Upload limit.
	Projects ProjectRepository
	AppNodes *AppNodes
	// Relays connects the Dashboard Node's isolated Databases bridge to
	// remote Databases through their Node agents.
	Relays func(context.Context, domain.Engine, string, []PrivateRelay) error
	Log    *slog.Logger
	// Now is the clock a tool's idle time is measured by; nil means
	// time.Now.
	Now func() time.Time
}

// AdminToolService runs each Project's admin tools: one pgAdmin for all
// its PostgreSQL Databases and one phpMyAdmin for all its MariaDB ones,
// each logged in to every Database as its own user, on the Project's
// Databases network (which no App joins) on the Dashboard Node, regardless
// of Database placement. A tool's HTTP port is published
// on loopback only, for the Dashboard's second port to proxy to.
//
// A tool is created on the first Open, stopped after adminToolIdle
// without a request (RunIdleStop) and started again on the next Open,
// and removed whenever a Database of its engine in the Project is
// created, deleted or given a new password (Changed): the next Open
// creates it afresh.
type AdminToolService struct {
	deps  AdminToolDeps
	mu    sync.Mutex
	tools map[toolKey]*adminTool
}

type toolKey struct {
	project string
	engine  domain.Engine
}

// adminTool is what Pantalan knows of a Project's tool: where it
// answers, or that it is being started, or why its start failed.
type adminTool struct {
	prepared bool // relays were prepared by this process
	upstream string
	starting bool
	err      error
	// stale: a Database changed while it was starting, or removing it
	// failed; it lists Databases as they were.
	stale bool
	used  time.Time // its last request
}

// adminToolKind is one engine's admin tool.
type adminToolKind struct {
	name, engineName, segment, label string
	container                        func(p domain.Project, dbs []domain.Database) ContainerSpec
}

// adminToolOf is engine's admin tool, zero for one without (HasAdminTool).
func adminToolOf(engine domain.Engine) adminToolKind {
	switch engine {
	case domain.EnginePostgreSQL:
		return adminToolKind{"pgAdmin", "PostgreSQL", "pgadmin", domain.PgAdminLabel, PgAdminContainer}
	case domain.EngineMariaDB:
		return adminToolKind{"phpMyAdmin", "MariaDB", "phpmyadmin", domain.PhpMyAdminLabel, PhpMyAdminContainer}
	}
	return adminToolKind{}
}

// HasAdminTool reports whether engine's Databases have an admin tool.
func HasAdminTool(engine domain.Engine) bool { return adminToolOf(engine).name != "" }

func (k adminToolKind) containerName(projectID string) string {
	return "pantalan-" + k.segment + "-" + projectID
}

func NewAdminToolService(deps AdminToolDeps) *AdminToolService {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &AdminToolService{deps: deps, tools: map[toolKey]*adminTool{}}
}

// ErrToolStarting is Open's answer while the tool starts.
var ErrToolStarting = errors.New("the admin tool is starting")

// Open returns how to connect to the Project's admin tool for engine,
// starting it in the background (pulling its image may take
// minutes) when it isn't running: then, and until it is, it returns
// ErrToolStarting. It returns domain.ErrNotFound when the Project has no
// Database of that engine, and once why the last start failed, the next
// call trying again. Every call counts as a request to the tool.
func (s *AdminToolService) Open(ctx context.Context, projectID string, engine domain.Engine) (AdminToolDial, error) {
	kind := adminToolOf(engine)
	// Under the lock, so a Changed can't slip between the list and the start.
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return nil, err
	}
	var dbs []domain.Database
	for _, db := range all {
		if db.ProjectID == projectID && db.Engine == engine {
			dbs = append(dbs, db)
		}
	}
	if len(dbs) == 0 {
		return nil, fmt.Errorf("%w: the Project has no %s Database", domain.ErrNotFound, kind.engineName)
	}

	key := toolKey{projectID, engine}
	t := s.tools[key]
	if t == nil {
		t = &adminTool{}
		s.tools[key] = t
	}
	t.used = s.deps.Now()
	switch {
	case t.upstream != "":
		return s.dial(t), nil
	case t.starting:
		return nil, ErrToolStarting
	case t.err != nil:
		err, t.err = t.err, nil
		return nil, err
	}
	_, d, err := s.deps.AppNodes.Docker(ctx, domain.FirstNodeID)
	if err != nil {
		return nil, err
	}
	rt := d.Runtime
	// A tool adopted after a restart may need its relays replaced.
	prepare := !t.prepared && s.deps.Relays != nil
	p, err := s.deps.Projects.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	name := kind.containerName(projectID)
	running, err := rt.Running(ctx, name)
	if ctx.Err() != nil {
		// The browser gave up on the request: that says nothing about the tool.
		return nil, ctx.Err()
	}
	if err == nil && running && !t.stale && !prepare {
		if t.upstream, err = rt.Upstream(ctx, name, adminToolPort); err != nil {
			return nil, err
		}
		return s.dial(t), nil
	}
	// It exists but is stopped (idle): start it again as it was.
	resume := err == nil && !t.stale
	t.starting, t.stale = true, false
	go s.start(context.WithoutCancel(ctx), rt, key, p, dbs, t, resume)
	return nil, ErrToolStarting
}

// DialDatabase serves only the Dashboard Node's admin relay socket, never the
// Node-agent or App relay endpoint. It takes no destination address from callers.
func (s *AdminToolService) DialDatabase(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error) {
	db, err := s.deps.Databases.GetDatabase(ctx, endpoint)
	if err != nil || db.ProjectID != project || !HasAdminTool(db.Engine) ||
		db.State != domain.DatabaseRunning || domain.IsFirstNode(db.NodeID) || engineOf(db.Engine).port != port {
		return nil, domain.ErrNotFound
	}
	return s.deps.AppNodes.streamProject(ctx, project, db.NodeID, databaseContainerName(db.ID), port)
}

func (s *AdminToolService) syncRelays(ctx context.Context, key toolKey, dbs []domain.Database) error {
	if s.deps.Relays == nil {
		return nil
	}
	var want []PrivateRelay
	for _, db := range dbs {
		if !domain.IsFirstNode(db.NodeID) {
			want = append(want, PrivateRelay{db.ProjectID, db.ID, domain.InternalName(db.Name), engineOf(db.Engine).port, db.State == domain.DatabaseRunning})
		}
	}
	return s.deps.Relays(ctx, key.engine, key.project, want)
}

// AdminToolDial connects to an admin tool, as http.Transport's
// DialContext does; the address it is given is ignored.
type AdminToolDial func(ctx context.Context, network, addr string) (net.Conn, error)

// dial connects to t at its upstream on its App Node's loopback. s.mu
// must be held.
func (s *AdminToolService) dial(t *adminTool) AdminToolDial {
	upstream := t.upstream
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		node, err := s.deps.AppNodes.Reach(domain.FirstNodeID)
		if err != nil {
			return nil, err
		}
		return node.DialLoopback(ctx, upstream)
	}
}

// Forget drops where the Project's tool for engine answers, once it
// didn't: Docker may have restarted it on another port. The next Open
// asks again.
func (s *AdminToolService) Forget(projectID string, engine domain.Engine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tools[toolKey{projectID, engine}]; t != nil {
		t.upstream = ""
	}
}

// Changed removes the Project's tool for engine, as a Database of that
// engine was created, deleted or given a new password: the next Open
// creates one listing the Databases as they are now, and with the
// Project's last such Database the tool is gone. An engine without one
// has nothing to remove.
func (s *AdminToolService) Changed(ctx context.Context, projectID string, engine domain.Engine) {
	if !HasAdminTool(engine) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := toolKey{projectID, engine}
	if t := s.tools[key]; t != nil && t.starting {
		t.stale = true // its start removes it once it ends
		return
	}
	s.remove(context.WithoutCancel(ctx), key)
}

// remove removes the tool's container and forgets it; if Docker won't,
// the next Open replaces it. s.mu must be held.
func (s *AdminToolService) remove(ctx context.Context, key toolKey) {
	kind := adminToolOf(key.engine)
	_, d, err := s.deps.AppNodes.Docker(ctx, domain.FirstNodeID)
	if err == nil {
		err = d.Runtime.RemoveLabelled(ctx, kind.label, key.project)
	}
	if err == nil {
		err = s.syncRelays(ctx, key, nil)
	}
	if err != nil {
		s.deps.Log.Error("remove "+kind.name, "project", key.project, "err", err)
		s.tools[key] = &adminTool{stale: true}
		return
	}
	delete(s.tools, key)
}

func (s *AdminToolService) removeProject(ctx context.Context, project string, rt Runtime) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, engine := range []domain.Engine{domain.EnginePostgreSQL, domain.EngineMariaDB} {
		key := toolKey{project, engine}
		if t := s.tools[key]; t != nil && t.starting {
			return fmt.Errorf("%w: %s is still starting", domain.ErrConflict, AdminToolName(engine))
		}
		if err := s.syncRelays(ctx, key, nil); err != nil {
			return fmt.Errorf("remove the Project's admin endpoints: %w", err)
		}
		delete(s.tools, key)
	}
	return removeProjectTools(ctx, project, rt)
}

func removeProjectTools(ctx context.Context, project string, rt Runtime) error {
	for _, label := range []string{domain.PgAdminLabel, domain.PhpMyAdminLabel} {
		if err := rt.RemoveLabelled(ctx, label, project); err != nil {
			return fmt.Errorf("remove the Project's admin tools: %w", err)
		}
	}
	return nil
}

// RetireRemoteTools removes pre-upgrade admin tools, not their Databases.
func (s *AdminToolService) RetireRemoteTools(ctx context.Context, node string, rt Runtime) {
	projects, err := s.deps.Projects.ListProjects(ctx)
	if err != nil {
		s.deps.Log.Error("list Projects for admin tool cleanup", "err", err)
		return
	}
	for _, p := range projects {
		if err := removeProjectTools(ctx, p.ID, rt); err != nil {
			s.deps.Log.Error("remove old admin tools", "project", p.ID, "node", node, "err", err)
		}
	}
}

// RunIdleStop stops, without removing, every tool that has had no
// request for adminToolIdle, checking on each tick until ctx ends. A
// tool left running from before Pantalan started counts as used at the
// start.
func (s *AdminToolService) RunIdleStop(ctx context.Context, ticks <-chan time.Time) {
	s.adopt(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			s.stopIdle(ctx)
		}
	}
}

// adopt tracks the tool every Project with a Database of its engine may
// have running, as just used, so the idle check stops it in time; one
// that isn't there is stopped as a no-op.
func (s *AdminToolService) adopt(ctx context.Context) {
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		s.deps.Log.Error("list databases for the admin tools", "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, db := range dbs {
		if key := (toolKey{db.ProjectID, db.Engine}); HasAdminTool(db.Engine) && s.tools[key] == nil {
			s.tools[key] = &adminTool{used: s.deps.Now()}
		}
	}
}

// shortcut: stops run one after another under s.mu, so an Open waits for them (seconds each); stop outside the lock if that bites.
func (s *AdminToolService) stopIdle(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, t := range s.tools {
		switch {
		case t.starting || s.deps.Now().Sub(t.used) < adminToolIdle:
		case t.stale:
			s.remove(ctx, key)
		default:
			kind := adminToolOf(key.engine)
			_, d, err := s.deps.AppNodes.Docker(ctx, domain.FirstNodeID)
			if err == nil {
				err = d.Runtime.Stop(ctx, kind.containerName(key.project))
			}
			if err == nil {
				err = s.syncRelays(ctx, key, nil)
			}
			if err != nil {
				s.deps.Log.Error("stop idle "+kind.name, "project", key.project, "err", err)
				continue
			}
			delete(s.tools, key)
		}
	}
}

// start starts the tool again when resume, or else (or when that fails)
// replaces whatever is left of it with a new one for p listing dbs.
func (s *AdminToolService) start(ctx context.Context, rt Runtime, key toolKey, p domain.Project, dbs []domain.Database, t *adminTool, resume bool) {
	kind := adminToolOf(key.engine)
	name := kind.containerName(key.project)
	var c Container
	err := s.syncRelays(ctx, key, dbs)
	if err == nil {
		if resume {
			if err = rt.Resume(ctx, name); err == nil {
				c.Upstream, err = rt.Upstream(ctx, name, adminToolPort)
			}
		}
		if !resume || err != nil {
			err = rt.RemoveLabelled(ctx, kind.label, key.project)
			if err == nil {
				err = rt.EnsureNetwork(ctx, databasesNetworkName(key.project), map[string]string{domain.ProjectLabel: key.project})
			}
			if err == nil {
				c, err = rt.Start(ctx, kind.container(p, dbs))
			}
		}
	}
	if err != nil {
		s.deps.Log.Error("start "+kind.name, "project", key.project, "err", err)
		err = fmt.Errorf("%s didn't start: %w", kind.name, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.starting = false
	if t.stale {
		s.remove(ctx, key)
		return
	}
	t.prepared = err == nil
	t.upstream, t.err = c.Upstream, err
}

// AdminToolName is the name of engine's admin tool.
func AdminToolName(engine domain.Engine) string { return adminToolOf(engine).name }

// AdminToolPath is where the Project's admin tool for engine is served
// on the Dashboard's second port; the tool itself serves under it.
func AdminToolPath(engine domain.Engine, projectID string) string {
	return "/" + adminToolOf(engine).segment + "/" + projectID + "/"
}

// pgAdminStart writes the server list and the passwords pgAdmin's
// entrypoint loads at its first start from the environment into files,
// then runs that entrypoint.
const pgAdminStart = `printf '%s' "$PANTALAN_SERVERS" > /tmp/servers.json && printf '%s\n' "$PANTALAN_PGPASS" > /tmp/pgpass && unset PANTALAN_SERVERS PANTALAN_PGPASS && exec /entrypoint.sh`

// PgAdminContainer is how Project p's pgAdmin runs: in desktop mode,
// so with no login and no master password, listing dbs, each reached at
// its Internal name as its own user with the password from a pgpass file.
func PgAdminContainer(p domain.Project, dbs []domain.Database) ContainerSpec {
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
		Name:       adminToolOf(domain.EnginePostgreSQL).containerName(p.ID),
		Image:      PgAdminImage,
		Port:       adminToolPort,
		Labels:     map[string]string{domain.PgAdminLabel: p.ID},
		Network:    databasesNetworkName(p.ID),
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
			"SCRIPT_NAME":                             strings.TrimSuffix(AdminToolPath(domain.EnginePostgreSQL, p.ID), "/"),
		},
	}
}

// phpMyAdminStart writes the server list phpMyAdmin's image includes
// last, and serves phpMyAdmin under its path on the second port, then
// runs the image's entrypoint.
const phpMyAdminStart = `printf '%s' "$PANTALAN_CONFIG" > /etc/phpmyadmin/config.user.inc.php && printf 'Alias %s /var/www/html\n' "$PANTALAN_PATH" > /etc/apache2/conf-enabled/pantalan.conf && unset PANTALAN_CONFIG PANTALAN_PATH && exec /docker-entrypoint.sh apache2-foreground`

// PhpMyAdminContainer is how Project p's phpMyAdmin runs: logged in to
// each of dbs (config authentication, so with no login page) as its own
// user, reached at its Internal name, taking uploads up to p's Upload
// limit. It is never given the root password, and may reach no other
// server.
func PhpMyAdminContainer(p domain.Project, dbs []domain.Database) ContainerSpec {
	config := "<?php\n$cfg['AllowArbitraryServer'] = false;\n$cfg['Servers'] = [];\n"
	for i, db := range dbs {
		config += fmt.Sprintf("$cfg['Servers'][%d] = ['host' => %s, 'port' => '3306', 'verbose' => %s, 'auth_type' => 'config', 'user' => %s, 'password' => %s, 'AllowNoPassword' => false];\n",
			i+1, phpString(domain.InternalName(db.Name)), phpString(db.Name), phpString(db.Username), phpString(db.Password))
	}
	return ContainerSpec{
		Name:       adminToolOf(domain.EngineMariaDB).containerName(p.ID),
		Image:      PhpMyAdminImage,
		Port:       adminToolPort,
		Labels:     map[string]string{domain.PhpMyAdminLabel: p.ID},
		Network:    databasesNetworkName(p.ID),
		Alias:      "phpmyadmin",
		Memory:     phpMyAdminMemory,
		Entrypoint: "/bin/sh",
		Args:       []string{"-c", phpMyAdminStart},
		Env: map[string]string{
			"PANTALAN_CONFIG": config,
			"PANTALAN_PATH":   strings.TrimSuffix(AdminToolPath(domain.EngineMariaDB, p.ID), "/"),
			// The image maps UPLOAD_LIMIT to upload_max_filesize and
			// post_max_size. PHP's memory limit stays under the container's
			// cap, so a large import fails with an error instead of being
			// killed.
			"UPLOAD_LIMIT": fmt.Sprintf("%dM", p.UploadLimitMB),
			"MEMORY_LIMIT": "192M",
			// Leave time for the upload before Pantalan's 30-minute idle stop.
			"MAX_EXECUTION_TIME": "1200",
		},
	}
}

// phpString is s as a single-quoted PHP string.
func phpString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}

// databasesNetworkName is the Docker network a Project's Databases and
// admin tools share, and no App joins: the admin tools ask for no
// password, so only the Dashboard's proxy may reach them.
func databasesNetworkName(projectID string) string { return networkName(projectID) + "-databases" }
