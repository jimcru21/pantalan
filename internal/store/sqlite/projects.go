package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

const projectColumns = `id, name, created_at, node_id, upload_limit_mb`

func (s *Store) CreateProject(ctx context.Context, p domain.Project) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO projects (`+projectColumns+`) VALUES (?, ?, ?, ?, ?)`,
		p.ID, p.Name, formatTime(p.CreatedAt), p.NodeID, p.UploadLimitMB)
	if isUniqueViolation(err) {
		return projectNameTaken(p.Name)
	}
	return err
}

// SaveProjectSettings reads the old Upload limit and writes the new one
// in one transaction, so a concurrent save can't slip between them.
func (s *Store) SaveProjectSettings(ctx context.Context, id, name string, uploadLimitMB int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil) // BEGIN IMMEDIATE (see dsn)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var before int
	err = tx.QueryRowContext(ctx, `SELECT upload_limit_mb FROM projects WHERE id = ?`, id).Scan(&before)
	if errors.Is(err, sql.ErrNoRows) {
		return false, projectNotFound(id)
	}
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE projects SET name = ?, upload_limit_mb = ? WHERE id = ?`, name, uploadLimitMB, id)
	if isUniqueViolation(err) {
		return false, projectNameTaken(name)
	}
	if err != nil {
		return false, err
	}
	return before != uploadLimitMB, tx.Commit()
}

// DeleteProject relies on the foreign keys of apps.project_id and
// databases.project_id to refuse a Project that still has either.
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
	if isForeignKeyViolation(err) {
		return fmt.Errorf("%w: the Project still has Apps or Databases; delete them first", domain.ErrConflict)
	}
	if err != nil {
		return err
	}
	return touchedRow(res, projectNotFound(id))
}

func (s *Store) GetProject(ctx context.Context, id string) (domain.Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Project{}, projectNotFound(id)
	}
	return p, err
}

func (s *Store) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []domain.Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func scanProject(row scanner) (domain.Project, error) {
	var (
		p         domain.Project
		createdAt string
	)
	if err := row.Scan(&p.ID, &p.Name, &createdAt, &p.NodeID, &p.UploadLimitMB); err != nil {
		return domain.Project{}, err
	}
	var err error
	if p.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.Project{}, fmt.Errorf("project %s created_at: %w", p.ID, err)
	}
	return p, nil
}

func projectNotFound(id string) error { return fmt.Errorf("project %s: %w", id, domain.ErrNotFound) }

func projectNameTaken(name string) error {
	return domain.ConflictingField("name", fmt.Sprintf("a Project named %s already exists", name))
}
