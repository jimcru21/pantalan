package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/pantalan/pantalan/internal/domain"
)

// timeLayout is RFC 3339 in UTC with fixed-width nanoseconds, so stored
// times sort as strings.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func parseTime(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

const appColumns = `id, project_id, name, repo_url, branch, build_type, image, registry_username, registry_password, port, dockerfile_path, docker_context, build_stage, cpu_limit, memory_limit_mb, env, created_at, node_id, rate_limit_rps, rate_limit_burst, ip_ban_revision,
	http_health_path, http_health_timeout_seconds, http_health_grace_seconds`

// selectApps reads appColumns, the rate limit revision, out_of_memory_at, which only
// SetAppOutOfMemory writes, and run_state, which only SetAppRunState does.
const selectApps = `SELECT ` + appColumns + `, rate_limit_revision, out_of_memory_at, run_state, http_access_capture,
	COALESCE((SELECT move_node_id FROM deployments WHERE app_id = apps.id AND move_node_id != ''
		AND status IN ('queued', 'building', 'starting')), ''), fenced_volume_nodes,
	COALESCE((SELECT awaiting_service FROM volume_backup_schedules WHERE app_id = apps.id), 0) FROM apps`

func (s *Store) CreateApp(ctx context.Context, app domain.App) error {
	return s.appCreateError(ctx, app, insertApp(ctx, s.db, app))
}

func insertApp(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, app domain.App,
) error {
	env, err := marshalEnv(app.Env)
	if err != nil {
		return err
	}
	rate, burst := rateLimitColumns(app.RateLimit)
	res, err := db.ExecContext(ctx, `INSERT INTO apps (`+appColumns+`, internal_name)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?18, ?, ?, ?, ?, ?, ?, ?
		WHERE ?18 = '' OR EXISTS (SELECT 1 FROM nodes WHERE id = ?18 AND role = 'app')`,
		app.ID, app.ProjectID, app.Name, app.RepoURL, app.Branch, string(app.BuildType), app.Image, app.RegistryUsername, app.RegistryPassword, app.Port,
		app.DockerfilePath, app.DockerContext, app.BuildStage, app.CPULimit, app.MemoryLimitMB, env,
		formatTime(app.CreatedAt), app.NodeID, rate, burst, app.IPBanRevision, app.HTTPHealthPath, app.HTTPHealthTimeoutSeconds, app.HTTPHealthGraceSeconds, domain.InternalName(app.Name))
	if err != nil {
		return err
	}
	return touchedRow(res, domain.InvalidField("node_id", fmt.Sprintf("no App Node has ID %s", app.NodeID)))
}

func (s *Store) appCreateError(ctx context.Context, app domain.App, err error) error {
	if isUniqueViolation(err) {
		return s.internalNameTaken(ctx, app.ProjectID, domain.InternalName(app.Name))
	}
	if isForeignKeyViolation(err) {
		return noSuchProject(app.ProjectID)
	}
	return err
}

// UpdateApp writes the settings columns only, so env vars, Domains and
// the creation time stay as they are.
func (s *Store) UpdateApp(ctx context.Context, app domain.App) error {
	rate, burst := rateLimitColumns(app.RateLimit)
	res, err := s.db.ExecContext(ctx,
		`UPDATE apps SET project_id = ?, name = ?, internal_name = ?, repo_url = ?, branch = ?, build_type = ?, image = ?, registry_username = ?, registry_password = ?, port = ?,
			dockerfile_path = ?, docker_context = ?, build_stage = ?, cpu_limit = ?, memory_limit_mb = ?, rate_limit_rps = ?, rate_limit_burst = ?, rate_limit_revision = ?, ip_ban_revision = ?,
			http_health_path = ?, http_health_timeout_seconds = ?, http_health_grace_seconds = ? WHERE id = ?`,
		app.ProjectID, app.Name, domain.InternalName(app.Name), app.RepoURL, app.Branch, string(app.BuildType), app.Image, app.RegistryUsername, app.RegistryPassword, app.Port,
		app.DockerfilePath, app.DockerContext, app.BuildStage, app.CPULimit, app.MemoryLimitMB, rate, burst, app.RateLimitRevision, app.IPBanRevision,
		app.HTTPHealthPath, app.HTTPHealthTimeoutSeconds, app.HTTPHealthGraceSeconds, app.ID)
	if isUniqueViolation(err) {
		return s.internalNameTaken(ctx, app.ProjectID, domain.InternalName(app.Name))
	}
	if isForeignKeyViolation(err) {
		return noSuchProject(app.ProjectID)
	}
	if err != nil {
		return err
	}
	return touchedRow(res, appNotFound(app.ID))
}

func rateLimitColumns(policy *domain.AppRateLimit) (rate, burst *int) {
	if policy == nil {
		return nil, nil
	}
	return &policy.RequestsPerSecond, &policy.Burst
}

func (s *Store) SetAppNode(ctx context.Context, appID, nodeID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE apps SET node_id = ?2 WHERE id = ?1
			AND EXISTS (SELECT 1 FROM nodes WHERE id = ?2 AND role = 'app' AND state = 'ready')`, appID, nodeID)
		if err != nil {
			return err
		}
		if err := touchedRow(res, unavailableAppNode(nodeID)); err != nil {
			return err
		}
		return refreshGitImageRetention(ctx, tx, appID, time.Now())
	})
}

func (s *Store) SetHTTPAccessCapture(ctx context.Context, appID string, enabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET http_access_capture = ? WHERE id = ?`, enabled, appID)
	if err != nil {
		return err
	}
	return touchedRow(res, appNotFound(appID))
}

func unavailableAppNode(nodeID string) error {
	return domain.InvalidField("node_id", fmt.Sprintf("App Node %s is no longer available", nodeID))
}

// SetAppEnv replaces the env vars of the App with ID id.
func (s *Store) SetAppEnv(ctx context.Context, id string, env map[string]string) error {
	data, err := marshalEnv(env)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET env = ? WHERE id = ?`, data, id)
	if err != nil {
		return err
	}
	return touchedRow(res, appNotFound(id))
}

// AddDomain adds d to the Domains of the App with ID appID.
func (s *Store) AddDomain(ctx context.Context, appID string, d domain.Domain) error {
	err := insertDomain(ctx, s.db, appID, d)
	if isUniqueViolation(err) {
		return s.domainTaken(ctx, d.Hostname)
	}
	if isForeignKeyViolation(err) {
		return appNotFound(appID)
	}
	return err
}

func insertDomain(ctx context.Context, conn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, appID string, d domain.Domain,
) error {
	_, err := conn.ExecContext(ctx, `INSERT INTO domains (hostname, app_id, redirect_to, enabled, certificate_authority, manual_dns_record, created_at) VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?)`,
		d.Hostname, appID, d.RedirectTo, d.Enabled, d.CertificateAuthority, d.ManualDNSRecord, formatTime(d.CreatedAt))
	return err
}

// UpdateDomain writes d's redirect target, on/off flag and Certificate
// authority to the Domain of the App with ID appID that has d's hostname.
func (s *Store) UpdateDomain(ctx context.Context, appID string, d domain.Domain) error {
	res, err := s.db.ExecContext(ctx, `UPDATE domains SET redirect_to = NULLIF(?, ''), enabled = ?, certificate_authority = ? WHERE app_id = ? AND hostname = ?`, d.RedirectTo, d.Enabled, d.CertificateAuthority, appID, d.Hostname)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("domain %s of app %s: %w", d.Hostname, appID, domain.ErrNotFound))
}

func (s *Store) SetManualDNSRecord(ctx context.Context, hostname string, manual bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE domains SET manual_dns_record = ? WHERE hostname = ?`, manual, hostname)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("domain %s: %w", hostname, domain.ErrNotFound))
}

// RemoveDomain removes hostname, in any case, from the Domains of the App
// with ID appID.
func (s *Store) RemoveDomain(ctx context.Context, appID, hostname string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM domains WHERE app_id = ? AND hostname = ?`, appID, hostname)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("domain %s of app %s: %w", hostname, appID, domain.ErrNotFound))
}

// AddVolume adds v to the Volumes of the App with ID appID.
func (s *Store) AddVolume(ctx context.Context, appID string, v domain.Volume) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO volumes (id, app_id, path, removed, created_at) VALUES (?, ?, ?, ?, ?)`,
		v.ID, appID, v.Path, v.Removed, formatTime(v.CreatedAt))
	if isForeignKeyViolation(err) {
		return appNotFound(appID)
	}
	return err
}

// UpdateVolume writes v's path and whether it's removed to the Volume of
// the App with ID appID that has v's ID.
func (s *Store) UpdateVolume(ctx context.Context, appID string, v domain.Volume) error {
	res, err := s.db.ExecContext(ctx, `UPDATE volumes SET path = ?, removed = ? WHERE app_id = ? AND id = ?`, v.Path, v.Removed, appID, v.ID)
	if err != nil {
		return err
	}
	return touchedRow(res, volumeNotFound(appID, v.ID))
}

// DeleteVolume deletes the Volume with ID id of the App with ID appID.
func (s *Store) DeleteVolume(ctx context.Context, appID, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM volumes WHERE app_id = ? AND id = ?`, appID, id)
	if err != nil {
		return err
	}
	return touchedRow(res, volumeNotFound(appID, id))
}

func volumeNotFound(appID, id string) error {
	return fmt.Errorf("volume %s of app %s: %w", id, appID, domain.ErrNotFound)
}

// DeleteApp deletes the App with ID id, its Deployments, its Domains and
// its Volumes, at once.
func (s *Store) DeleteApp(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM deployments WHERE app_id = ?`, id); err != nil {
			return err
		}
		if err := refreshGitImageRetention(ctx, tx, id, time.Now()); err != nil {
			return err
		}
		if err := deleteUsage(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM apps WHERE id = ?`, id)
		if err != nil {
			return err
		}
		return touchedRow(res, appNotFound(id))
	})
}

// SetAppOutOfMemory records when the App was last killed for running out
// of memory, or clears it with nil.
func (s *Store) SetAppOutOfMemory(ctx context.Context, id string, at *time.Time) error {
	value := ""
	if at != nil {
		value = formatTime(*at)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET out_of_memory_at = ? WHERE id = ?`, value, id)
	if err != nil {
		return err
	}
	return touchedRow(res, appNotFound(id))
}

// SetAppRunState records the App's run state, while whileLive, unless
// empty, is still its live Deployment: a compare-and-set, so a state
// read off one live Deployment never lands after another went live.
func (s *Store) SetAppRunState(ctx context.Context, id string, state domain.AppRunState, whileLive string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET run_state = ? WHERE id = ? AND (? = '' OR EXISTS (
		SELECT 1 FROM deployments WHERE id = ? AND app_id = apps.id AND status = ?))`,
		string(state), id, whileLive, whileLive, string(domain.DeploymentLive))
	if err != nil {
		return err
	}
	if whileLive != "" {
		return touchedRow(res, fmt.Errorf("app %s: %w: its live Deployment changed", id, domain.ErrConflict))
	}
	return touchedRow(res, appNotFound(id))
}

func appNotFound(id string) error { return fmt.Errorf("app %s: %w", id, domain.ErrNotFound) }

// touchedRow is nil when the write whose result is res changed a row,
// none when it changed nothing (the row it was for isn't there), or the
// error reading how many rows it changed.
func touchedRow(res sql.Result, none error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return none
	}
	return nil
}

func marshalEnv(env map[string]string) (string, error) {
	if len(env) == 0 {
		return "{}", nil // json.Marshal writes null for a nil map
	}
	data, err := json.Marshal(env)
	return string(data), err
}

// domainTaken is the conflict for a hostname an App, or the Dashboard,
// already has.
func (s *Store) domainTaken(ctx context.Context, host string) error {
	var dashboard bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM dashboard_domain WHERE hostname = ?)`, host).Scan(&dashboard); err == nil && dashboard {
		return domain.ConflictingField("hostname", fmt.Sprintf("%s is the Dashboard Domain", host))
	}
	var holder string
	if err := s.db.QueryRowContext(ctx, `SELECT apps.name FROM domains JOIN apps ON apps.id = domains.app_id WHERE domains.hostname = ?`, host).Scan(&holder); err != nil {
		return domain.ConflictingField("hostname", fmt.Sprintf("domain %s is already in use", host))
	}
	return domain.ConflictingField("hostname", fmt.Sprintf("domain %s is used by app %s", host, holder))
}

// isUniqueViolation is true for a UNIQUE or PRIMARY KEY constraint's
// error, and for a trigger's refusal: each trigger refuses an Internal
// name an App or a Database has already (0010_databases.sql).
func isUniqueViolation(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && (e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || e.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY ||
		e.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER)
}

func isForeignKeyViolation(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
}

// noSuchProject is the error for an App given a project_id no Project has.
func noSuchProject(id string) error {
	return domain.InvalidField("project_id", fmt.Sprintf("no Project has ID %s", id))
}

func (s *Store) GetApp(ctx context.Context, id string) (domain.App, error) {
	app, err := scanApp(s.db.QueryRowContext(ctx, selectApps+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.App{}, fmt.Errorf("app %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return domain.App{}, err
	}
	domains, err := s.domains(ctx, `WHERE app_id = ?`, id)
	if err != nil {
		return domain.App{}, err
	}
	app.Domains = append(app.Domains, domains[id]...)
	volumes, err := s.volumes(ctx, `WHERE app_id = ?`, id)
	if err != nil {
		return domain.App{}, err
	}
	app.Volumes = append(app.Volumes, volumes[id]...)
	return app, nil
}

// volumes reads the Volumes that where (a WHERE clause, or "") selects,
// by App ID, each App's oldest first.
func (s *Store) volumes(ctx context.Context, where string, args ...any) (map[string][]domain.Volume, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id, id, path, removed, created_at, restored FROM volumes `+where+` ORDER BY created_at, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byApp := map[string][]domain.Volume{}
	for rows.Next() {
		var appID, createdAt string
		var v domain.Volume
		if err := rows.Scan(&appID, &v.ID, &v.Path, &v.Removed, &createdAt, &v.Restored); err != nil {
			return nil, err
		}
		if v.CreatedAt, err = parseTime(createdAt); err != nil {
			return nil, fmt.Errorf("volume %s created_at: %w", v.ID, err)
		}
		byApp[appID] = append(byApp[appID], v)
	}
	return byApp, rows.Err()
}

// domains reads the Domains that where (a WHERE clause, or "") selects,
// by App ID, each App's oldest first.
func (s *Store) domains(ctx context.Context, where string, args ...any) (map[string][]domain.Domain, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id, hostname, coalesce(redirect_to, ''), enabled, certificate_authority, manual_dns_record, created_at FROM domains `+where+` ORDER BY created_at, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byApp := map[string][]domain.Domain{}
	for rows.Next() {
		var appID, createdAt string
		var d domain.Domain
		if err := rows.Scan(&appID, &d.Hostname, &d.RedirectTo, &d.Enabled, &d.CertificateAuthority, &d.ManualDNSRecord, &createdAt); err != nil {
			return nil, err
		}
		if d.CreatedAt, err = parseTime(createdAt); err != nil {
			return nil, fmt.Errorf("domain %s created_at: %w", d.Hostname, err)
		}
		byApp[appID] = append(byApp[appID], d)
	}
	return byApp, rows.Err()
}

// AppNodeInProject reports whether an assignment or live Deployment
// makes the Node a participant in the Project's private network.
func (s *Store) AppNodeInProject(ctx context.Context, node, project string) (bool, error) {
	var member bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM apps WHERE project_id = ?1 AND COALESCE(NULLIF(node_id, ''), 'node') = ?2
		UNION ALL SELECT 1 FROM databases WHERE project_id = ?1 AND node_id = ?2
		UNION ALL SELECT 1 FROM apps JOIN deployments ON apps.id = deployments.app_id
		WHERE apps.project_id = ?1 AND (
			(deployments.status = 'live' AND COALESCE(NULLIF(deployments.node_id, ''), 'node') = ?2)
			OR (deployments.move_node_id = ?2 AND deployments.status IN ('queued', 'building', 'starting'))
		)
	)`, project, node).Scan(&member)
	return member, err
}

func (s *Store) ListApps(ctx context.Context) ([]domain.App, error) {
	return s.queryApps(ctx, selectApps+` ORDER BY created_at, id`)
}

// FindAppsByRepo matches the branch in SQL and the repository with
// domain.SameRepo, which no index can express.
func (s *Store) FindAppsByRepo(ctx context.Context, repoURL, branch string) ([]domain.App, error) {
	apps, err := s.queryApps(ctx, selectApps+` WHERE branch = ? ORDER BY created_at, id`, branch)
	if err != nil {
		return nil, err
	}
	var out []domain.App
	for _, app := range apps {
		if domain.SameRepo(app.RepoURL, repoURL) {
			out = append(out, app)
		}
	}
	return out, nil
}

func (s *Store) queryApps(ctx context.Context, query string, args ...any) ([]domain.App, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	apps := []domain.App{}
	for rows.Next() {
		app, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		apps = append(apps, app)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	domains, err := s.domains(ctx, "")
	if err != nil {
		return nil, err
	}
	volumes, err := s.volumes(ctx, "")
	if err != nil {
		return nil, err
	}
	for i := range apps {
		apps[i].Domains = append(apps[i].Domains, domains[apps[i].ID]...)
		apps[i].Volumes = append(apps[i].Volumes, volumes[apps[i].ID]...)
	}
	return apps, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanApp(row scanner) (domain.App, error) {
	var (
		app         = domain.App{Domains: []domain.Domain{}, Volumes: []domain.Volume{}}
		buildType   string
		env         string
		fenced      string
		createdAt   string
		outOfMem    string
		runState    string
		rate, burst *int
	)
	if err := row.Scan(&app.ID, &app.ProjectID, &app.Name, &app.RepoURL, &app.Branch, &buildType, &app.Image, &app.RegistryUsername, &app.RegistryPassword, &app.Port,
		&app.DockerfilePath, &app.DockerContext, &app.BuildStage, &app.CPULimit, &app.MemoryLimitMB, &env, &createdAt, &app.NodeID, &rate, &burst, &app.IPBanRevision,
		&app.HTTPHealthPath, &app.HTTPHealthTimeoutSeconds, &app.HTTPHealthGraceSeconds, &app.RateLimitRevision,
		&outOfMem, &runState, &app.HTTPAccessCapture, &app.PendingNodeID, &fenced, &app.VolumeStartRequired); err != nil {
		return domain.App{}, err
	}
	if fenced != "[]" {
		if err := json.Unmarshal([]byte(fenced), &app.FencedVolumeNodes); err != nil {
			return domain.App{}, fmt.Errorf("app %s Volume recovery fences: %w", app.ID, err)
		}
	}
	if rate != nil {
		app.RateLimit = &domain.AppRateLimit{RequestsPerSecond: *rate, Burst: *burst}
	}
	app.IPBans = app.IPBanRevision.Enabled()
	app.BuildType, app.RunState = domain.BuildType(buildType), domain.AppRunState(runState)
	if err := json.Unmarshal([]byte(env), &app.Env); err != nil {
		return domain.App{}, fmt.Errorf("app %s env: %w", app.ID, err)
	}
	if len(app.Env) == 0 {
		app.Env = nil
	}
	var err error
	if app.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.App{}, fmt.Errorf("app %s created_at: %w", app.ID, err)
	}
	if outOfMem != "" {
		t, err := parseTime(outOfMem)
		if err != nil {
			return domain.App{}, fmt.Errorf("app %s out_of_memory_at: %w", app.ID, err)
		}
		app.OutOfMemoryAt = &t
	}
	return app, nil
}
