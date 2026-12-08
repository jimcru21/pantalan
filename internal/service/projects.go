package service

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ProjectService creates, renames and deletes Projects. A Project with
// Apps can't be deleted.
type ProjectService struct {
	projects ProjectRepository
	now      func() time.Time
}

func NewProjectService(projects ProjectRepository) *ProjectService {
	return &ProjectService{projects: projects, now: time.Now}
}

func (s *ProjectService) Create(ctx context.Context, name string) (domain.Project, error) {
	p := domain.Project{ID: domain.NewID(), Name: name, CreatedAt: s.now().UTC()}
	if err := p.Validate(); err != nil {
		return domain.Project{}, err
	}
	if err := s.projects.CreateProject(ctx, p); err != nil {
		return domain.Project{}, err
	}
	return p, nil
}

// Rename changes the Project's name and nothing else.
func (s *ProjectService) Rename(ctx context.Context, id, name string) (domain.Project, error) {
	if err := (domain.Project{Name: name}).Validate(); err != nil {
		return domain.Project{}, err
	}
	if err := s.projects.RenameProject(ctx, id, name); err != nil {
		return domain.Project{}, err
	}
	return s.projects.GetProject(ctx, id)
}

func (s *ProjectService) Delete(ctx context.Context, id string) error {
	return s.projects.DeleteProject(ctx, id)
}

func (s *ProjectService) Get(ctx context.Context, id string) (domain.Project, error) {
	return s.projects.GetProject(ctx, id)
}

func (s *ProjectService) List(ctx context.Context) ([]domain.Project, error) {
	return s.projects.ListProjects(ctx)
}
