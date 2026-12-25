package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *Store) CreateTemplateSetup(ctx context.Context, setup service.TemplateSetupRecord) error {
	plan, err := json.Marshal(setup.Plan)
	if err != nil {
		return err
	}
	identity := setup.Plan.Identity
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO template_setups (project_id, id, accepted_at, status, plan)
			SELECT ?, ?, ?, ?, ? FROM catalog WHERE repository = ? AND tag = ? AND sha256 = ?`,
			setup.ProjectID, setup.ID, formatTime(setup.CreatedAt), setup.Status, plan, identity.Repository, identity.Tag, identity.SHA256)
		if isForeignKeyViolation(err) {
			return noSuchProject(setup.ProjectID)
		}
		if err != nil {
			return err
		}
		if err := touchedRow(res, service.ErrTemplateReviewStale); err != nil {
			return err
		}
		return reserveTemplateDomains(ctx, tx, setup)
	})
}

const selectTemplateSetups = `SELECT project_id, id, accepted_at, status, blocker, database_blocker, step, plan FROM template_setups`

func (s *Store) GetTemplateSetup(ctx context.Context, project, id string) (service.TemplateSetupRecord, error) {
	setup, err := scanTemplateSetup(s.db.QueryRowContext(ctx, selectTemplateSetups+` WHERE project_id = ? AND id = ?`, project, id))
	if errors.Is(err, sql.ErrNoRows) {
		return setup, domain.ErrNotFound
	}
	return setup, err
}

func (s *Store) ListTemplateSetups(ctx context.Context, project string) ([]service.TemplateSetupRecord, error) {
	return s.templateSetups(ctx, selectTemplateSetups+` WHERE project_id = ? ORDER BY accepted_at DESC, id`, project)
}

func (s *Store) PendingTemplateSetups(ctx context.Context) ([]service.TemplateSetupRecord, error) {
	return s.templateSetups(ctx, selectTemplateSetups+` WHERE status = 'pending' ORDER BY accepted_at`)
}

func (s *Store) templateSetups(ctx context.Context, query string, args ...any) ([]service.TemplateSetupRecord, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var setups []service.TemplateSetupRecord
	for rows.Next() {
		setup, err := scanTemplateSetup(rows)
		if err != nil {
			return nil, err
		}
		setups = append(setups, setup)
	}
	return setups, rows.Err()
}

func scanTemplateSetup(row interface{ Scan(...any) error }) (service.TemplateSetupRecord, error) {
	var setup service.TemplateSetupRecord
	var acceptedAt string
	var plan []byte
	if err := row.Scan(&setup.ProjectID, &setup.ID, &acceptedAt, &setup.Status, &setup.Blocker, &setup.DatabaseBlocker, &setup.Step, &plan); err != nil {
		return setup, err
	}
	var err error
	setup.CreatedAt, err = parseTime(acceptedAt)
	if err != nil {
		return setup, err
	}
	err = json.Unmarshal(plan, &setup.Plan)
	return setup, err
}

func (s *Store) UpdateTemplateSetup(ctx context.Context, setup service.TemplateSetupRecord, from domain.TemplateSetupStatus) error {
	var plan []byte
	if setup.Status == domain.TemplateSetupAbandoned {
		var err error
		plan, err = withoutTemplateCredentials(setup.Plan)
		if err != nil {
			return err
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE template_setups SET status = ?, blocker = ?, database_blocker = ?, step = MAX(step, ?), plan = COALESCE(?, plan)
		WHERE project_id = ? AND id = ? AND status = ?`, setup.Status, setup.Blocker, setup.DatabaseBlocker, setup.Step, plan, setup.ProjectID, setup.ID, from)
	if err != nil {
		return err
	}
	return touchedRow(res, domain.ConflictingField("status", "The Template Setup is no longer in that state."))
}

func (s *Store) CheckTemplateInternalName(ctx context.Context, project, name string) error {
	return s.checkInternalName(ctx, project, domain.InternalName(name))
}

func (s *Store) ResumeFixedTemplateDatabases(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE template_setups SET status = 'pending', blocker = '', database_blocker = ''
		WHERE status = 'blocked' AND database_blocker <> '' AND EXISTS
			(SELECT 1 FROM databases WHERE id = database_blocker AND project_id = template_setups.project_id AND state IN ('starting', 'running'))`)
	return err
}

func (s *Store) CreateTemplateWorkloads(ctx context.Context, setup service.TemplateSetupRecord) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, a := range setup.Plan.Apps {
		app := a.App
		switch {
		case len(a.Env) == 0:
			app.Env = a.DatabaseEnv
		case len(a.DatabaseEnv) == 0:
			app.Env = a.Env
		default:
			app.Env = maps.Clone(a.Env)
			maps.Copy(app.Env, a.DatabaseEnv)
		}
		if err := insertApp(ctx, tx, app); err != nil {
			_ = tx.Rollback() // Release the writer before querying the conflicting name.
			return s.appCreateError(ctx, a.App, err)
		}
	}
	for _, d := range setup.Plan.Databases {
		db := d.Database
		db.Password, db.RootPassword, db.FirstStartPending = d.Password, d.RootPassword, true
		if err := insertDatabase(ctx, tx, db); err != nil {
			_ = tx.Rollback()
			return s.databaseCreateError(ctx, db, err)
		}
	}
	plan, err := withoutTemplateCredentials(setup.Plan)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE template_setups SET step = ?, plan = ?
		WHERE project_id = ? AND id = ? AND status = 'pending' AND step = 0`, setup.Step, plan, setup.ProjectID, setup.ID)
	if err != nil {
		return err
	}
	if err := touchedRow(res, domain.ErrConflict); err != nil {
		return err
	}
	return tx.Commit()
}

func withoutTemplateCredentials(plan service.TemplateSetupPlan) ([]byte, error) {
	plan.Apps = slices.Clone(plan.Apps)
	plan.Databases = slices.Clone(plan.Databases)
	for i := range plan.Apps {
		plan.Apps[i].Env, plan.Apps[i].DatabaseEnv = nil, nil
	}
	for i := range plan.Databases {
		plan.Databases[i].Password, plan.Databases[i].RootPassword = "", ""
	}
	return json.Marshal(plan)
}
