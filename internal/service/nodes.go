package service

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

// NodeService lists the Nodes. The Node Pantalan is installed on can't be
// removed.
type NodeService struct {
	nodes NodeRepository
}

func NewNodeService(nodes NodeRepository) *NodeService {
	return &NodeService{nodes: nodes}
}

func (s *NodeService) List(ctx context.Context) ([]domain.Node, error) {
	return s.nodes.ListNodes(ctx)
}

// Remove refuses the App Node, the Node Pantalan is installed on.
func (s *NodeService) Remove(ctx context.Context, id string) error {
	n, err := s.nodes.GetNode(ctx, id)
	if err != nil {
		return err
	}
	if n.Role == domain.NodeRoleApp {
		return fmt.Errorf("%w: the Node Pantalan is installed on can't be removed", domain.ErrConflict)
	}
	// shortcut: no Node can be added yet, so there is none to remove; #293 removes an added Node.
	return fmt.Errorf("%w: removing an added Node isn't supported yet", domain.ErrInvalid)
}
