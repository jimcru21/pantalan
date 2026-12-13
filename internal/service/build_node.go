package service

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// Builders are the builders the Deployer builds with: once a Build Node
// is ready every build runs on it, through onBuildNode, and until then on
// the App Node, through local. A ready Build Node whose Node agent isn't
// connected fails the build: it never falls back to the App Node.
func (s *NodeService) Builders(local, onBuildNode map[domain.BuildType]Builder) map[domain.BuildType]Builder {
	out := map[domain.BuildType]Builder{}
	for t, b := range local {
		out[t] = whereBuilt{nodes: s, local: b, onBuildNode: onBuildNode[t]}
	}
	return out
}

// whereBuilt builds on the Build Node once it is ready.
type whereBuilt struct {
	nodes              *NodeService
	local, onBuildNode Builder
}

func (b whereBuilt) Build(ctx context.Context, req BuildRequest) error {
	n, ok, err := b.nodes.buildNode(ctx)
	if err != nil {
		return err
	}
	if !ok || n.State != domain.NodeReady || b.onBuildNode == nil {
		return b.local.Build(ctx, req)
	}
	name := nodeName(n)
	if err := b.nodes.onPantalansVersion(ctx, n.ID, func() {
		fmt.Fprintf(req.Logs, "==> waiting for the Build Node %s's Node agent to replace itself with Pantalan's version\n", name)
	}); err != nil {
		return fmt.Errorf("the Build Node %s can't be reached: %w. Nothing was built on the App Node", name, err)
	}
	if !b.nodes.Connected(n.ID) {
		return fmt.Errorf("the Build Node %s can't be reached: its Node agent isn't connected. Nothing was built on the App Node", name)
	}
	done, err := b.nodes.startBuild(ctx, n.ID, req.Logs)
	if err != nil {
		return err
	}
	defer done()
	fmt.Fprintf(req.Logs, "==> building on the Build Node %s\n", name)
	return b.onBuildNode.Build(ctx, req)
}

// buildNode is the Build Node, whatever its state; ok is false when
// there is none.
func (s *NodeService) buildNode(ctx context.Context) (n domain.Node, ok bool, err error) {
	nodes, err := s.nodes.ListNodes(ctx)
	if err != nil {
		return domain.Node{}, false, err
	}
	n, ok = buildNodeIn(nodes)
	return n, ok, nil
}

// buildNodeIn is the Build Node among nodes; ok is false when there is
// none.
func buildNodeIn(nodes []domain.Node) (n domain.Node, ok bool) {
	i := slices.IndexFunc(nodes, func(n domain.Node) bool { return n.Role == domain.NodeRoleBuild })
	if i < 0 {
		return domain.Node{}, false
	}
	return nodes[i], true
}

// DialBuildNode opens a connection to the Build Node's Docker through
// its Node agent, for a build that runs there; see NodeLink.
func (s *NodeService) DialBuildNode(ctx context.Context) (io.ReadWriteCloser, error) {
	n, ok, err := s.buildNode(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("there is no Build Node")
	}
	return s.DialDocker(ctx, n.ID)
}

// ServeBuildNodeDocker serves the Build Node's Docker on ln, a unix
// socket on the App Node that only Pantalan's user can open, until ctx
// ends: the builders that build on the Build Node point buildx at it.
// Each connection is piped, both ways and half-closes passed on, to one
// opened through the Build Node's Node agent; when either end closes it,
// or ctx ends, both do, so a build stopped here stops there.
func (s *NodeService) ServeBuildNodeDocker(ctx context.Context, ln net.Listener, log *slog.Logger) {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var conns sync.WaitGroup
	defer conns.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		conns.Go(func() {
			defer c.Close()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			node, err := s.DialBuildNode(ctx)
			if err != nil {
				log.Warn("a build can't reach the Build Node's Docker", "err", err)
				return
			}
			defer node.Close()
			context.AfterFunc(ctx, func() { c.Close() })
			go func() {
				io.Copy(node, c)
				if cw, ok := node.(interface{ CloseWrite() error }); ok {
					cw.CloseWrite()
				} else {
					node.Close()
				}
			}()
			io.Copy(c, node)
		})
	}
}

// nodeName is the name an added Node is known by: the hostname it
// reports, or the address it was added by until it has reported one.
func nodeName(n domain.Node) string {
	if n.Hostname != "" {
		return n.Hostname
	}
	return n.Address
}
