package service

import (
	"cmp"
	"context"
	"errors"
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
	nodes     NodeRepository
	appNodes  *AppNodes
	// adminTools is told of each Upload limit change.
	adminTools *AdminToolService
	now        func() time.Time
}

func NewProjectService(projects ProjectRepository, apps AppRepository, databases DatabaseRepository, nodes NodeRepository, appNodes *AppNodes, adminTools *AdminToolService) *ProjectService {
	return &ProjectService{projects: projects, apps: apps, databases: databases, nodes: nodes, appNodes: appNodes, adminTools: adminTools, now: time.Now}
}

// Create makes a Project on the ready App Node with ID nodeID, "" being
// the Node Pantalan is installed on. Its App Node never changes.
func (s *ProjectService) Create(ctx context.Context, name, nodeID string) (domain.Project, error) {
	p := domain.Project{ID: domain.NewID(), Name: name, CreatedAt: s.now().UTC(), NodeID: cmp.Or(nodeID, domain.FirstNodeID), UploadLimitMB: domain.DefaultUploadLimitMB}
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
	node, d, err := s.appNodes.Project(ctx, id)
	if err != nil {
		return err
	}
	rt := d.Runtime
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
	if !domain.IsFirstNode(node.ID) {
		// phpMyAdmin can use the Dashboard Node's Databases bridge even
		// for a legacy Project pinned to another Node.
		_, dashboard, err := s.appNodes.Docker(ctx, domain.FirstNodeID)
		if err != nil {
			return err
		}
		if err := dashboard.Runtime.RemoveNetwork(ctx, databasesNetworkName(id)); err != nil {
			return fmt.Errorf("%w: Docker didn't remove the Project's Databases network: %v", domain.ErrConflict, err)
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
