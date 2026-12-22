package service

import (
	"context"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ProjectService creates, deletes and saves the settings of Projects. A
// Project with Apps or Databases can't be deleted.
type ProjectService struct {
	projects  ProjectRepository
	apps      AppRepository
	databases DatabaseRepository
	appNodes  *AppNodes
	// adminTools is told of each Upload limit change.
	adminTools *AdminToolService
	now        func() time.Time
}

func NewProjectService(projects ProjectRepository, apps AppRepository, databases DatabaseRepository, appNodes *AppNodes, adminTools *AdminToolService) *ProjectService {
	return &ProjectService{projects: projects, apps: apps, databases: databases, appNodes: appNodes, adminTools: adminTools, now: time.Now}
}

func (s *ProjectService) Create(ctx context.Context, name string) (domain.Project, error) {
	p := domain.Project{ID: domain.NewID(), Name: name, CreatedAt: s.now().UTC(), UploadLimitMB: domain.DefaultUploadLimitMB}
	if err := p.Validate(); err != nil {
		return domain.Project{}, err
	}
	if err := s.projects.CreateProject(ctx, p); err != nil {
		return domain.Project{}, err
	}
	return p, nil
}

// SaveSettings saves the Project's name and Upload limit. A changed
// Upload limit removes the Project's phpMyAdmin, so the next Open starts
// one that takes it.
func (s *ProjectService) SaveSettings(ctx context.Context, id, name string, uploadLimitMB int) (domain.Project, error) {
	if err := (domain.Project{Name: name, UploadLimitMB: uploadLimitMB}).Validate(); err != nil {
		return domain.Project{}, err
	}
	limitChanged, err := s.projects.SaveProjectSettings(ctx, id, name, uploadLimitMB)
	if err != nil {
		return domain.Project{}, err
	}
	if limitChanged {
		s.adminTools.Changed(ctx, id, domain.EngineMariaDB)
	}
	return s.projects.GetProject(ctx, id)
}

// Delete removes the Project's admin tools and networks, then the Project. It is refused
// while the Project has Apps or Databases, and when Docker won't remove
// the network.
func (s *ProjectService) Delete(ctx context.Context, id string) error {
	if _, err := s.projects.GetProject(ctx, id); err != nil {
		return err
	}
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
	nodes, err := s.appNodes.nodes.List(ctx)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		// Disconnected Nodes cannot block deletion of an empty Project.
		if node.Role != domain.NodeRoleApp || (node.Added() && !s.appNodes.nodes.Connected(node.ID)) {
			continue
		}
		_, d, err := s.appNodes.Docker(ctx, node.ID)
		if err != nil {
			return err
		}
		if domain.IsFirstNode(node.ID) {
			if err := s.adminTools.removeProject(ctx, id, d.Runtime); err != nil {
				return err
			}
		} else if err := removeProjectTools(ctx, id, d.Runtime); err != nil {
			return err
		}
		if err := s.removeBridges(ctx, id, node, d); err != nil {
			return err
		}
	}
	return s.projects.DeleteProject(ctx, id)
}

func (s *ProjectService) removeBridges(ctx context.Context, id string, node domain.Node, d NodeDocker) error {
	unlock := s.appNodes.lockPrivateBridges(node.ID)
	defer unlock()
	if d.SyncPrivateRelays != nil {
		if err := d.SyncPrivateRelays(ctx, id, nil); err != nil {
			return fmt.Errorf("remove the Project's private endpoints on %s: %w", node.Name, err)
		}
	}
	for _, network := range []string{databasesNetworkName(id), networkName(id)} {
		if err := d.Runtime.RemoveNetwork(ctx, network); err != nil {
			return fmt.Errorf("%w: Docker didn't remove the Project's network on %s: %v", domain.ErrConflict, node.Name, err)
		}
	}
	return nil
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
