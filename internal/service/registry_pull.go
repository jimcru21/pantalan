package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	pathpkg "path"
	"strings"
	"sync/atomic"

	"github.com/pantalan/pantalan/internal/domain"
)

// RegistryPull is a pull, on an added App Node, of an image a build on the
// Build Node pushed to its registry, while it runs (ADR 0019).
type RegistryPull struct {
	// Running ends when the pull does.
	Running context.Context

	node       string // the App Node's ID
	repository string // the App's, the only one it may read
	dial       func(context.Context) (net.Conn, error)
	received   atomic.Int64
}

// Dial opens a connection to the registry through the Build Node's Node
// agent, counting what it receives as the pull's.
func (p *RegistryPull) Dial(ctx context.Context) (net.Conn, error) {
	c, err := p.dial(ctx)
	if err != nil {
		return nil, err
	}
	return countedConn{Conn: c, n: &p.received}, nil
}

type countedConn struct {
	net.Conn
	n *atomic.Int64
}

func (c countedConn) Read(p []byte) (int, error) { return counted{c.Conn, c.n}.Read(p) }

// AuthorizePull is the pull running on Node n that n's request to the
// registry, method on path (decoded), is part of. ok is false when there is
// none, and the request must be refused: the registry has no auth and holds
// every App's images, so n, a ready App Node, may only read, and only the
// repository of an App it is pulling. The version check, which names no
// repository, is part of any pull on n.
func (s *NodeService) AuthorizePull(n domain.Node, method, path string) (_ *RegistryPull, ok bool) {
	if n.Role != domain.NodeRoleApp || n.State != domain.NodeReady || (method != http.MethodGet && method != http.MethodHead) {
		return nil, false
	}
	if path != registryRoot && pathpkg.Clean(path) != path { // "..", into another repository
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.pulls {
		if p.node == n.ID && (path == registryRoot || strings.HasPrefix(path, registryRoot+p.repository+"/")) {
			return p, true
		}
	}
	return nil, false
}

// registryRoot starts every path of a registry's API, and is itself its
// version check, which a client first asks whether it is one.
const registryRoot = "/v2/"

// openPull lets added App Node to pull the image of App appID from the
// registry at registry on the Build Node from's loopback, until ctx ends.
// addr is where the registry answers until then, on to's loopback.
func (s *NodeService) openPull(ctx context.Context, from, to domain.Node, registry, appID string) (p *RegistryPull, addr string, err error) {
	link, err := s.link(to.ID)
	if err != nil {
		return nil, "", ErrNotConnected
	}
	p = &RegistryPull{Running: ctx, node: to.ID, repository: imageRepository(appID), dial: func(ctx context.Context) (net.Conn, error) {
		return s.DialLoopback(ctx, from.ID, registry)
	}}
	s.mu.Lock()
	s.pulls[p] = struct{}{}
	s.mu.Unlock()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.pulls, p)
	})
	if addr, err = link.RelayRegistry(ctx); err != nil {
		return nil, "", fmt.Errorf("open a port for it there: %w", err)
	}
	return p, addr, nil
}
