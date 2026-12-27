package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"

	"github.com/pantalan/pantalan/internal/domain"
)

// Builders are the builders the Deployer builds with: once a Build Node
// is ready every build runs on it, through onBuildNode, and until then on
// the App Node Pantalan runs on, through local. A ready Build Node whose
// Node agent doesn't connect within agentReconnectWait fails the build:
// it never falls back to the App Node. Before each build there, the Build
// Node's pinned containers, when set, are put back on their pins. A build there pushes
// its image to the Build Node's registry, at registry on its loopback,
// and the App Node the image is for pulls it from there (ADR 0019).
// relay is where Pantalan relays the registry on its own Node's loopback.
func (s *NodeService) Builders(local, onBuildNode map[domain.BuildType]Builder, registry, relay string) map[domain.BuildType]Builder {
	out := map[domain.BuildType]Builder{}
	for t, b := range local {
		out[t] = whereBuilt{nodes: s, local: b, onBuildNode: onBuildNode[t], registry: registry, relay: relay}
	}
	return out
}

// whereBuilt builds on the Build Node once it is ready.
type whereBuilt struct {
	nodes              *NodeService
	local, onBuildNode Builder
	registry, relay    string
}

func (b whereBuilt) Build(ctx context.Context, req BuildRequest) error {
	nodes, err := b.nodes.List(ctx)
	if err != nil {
		return err
	}
	n, ok := buildNodeIn(nodes)
	if b.nodes.recoveryLink && ok && (n.State != domain.NodeReady || b.onBuildNode == nil || b.relay == "") {
		return recoveryBlocked("the configured Build Node cannot build in Recovery Mode; Pantalan will not switch the build to another Node")
	}
	if !ok || n.State != domain.NodeReady || b.onBuildNode == nil {
		name := req.Node.Name
		if req.Node.Added() {
			name = "running Pantalan"
			if len(nodes) > 0 && nodes[0].ID == domain.FirstNodeID && nodes[0].Name != "" {
				name = nodes[0].Name
			}
		}
		logBuildMode(req, "App Node", name)
		if req.Node.Added() {
			err = req.turns.stageLocal(ctx, name, req.Image)
		} else {
			err = req.turns.AppNode(ctx, req.Node)
		}
		if err != nil {
			return err
		}
		return b.local.Build(ctx, req)
	}
	name := n.Name
	if err := b.nodes.awaitAgent(ctx, n.ID, "the Build Node "+name, req.Logs); err != nil {
		return fmt.Errorf("the Build Node %s can't be reached: %w. Nothing was built on the App Node", name, err)
	}
	done, err := req.turns.Build(ctx, n, func() error { return b.toPins(ctx, n, req.Logs) })
	if err != nil {
		return err
	}
	defer done()
	logBuildMode(req, "Build Node", name)
	end := b.nodes.measure()
	pushed := req
	pushed.Image = b.relay + "/" + req.Image
	err = b.onBuildNode.Build(ctx, pushed)
	fmt.Fprintf(req.Logs, "==> the build on the Build Node %s moved %s\n", name, end())
	if err != nil {
		return err
	}
	if err := b.pull(ctx, n, req, req.Image); err != nil {
		return err
	}
	if req.pulled != nil {
		// Pull may report a manifest from another repository on the same image.
		// Use the original build tag for transport only, verified by image ID.
		req.pulled(req.Image)
	}
	return nil
}

// GitImageRecovery pulls an already-built Git image through the same
// App-scoped registry relay as a regular Build Node deployment. It tries
// recorded refs in order, until verify accepts a pull.
func (s *NodeService) GitImageRecovery(registry, relay string) func(context.Context, BuildRequest, []string, func(string) error) error {
	b := whereBuilt{nodes: s, registry: registry, relay: relay}
	return func(ctx context.Context, req BuildRequest, refs []string, verify func(string) error) error {
		n, ok, err := s.buildNode(ctx)
		if err != nil {
			return err
		}
		if !ok || n.State != domain.NodeReady || registry == "" || relay == "" {
			return fmt.Errorf("no Build Node registry is available")
		}
		if err := s.awaitAgent(ctx, n.ID, "the Build Node "+n.Name, req.Logs); err != nil {
			return fmt.Errorf("the Build Node %s can't be reached: %w", n.Name, err)
		}
		done, err := req.turns.Build(ctx, n, nil)
		if err != nil {
			return err
		}
		defer done()
		repository := imageRepository(req.AppID)
		var lastErr error
		for _, ref := range refs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if domain.ImageName(ref) != repository {
				continue
			}
			err := b.pull(ctx, n, req, ref)
			if err == nil {
				err = verify(ref)
				if err == nil {
					return nil
				}
			}
			fmt.Fprintf(req.Logs, "==> registry recovery from %s failed: %v\n", ref, err)
			lastErr = err
		}
		if lastErr == nil {
			return fmt.Errorf("no Build Node registry reference is known for this image")
		}
		return lastErr
	}
}

func logBuildMode(req BuildRequest, role, name string) {
	mode := "allowed"
	if req.NoCache {
		mode = "bypassed"
	}
	fmt.Fprintf(req.Logs, "==> building on the %s %s (cached build layers: %s)\n", role, name, mode)
}

// toPins puts the Build Node n's pinned containers, when set, back on their
// pins.
func (b whereBuilt) toPins(ctx context.Context, n domain.Node, logs io.Writer) error {
	if b.nodes.pinned == nil {
		return nil
	}
	if err := b.nodes.toPins(ctx, n.ID, func() {
		fmt.Fprintf(logs, "==> bringing BuildKit and the registry on the Build Node %s to Pantalan's versions, once the builds running there end\n", n.Name)
	}); err != nil {
		return fmt.Errorf("bringing BuildKit and the registry on the Build Node %s to Pantalan's versions: %w", n.Name, err)
	}
	return nil
}

// pull pulls image from the Build Node registry into req.Image on the App Node,
// logging how long the pull took and what crossed the Node agent's link.
func (b whereBuilt) pull(ctx context.Context, from domain.Node, req BuildRequest, image string) error {
	what := fmt.Sprintf("the image from the Build Node %s's registry", from.Name)
	// Pantalan's Node pulls through its relay. Those pulls run one at a
	// time, as its Runtime pulls, so the bytes are the pull's own.
	addr, received := b.relay, &b.nodes.registryReceived
	there := "the App Node " + req.Node.Name
	if req.Node.Added() {
		what += " on " + there
	}
	if err := req.turns.AppNode(ctx, req.Node); err != nil {
		return fmt.Errorf("pull %s: %w", what, err)
	}
	if req.Node.Added() {
		if err := b.nodes.awaitAgent(ctx, req.Node.ID, there, req.Logs); err != nil {
			return fmt.Errorf("pull %s: %w", what, err)
		}
		running, ended := context.WithCancel(ctx)
		defer ended()
		p, at, err := b.nodes.openPull(running, from, req.Node, b.registry, req.AppID)
		if err != nil {
			return fmt.Errorf("pull %s: %w", what, err)
		}
		addr, received = at, &p.received
	}
	fmt.Fprintf(req.Logs, "==> pulling %s\n", what)
	start, before := time.Now(), received.Load()
	ref := addr + "/" + image
	release := b.nodes.turns.needImage(req.Node.ID, ref)
	_, err := req.Runtime.Pull(ctx, ref, RegistryLogin{}, req.Image, req.Logs)
	release()
	if err != nil {
		return fmt.Errorf("pull %s: %w", what, err)
	}
	fmt.Fprintf(req.Logs, "==> pulling %s took %s: %s\n", what,
		time.Since(start).Round(100*time.Millisecond), humanize.Bytes(uint64(received.Load()-before)))
	return nil
}

// measure starts measuring a build on the Build Node. end says the
// bytes it sent to and received from the Build Node's Docker, which cross the Node agent's link. Connections
// aren't tied to a build, so those of builds that overlapped it count
// too, and end says so.
func (s *NodeService) measure() (end func() string) {
	sent, received := s.linkSent.Load(), s.linkReceived.Load()
	s.mu.Lock()
	overlapped := s.buildsRunning > 0
	s.buildsRunning++
	s.buildsStarted++
	started := s.buildsStarted
	s.mu.Unlock()
	return func() string {
		s.mu.Lock()
		s.buildsRunning--
		overlapped = overlapped || s.buildsStarted > started
		s.mu.Unlock()
		line := fmt.Sprintf("%s to it and %s from it",
			humanize.Bytes(uint64(s.linkSent.Load()-sent)), humanize.Bytes(uint64(s.linkReceived.Load()-received)))
		if overlapped {
			line += " (shared with other builds on the Build Node at the time)"
		}
		return line
	}
}

// awaitAgent waits until Node id's Node agent, what's, is connected and
// runs Pantalan's version, saying in logs what it waits for. err is why it
// can't be reached when it doesn't come to that.
func (s *NodeService) awaitAgent(ctx context.Context, id, what string, logs io.Writer) error {
	err := s.awaitConnected(ctx, id, func() {
		fmt.Fprintf(logs, "==> waiting for %s's Node agent to connect\n", what)
	})
	if err == nil {
		err = s.onPantalansVersion(ctx, id, func() {
			fmt.Fprintf(logs, "==> waiting for %s's Node agent to replace itself with Pantalan's version\n", what)
		})
	}
	if err == nil && !s.Connected(id) {
		err = ErrNotConnected
	}
	return err
}

// agentReconnectWait is how long a Deployment, its build or the pull of its
// image waits for a Node's Node agent to connect: one reconnects by itself
// within 30 s, as after Pantalan restarts.
const agentReconnectWait = 30 * time.Second

// awaitConnected waits up to agentReconnectWait for Node id's Node agent to
// connect, having called waiting once if it isn't, unless it is replacing
// itself. err is ErrNotConnected when it doesn't, or ctx's when ctx ends
// first.
func (s *NodeService) awaitConnected(ctx context.Context, id string, waiting func()) error {
	var deadline <-chan time.Time
	for {
		s.mu.Lock()
		_, ok := s.links[id]
		replacing := s.replacing[id] != nil // onPantalansVersion's to wait for
		changed := s.changed
		s.mu.Unlock()
		if ok || replacing {
			return nil
		}
		if deadline == nil {
			deadline = s.agents.After(agentReconnectWait)
			waiting()
		}
		select {
		case <-changed: // Connect wakes it, through versionLocked
		case <-deadline:
			return ErrNotConnected
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ErrNotConnected is a Node whose Node agent isn't connected.
var ErrNotConnected = errors.New("its Node agent isn't connected")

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
	s.serveDocker(ctx, ln, log, s.DialBuildNode, &s.linkSent, &s.linkReceived)
}

// ServeBuildNodeRegistry relays the Build Node's registry, at registry
// on its loopback, on ln, a listener on the App Node's loopback, until
// ctx ends: each connection is piped to one opened through the Build
// Node's Node agent, as ServeBuildNodeDocker pipes its Docker's.
func (s *NodeService) ServeBuildNodeRegistry(ctx context.Context, ln net.Listener, registry string, log *slog.Logger) {
	_, port, err := net.SplitHostPort(registry)
	if err != nil {
		log.Error("relay the Build Node's registry", "err", err)
		return
	}
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		n, ok, err := s.buildNode(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("there is no Build Node")
		}
		link, err := s.link(n.ID)
		if err != nil {
			return nil, err
		}
		return link.DialLoopback(ctx, port)
	}
	s.serveDocker(ctx, ln, log, dial, new(atomic.Int64), &s.registryReceived)
}

// ServeDocker serves added App Node id's Docker on ln, as
// ServeBuildNodeDocker serves the Build Node's: its Runtime points the
// docker CLI at it.
func (s *NodeService) ServeDocker(ctx context.Context, id string, ln net.Listener, log *slog.Logger) {
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) { return s.DialDocker(ctx, id) }
	s.serveDocker(ctx, ln, log, dial, new(atomic.Int64), new(atomic.Int64))
}

// serveDocker pipes each connection to ln to one dial opens, counting
// the bytes sent and received.
func (s *NodeService) serveDocker(ctx context.Context, ln net.Listener, log *slog.Logger, dial func(context.Context) (io.ReadWriteCloser, error), sent, received *atomic.Int64) {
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
			node, err := dial(ctx)
			if err != nil {
				log.Warn("can't reach a Node through its Node agent", "err", err)
				return
			}
			defer node.Close()
			context.AfterFunc(ctx, func() { c.Close() })
			go func() {
				io.Copy(node, counted{c, sent})
				if cw, ok := node.(interface{ CloseWrite() error }); ok {
					cw.CloseWrite()
				} else {
					node.Close()
				}
			}()
			io.Copy(c, counted{node, received})
		})
	}
}

// counted adds what it reads to n before passing it on, so a build that
// has read it finds it counted.
type counted struct {
	r io.Reader
	n *atomic.Int64
}

func (c counted) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	c.n.Add(int64(k))
	return k, err
}
