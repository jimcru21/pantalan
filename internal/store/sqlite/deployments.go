package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const deploymentColumns = `id, app_id, ref, commit_sha, image, build_type, repo_url, dockerfile_path, docker_context, build_stage,
	container_id, upstream, port, status, error, created_at, started_at, finished_at, node_id, move_node_id, no_cache,
	http_health_path, http_health_timeout_seconds, http_health_grace_seconds, image_id, registry_image, rollback_of`

const deploymentSucceededGit = `deployments.status IN ('live', 'superseded') AND deployments.build_type IN ('dockerfile', 'railpack')`
const deploymentAppNode = `(SELECT COALESCE(NULLIF(apps.node_id, ''), 'node') FROM apps WHERE apps.id = deployments.app_id)`
const deploymentReadColumns = deploymentColumns + `,
	` + deploymentSucceededGit + ` AND deployments.image_id != '' AND EXISTS (
		SELECT 1 FROM git_retained_images AS retained
		WHERE retained.app_id = deployments.app_id AND retained.node_id = ` + deploymentAppNode + `
			AND retained.image_id = deployments.image_id
			AND (EXISTS (SELECT 1 FROM deployments AS observed
				WHERE observed.app_id = retained.app_id AND observed.image_id = retained.image_id
					AND observed.node_id = retained.node_id AND observed.status IN ('live', 'superseded')
					AND observed.build_type IN ('dockerfile', 'railpack') AND observed.image_id != '')
				OR EXISTS (SELECT 1 FROM managed_local_images AS managed
					WHERE managed.node_id = retained.node_id AND managed.image_id = retained.image_id))
			AND NOT EXISTS (SELECT 1 FROM removed_local_images AS removed
				WHERE removed.node_id = retained.node_id AND removed.image_id = retained.image_id)
	),
	` + deploymentSucceededGit + ` AND (deployments.image_id != '' OR
		(deployments.container_id != '' AND deployments.node_id = ` + deploymentAppNode + `))`

// SaveDeployment inserts or replaces a deployment by ID. It updates in place
// rather than using INSERT OR REPLACE, which deletes the old row first.
func (s *Store) SaveDeployment(ctx context.Context, dep domain.Deployment) error {
	if dep.ImageID == "" || dep.BuildType != domain.BuildDockerfile && dep.BuildType != domain.BuildRailpack ||
		dep.Status != domain.DeploymentLive && dep.Status != domain.DeploymentSuperseded {
		return saveDeployment(ctx, s.db, dep)
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := saveDeployment(ctx, tx, dep); err != nil {
			return err
		}
		return refreshGitImageRetention(ctx, tx, dep.AppID, deploymentSuccessTime(dep))
	})
}

func (s *Store) RememberDeploymentImage(ctx context.Context, id, imageID string, at time.Time) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var appID string
		err := tx.QueryRowContext(ctx, `UPDATE deployments SET image_id = ?
			WHERE id = ? AND image_id = '' RETURNING app_id`, imageID, id).Scan(&appID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return refreshGitImageRetention(ctx, tx, appID, at)
	})
}

func (s *Store) GitImageRegistryRefs(ctx context.Context, appID, imageID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT registry_image FROM deployments
		WHERE app_id = ? AND image_id = ? AND image_id != '' AND registry_image != '' AND `+deploymentSucceededGit+`
		GROUP BY registry_image ORDER BY max(COALESCE(finished_at, created_at)) DESC, registry_image`, appID, imageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

func deploymentSuccessTime(dep domain.Deployment) time.Time {
	if dep.FinishedAt != nil {
		return *dep.FinishedAt
	}
	return dep.CreatedAt
}

func (s *Store) SetDeploymentUpstream(ctx context.Context, id, upstream string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE deployments SET upstream = ? WHERE id = ?`, upstream, id)
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ErrNotFound)
}

func saveDeployment(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, dep domain.Deployment) error {
	startedAt, finishedAt := optionalTime(dep.StartedAt), optionalTime(dep.FinishedAt)
	res, err := db.ExecContext(ctx, `INSERT INTO deployments (`+deploymentColumns+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?20, ?, ?, ?, ?, ?, ?, ?
		WHERE ?14 != 'queued' OR ?20 = '' OR EXISTS (SELECT 1 FROM nodes WHERE id = ?20 AND role = 'app' AND state = 'ready')
		ON CONFLICT (id) DO UPDATE SET
			app_id = excluded.app_id, ref = excluded.ref, commit_sha = excluded.commit_sha,
			image = excluded.image, build_type = excluded.build_type, repo_url = excluded.repo_url,
			dockerfile_path = excluded.dockerfile_path, docker_context = excluded.docker_context,
			build_stage = excluded.build_stage, container_id = excluded.container_id, upstream = excluded.upstream, port = excluded.port,
			status = excluded.status, error = excluded.error, created_at = excluded.created_at,
			started_at = excluded.started_at, finished_at = excluded.finished_at, node_id = excluded.node_id, no_cache = excluded.no_cache,
			image_id = COALESCE(NULLIF(excluded.image_id, ''), deployments.image_id),
			registry_image = excluded.registry_image, rollback_of = excluded.rollback_of`,
		dep.ID, dep.AppID, dep.Ref, dep.Commit, dep.Image,
		string(dep.BuildType), dep.RepoURL, dep.DockerfilePath, dep.DockerContext, dep.BuildStage, dep.ContainerID, dep.Upstream, dep.Port,
		string(dep.Status), dep.Error, formatTime(dep.CreatedAt), startedAt, finishedAt, dep.NodeID, dep.MoveNodeID, dep.NoCache,
		dep.HTTPHealthCheck.Path, dep.HTTPHealthCheck.TimeoutSeconds, dep.HTTPHealthCheck.GraceSeconds,
		dep.ImageID, dep.RegistryImage, dep.RollbackOf)
	if err != nil {
		return err
	}
	return touchedRow(res, unavailableAppNode(dep.MoveNodeID))
}

func (s *Store) CommitAppMove(ctx context.Context, dep domain.Deployment, previousID string, hostnames []string) error {
	encoded, err := json.Marshal(hostnames)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE deployments SET status = 'superseded' WHERE id = ?`, previousID); err != nil {
			return err
		}
		if err := saveDeployment(ctx, tx, dep); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_move_retirements (deployment_id, hostnames) VALUES (?, ?)`, previousID, string(encoded)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET node_id = ?, out_of_memory_at = '' WHERE id = ?`, dep.NodeID, dep.AppID); err != nil {
			return err
		}
		return refreshGitImageRetention(ctx, tx, dep.AppID, deploymentSuccessTime(dep))
	})
}

func (s *Store) MoveRetirements(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT deployment_id, hostnames FROM app_move_retirements`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	retirements := make(map[string][]string)
	for rows.Next() {
		var id, encoded string
		if err := rows.Scan(&id, &encoded); err != nil {
			return nil, err
		}
		var hosts []string
		if err := json.Unmarshal([]byte(encoded), &hosts); err != nil {
			return nil, err
		}
		retirements[id] = hosts
	}
	return retirements, rows.Err()
}

func (s *Store) SaveMoveRetirement(ctx context.Context, depID string, hostnames []string) error {
	if hostnames == nil {
		_, err := s.db.ExecContext(ctx, `DELETE FROM app_move_retirements WHERE deployment_id = ?`, depID)
		return err
	}
	encoded, err := json.Marshal(hostnames)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE app_move_retirements SET hostnames = ? WHERE deployment_id = ?`, string(encoded), depID)
	return err
}

func (s *Store) GetDeployment(ctx context.Context, id string) (domain.Deployment, error) {
	dep, err := scanDeployment(s.db.QueryRowContext(ctx, `SELECT `+deploymentReadColumns+` FROM deployments WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Deployment{}, fmt.Errorf("deployment %s: %w", id, domain.ErrNotFound)
	}
	return dep, err
}

// ListDeployments returns an app's deployments, newest first.
func (s *Store) ListDeployments(ctx context.Context, appID string) ([]domain.Deployment, error) {
	return s.queryDeployments(ctx, `SELECT `+deploymentReadColumns+` FROM deployments
		WHERE app_id = ? ORDER BY created_at DESC, id DESC`, appID)
}

// DeploymentsLiveSince returns revisions that went live since from, newest attempt first.
func (s *Store) DeploymentsLiveSince(ctx context.Context, appID string, from time.Time) ([]domain.Deployment, error) {
	return s.queryDeployments(ctx, `SELECT `+deploymentReadColumns+` FROM deployments INDEXED BY deployments_live_since
		WHERE app_id = ? AND status IN ('live', 'superseded') AND finished_at >= ?
		ORDER BY created_at DESC, id DESC`, appID, formatTime(from))
}

// CurrentDeployments reads only the indexed recent, live and active rows.
func (s *Store) CurrentDeployments(ctx context.Context, appID string) (domain.AppDeployments, error) {
	rows, err := s.db.QueryContext(ctx, `WITH
		recent AS (
			SELECT id FROM deployments WHERE app_id = ?1 ORDER BY created_at DESC, id DESC LIMIT 3
		),
		live AS (
			SELECT id FROM deployments WHERE app_id = ?1 AND status = 'live'
			ORDER BY created_at DESC, id DESC LIMIT 1
		),
		current AS (
			SELECT id, 0 AS kind FROM recent
			UNION ALL SELECT id, 1 FROM live
			UNION ALL SELECT id, 2 FROM deployments INDEXED BY active_deployments_by_app
				WHERE app_id = ?1 AND status IN ('queued', 'building', 'starting')
		)
		SELECT `+deploymentReadColumns+`, kind,
			(SELECT deployment_count FROM apps WHERE id = ?1),
			(SELECT run_state FROM apps WHERE id = ?1)
		FROM current JOIN deployments USING (id)
		ORDER BY kind, created_at DESC, id DESC`, appID)
	if err != nil {
		return domain.AppDeployments{}, err
	}
	defer rows.Close()

	out := domain.AppDeployments{Recent: []domain.Deployment{}, Active: []domain.Deployment{}}
	for rows.Next() {
		var kind int
		dep, err := scanDeployment(rows, &kind, &out.Total, &out.RunState)
		if err != nil {
			return domain.AppDeployments{}, err
		}
		switch kind {
		case 0:
			out.Recent = append(out.Recent, dep)
		case 1:
			out.Live = &dep
		case 2:
			out.Active = append(out.Active, dep)
		}
	}
	return out, rows.Err()
}

// DeploymentState reads the newest attempt and live presence in one snapshot.
func (s *Store) DeploymentState(ctx context.Context, appID string) (domain.DeploymentStatus, bool, error) {
	var newest domain.DeploymentStatus
	var live bool
	err := s.db.QueryRowContext(ctx, `SELECT status,
		EXISTS (SELECT 1 FROM deployments WHERE app_id = ?1 AND status = 'live')
		FROM deployments WHERE app_id = ?1 ORDER BY created_at DESC, id DESC LIMIT 1`, appID).Scan(&newest, &live)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, domain.ErrNotFound
	}
	return newest, live, err
}

// LatestDeployments reads each deployed App's newest attempt, live presence and run state in one snapshot.
func (s *Store) LatestDeployments(ctx context.Context) (map[string]domain.AppDeploymentFacts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deploymentReadColumns+`,
		EXISTS (SELECT 1 FROM deployments AS live WHERE live.app_id = deployments.app_id AND live.status = 'live'),
		(SELECT run_state FROM apps WHERE apps.id = deployments.app_id)
		FROM deployments WHERE id IN (
			SELECT (SELECT id FROM deployments WHERE app_id = apps.id
				ORDER BY created_at DESC, id DESC LIMIT 1)
			FROM apps)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make(map[string]domain.AppDeploymentFacts)
	for rows.Next() {
		var fact domain.AppDeploymentFacts
		dep, err := scanDeployment(rows, &fact.HasLive, &fact.RunState)
		if err != nil {
			return nil, err
		}
		fact.Newest = &dep
		facts[dep.AppID] = fact
	}
	return facts, rows.Err()
}

// LiveDeployments returns the live deployment of every app that has one,
// in one query.
func (s *Store) LiveDeployments(ctx context.Context) ([]domain.Deployment, error) {
	return s.queryDeployments(ctx, `SELECT `+deploymentReadColumns+` FROM deployments WHERE status = ?`,
		string(domain.DeploymentLive))
}

func (s *Store) queryDeployments(ctx context.Context, query string, args ...any) ([]domain.Deployment, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	deps := []domain.Deployment{}
	for rows.Next() {
		dep, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		deps = append(deps, dep)
	}
	return deps, rows.Err()
}

func (s *Store) LiveDeployment(ctx context.Context, appID string) (domain.Deployment, error) {
	dep, err := scanDeployment(s.db.QueryRowContext(ctx, `SELECT `+deploymentReadColumns+` FROM deployments
		WHERE app_id = ? AND status = 'live' ORDER BY created_at DESC, id DESC LIMIT 1`, appID))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Deployment{}, fmt.Errorf("live deployment for %s: %w", appID, domain.ErrNotFound)
	}
	return dep, err
}

func scanDeployment(row scanner, extra ...any) (domain.Deployment, error) {
	var (
		dep        domain.Deployment
		status     string
		buildType  string
		createdAt  string
		startedAt  sql.NullString
		finishedAt sql.NullString
	)
	const extraColumns = 3
	dest := [...]any{&dep.ID, &dep.AppID, &dep.Ref, &dep.Commit, &dep.Image,
		&buildType, &dep.RepoURL, &dep.DockerfilePath, &dep.DockerContext, &dep.BuildStage, &dep.ContainerID, &dep.Upstream, &dep.Port,
		&status, &dep.Error, &createdAt, &startedAt, &finishedAt, &dep.NodeID, &dep.MoveNodeID, &dep.NoCache,
		&dep.HTTPHealthCheck.Path, &dep.HTTPHealthCheck.TimeoutSeconds, &dep.HTTPHealthCheck.GraceSeconds,
		&dep.ImageID, &dep.RegistryImage, &dep.RollbackOf, &dep.ImageRetained, &dep.RollbackAvailable, nil, nil, nil}
	if err := row.Scan(append(dest[:len(dest)-extraColumns], extra...)...); err != nil {
		return domain.Deployment{}, err
	}
	dep.Status = domain.DeploymentStatus(status)
	dep.BuildType = domain.BuildType(buildType)
	var err error
	if dep.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.Deployment{}, fmt.Errorf("deployment %s created_at: %w", dep.ID, err)
	}
	if dep.StartedAt, err = parseOptionalTime(startedAt); err != nil {
		return domain.Deployment{}, fmt.Errorf("deployment %s started_at: %w", dep.ID, err)
	}
	if dep.FinishedAt, err = parseOptionalTime(finishedAt); err != nil {
		return domain.Deployment{}, fmt.Errorf("deployment %s finished_at: %w", dep.ID, err)
	}
	return dep, nil
}

func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatTime(*t)
	return &s
}

func parseOptionalTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTime(s.String)
	return &t, err
}
