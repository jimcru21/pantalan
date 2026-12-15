package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ProjectService creates, renames and deletes Projects. A Project with
// Apps or Databases can't be deleted.
type ProjectService struct {
	projects  ProjectRepository
	apps      AppRepository
	databases DatabaseRepository
	nodes     NodeRepository
	runtimes  *Runtimes
	now       func() time.Time
}

func NewProjectService(projects ProjectRepository, apps AppRepository, databases DatabaseRepository, nodes NodeRepository, runtimes *Runtimes) *ProjectService {
	return &ProjectService{projects: projects, apps: apps, databases: databases, nodes: nodes, runtimes: runtimes, now: time.Now}
}

// Create makes a Project on the ready App Node with ID nodeID, "" being
// the Node Pantalan is installed on. Its App Node never changes.
func (s *ProjectService) Create(ctx context.Context, name, nodeID string) (domain.Project, error) {
	p := domain.Project{ID: domain.NewID(), Name: name, CreatedAt: s.now().UTC(), NodeID: cmp.Or(nodeID, domain.FirstNodeID)}
	if err := p.Validate(); err != nil {
		return domain.Project{}, err
	}
	n, err := s.nodes.GetNode(ctx, p.NodeID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return domain.Project{}, domain.InvalidField("node_id", fmt.Sprintf("no Node has ID %s", p.NodeID))
	case err != nil:
		return domain.Project{}, err
	case n.Role != domain.NodeRoleApp:
		return domain.Project{}, domain.InvalidField("node_id", fmt.Sprintf("%s is no App Node", n.Name))
	case n.State != domain.NodeReady:
		return domain.Project{}, domain.InvalidField("node_id", fmt.Sprintf("%s isn't ready yet", n.Name))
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

// Delete removes the Project's admin tools and networks, then the Project. It is refused
// while the Project has Apps or Databases, and when Docker won't remove
// the network.
func (s *ProjectService) Delete(ctx context.Context, id string) error {
	apps, err := s.apps.ListApps(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if app.ProjectID == id {
			return errProjectHasApps
		}
	}
	dbs, err := s.databases.ListDatabases(ctx)
	if err != nil {
		return err
	}
	for _, db := range dbs {
		if db.ProjectID == id {
			return errProjectHasDatabases
		}
	}
	p, err := s.projects.GetProject(ctx, id)
	if err != nil {
		return err
	}
	_, rt, err := s.runtimes.On(ctx, p.NodeID)
	if err != nil {
		return err
	}
	for _, label := range []string{domain.PgAdminLabel, domain.PhpMyAdminLabel} {
		if err := rt.RemoveLabelled(ctx, label, id); err != nil {
			return fmt.Errorf("remove the Project's admin tools: %w", err)
		}
	}
	for _, network := range []string{databasesNetworkName(id), networkName(id)} {
		if err := rt.RemoveNetwork(ctx, network); err != nil {
			return fmt.Errorf("%w: Docker didn't remove the Project's network: %v", domain.ErrConflict, err)
		}
	}
	return s.projects.DeleteProject(ctx, id)
}

var (
	errProjectHasApps      = fmt.Errorf("%w: the Project still has Apps; delete them first", domain.ErrConflict)
	errProjectHasDatabases = fmt.Errorf("%w: the Project still has Databases; delete them first", domain.ErrConflict)
)

func (s *ProjectService) Get(ctx context.Context, id string) (domain.Project, error) {
	return s.projects.GetProject(ctx, id)
}

func (s *ProjectService) List(ctx context.Context) ([]domain.Project, error) {
	return s.projects.ListProjects(ctx)
}
