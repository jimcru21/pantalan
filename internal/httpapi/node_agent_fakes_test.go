package httpapi_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/proxy"
)

// fakeNodeAgent is an added Node's real Node agent, run in-process on a
// fake machine: its hostname is in a proc dir in a temp dir, its host
// readings and Docker are fakes, and the network between it and Pantalan
// is the test's to cut.
type fakeNodeAgent struct {
	t *testing.T
	// host and docker are the machine's, read for its Usage.
	host   *fakeHost
	docker *fakeDocker
	// retry lets the agent's next reconnect attempt go ahead.
	retry chan time.Time
	log   *lockedBuffer
	// stop stops the agent, as stopping its service does.
	stop func()
	// removed is closed once the agent has taken itself off its machine.
	removed chan struct{}
	// executable is the agent's own binary on its machine.
	executable string
	// packages are the machine's, which Docker's upgrade upgrades.
	packages *fakePackages
	// publicIP is the Public IP the agent finds its machine has.
	publicIP *fakePublicIP
	// certs are the certificate authorities and files on its machine,
	// and health the health check of the containers there.
	certs  *fakeCertificates
	health *fakeHealth
	// ufw is its machine's.
	ufw *fakeUFW

	mu    sync.Mutex
	conns []net.Conn // every connection it dialled
	// proxy is the proxy its Node agent runs now: each start has its own.
	proxy *proxy.Proxy
	// kill stops the Node agent running now; killed has it start again.
	kill   func()
	killed chan struct{}
}

// restartProcess kills the Node agent and starts it again, as systemd
// does: what it kept in memory is gone, what is on its machine stays.
func (fa *fakeNodeAgent) restartProcess() {
	fa.t.Helper()
	fa.killed <- struct{}{}
	fa.mu.Lock()
	kill, before := fa.kill, fa.proxy
	fa.mu.Unlock()
	kill()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		fa.mu.Lock()
		started := fa.proxy != before
		fa.mu.Unlock()
		if started {
			return
		}
		if time.Now().After(deadline) {
			fa.t.Fatal("the Node agent never started again")
		}
	}
}

// proxied is what the agent's proxy answered.
type proxied struct {
	status                     int
	location, body, retryAfter string
}

// request sends GET / for host to the agent's proxy, as a visitor
// whose DNS points host at its machine does.
func (fa *fakeNodeAgent) request(host string) proxied {
	return fa.requestFrom(host, "192.0.2.1:1234")
}

func (fa *fakeNodeAgent) requestFrom(host, addr string) proxied {
	return fa.requestAt(host, "/", addr)
}

func (fa *fakeNodeAgent) requestAt(host, target, addr string) proxied {
	fa.mu.Lock()
	p := fa.proxy
	fa.mu.Unlock()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://"+host+target, nil)
	req.RemoteAddr = addr
	p.ServeHTTP(rec, req)
	return proxied{status: rec.Code, location: rec.Header().Get("Location"), body: rec.Body.String(), retryAfter: rec.Header().Get("Retry-After")}
}

// agentOption changes the agent before it starts.
type agentOption func(*nodelink.Agent)

// toServer points the agent at addr instead of the seam's server.
func toServer(addr string) agentOption {
	return func(a *nodelink.Agent) { a.Server = addr }
}

// pinning has the agent trust the key of cert instead of the seam's.
func pinning(cert *x509.Certificate) agentOption {
	return withKeyPin(dashtls.KeyPin(cert))
}

// withKeyPin has the agent trust the key pin, as dashtls.KeyPin gives it.
func withKeyPin(pin string) agentOption {
	return func(a *nodelink.Agent) { a.Trusts = trusting(pin) }
}

// trusting trusts the certificates of the key pin, as dashtls.KeyPin
// gives it, as `pantalan agent` does.
func trusting(pin string) func(*x509.Certificate) bool {
	return func(cert *x509.Certificate) bool { return dashtls.KeyPin(cert) == pin }
}

// running has the agent run version, from that version's binary,
// instead of Pantalan's.
func running(version string) agentOption {
	return func(a *nodelink.Agent) { a.Version = version }
}

// restartHeld holds the agent's restart into a binary it replaced
// itself with until gate closes.
func restartHeld(gate <-chan struct{}) agentOption {
	return func(a *nodelink.Agent) {
		restart := a.Restart
		a.Restart = func() {
			<-gate
			restart()
		}
	}
}

// binaryOf is the pantalan binary of version: what it holds is all a
// fake machine needs to tell which version it runs.
func binaryOf(version string) string { return "the pantalan binary " + version }

// withDocker gives the agent's machine the Docker listening at socket.
func withDocker(socket string) agentOption {
	return func(a *nodelink.Agent) { a.DockerSocket = socket }
}

// startNodeAgent runs the Node agent of the Node whose secret is secret,
// on a machine named hostname, until the test ends. It runs Pantalan's
// version unless an option says otherwise; once it has replaced its
// binary it restarts into it, as exec'ing it would.
func (s *seam) startNodeAgent(secret, hostname string, opts ...agentOption) *fakeNodeAgent {
	s.t.Helper()
	machine := s.t.TempDir()
	proc := filepath.Join(machine, "proc")
	if err := os.MkdirAll(filepath.Join(proc, "sys", "kernel"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "sys", "kernel", "hostname"), []byte(hostname+"\n"), 0o644); err != nil {
		s.t.Fatal(err)
	}
	fa := &fakeNodeAgent{t: s.t, host: &fakeHost{}, docker: &fakeDocker{clock: s.clock}, retry: make(chan time.Time), log: &lockedBuffer{}, removed: make(chan struct{}), executable: filepath.Join(machine, "pantalan"), packages: &fakePackages{}, publicIP: &fakePublicIP{}, certs: newFakeCertificates(s.t), health: &fakeHealth{}, ufw: newFakeUFW(), killed: make(chan struct{}, 1)}
	fa.host.set(nodeinfo.Snapshot{History: []nodeinfo.Sample{sample(30, true, 6)}}) // healthy
	// Its role, which setup writes to its file; none with a secret no Node has.
	sum := sha256.Sum256([]byte(secret))
	node, err := s.store.NodeBySecret(s.t.Context(), hex.EncodeToString(sum[:]))
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		s.t.Fatal(err)
	}
	restarted := make(chan struct{}, 1)
	// agent is the Node agent as it starts from its binary, of version
	// ("" for its first start).
	agent := func(version string) *nodelink.Agent {
		a := &nodelink.Agent{
			Version:      pantalanVersion,
			Executable:   fa.executable,
			Restart:      func() { restarted <- struct{}{} },
			Server:       s.srv.Listener.Addr().String(),
			Secret:       secret,
			Trusts:       trusting(dashtls.KeyPin(s.srv.Certificate())),
			ProcRoot:     proc,
			DockerSocket: filepath.Join(proc, "no-docker.sock"),
			Node:         &nodeinfo.AgentReader{Host: fa.host, Docker: fa.docker, PublicIP: fa.publicIP, Now: s.clock.Now},
			Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				if err == nil {
					fa.mu.Lock()
					fa.conns = append(fa.conns, c)
					fa.mu.Unlock()
				}
				return c, err
			},
			Backoff:       func(time.Duration) <-chan time.Time { return fa.retry },
			Log:           slog.New(slog.NewTextHandler(fa.log, nil)),
			UpgradeDocker: func(ctx context.Context) error { return fa.packages.upgradeDocker(ctx, fa.docker) },
			Firewall:      &firewall.Firewall{UFW: fa.ufw, Docker: fa.docker, Required: firewall.RolePorts(node.Role), Lock: filepath.Join(machine, "firewall.lock")},
			SSHStatus:     agentSSHStatus(node.Role),
			// The agent runs on until the test ends: stopped at once, it
			// can cut off the last bytes of the build it waited for.
			Remove: func() error {
				close(fa.removed)
				return nil
			},
		}
		a.Certificates, a.Health = fa.certs, fa.health
		fa.mu.Lock()
		fa.proxy = proxy.New(slog.New(slog.DiscardHandler), a.HasCertificate)
		fa.proxy.PersistAppBans(filepath.Join(machine, "app-bans"))
		a.Proxy = fa.proxy
		fa.mu.Unlock()
		for _, opt := range opts {
			opt(a)
		}
		if version != "" {
			a.Version = version
		}
		return a
	}
	a := agent("")
	if err := os.WriteFile(fa.executable, []byte(binaryOf(a.Version)), 0o755); err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			run, kill := context.WithCancel(ctx)
			fa.mu.Lock()
			fa.kill = kill
			fa.mu.Unlock()
			a.Run(run)
			kill()
			select {
			case <-restarted:
				bin, _ := os.ReadFile(fa.executable)
				a = agent(strings.TrimPrefix(string(bin), binaryOf("")))
			case <-fa.killed:
				a = agent(a.Version)
			default:
				return
			}
		}
	}()
	fa.stop = func() {
		cancel()
		<-done
	}
	s.t.Cleanup(fa.stop)
	return fa
}

// binary is the agent's own binary on its machine.
func (fa *fakeNodeAgent) binary() string {
	b, err := os.ReadFile(fa.executable)
	if err != nil {
		fa.t.Fatal(err)
	}
	return string(b)
}

// waitBinary waits until the agent's binary on its machine is want.
func (fa *fakeNodeAgent) waitBinary(want string) {
	fa.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); fa.binary() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			fa.t.Fatalf("the Node agent's binary is %q, want %q", fa.binary(), want)
		}
	}
}

// waitConnectedAs waits until the agent has connected running version.
func (fa *fakeNodeAgent) waitConnectedAs(version string) {
	fa.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(fa.log.String(), `msg="connected to Pantalan"`) || !strings.Contains(fa.log.String(), "version="+version); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			fa.t.Fatalf("the Node agent never connected running %s:\n%s", version, fa.log.String())
		}
	}
}

// fakePackages are an added Node's apt packages: upgrading Docker's
// takes its Docker to the version upgradeTo set, or fails as failWith
// set; while held, an upgrade waits to be let go.
type fakePackages struct {
	mu       sync.Mutex
	next     string
	fail     error
	held     *heldUpgrade
	upgrades int
}

// heldUpgrade is an upgrade of Docker's packages a test holds.
type heldUpgrade struct {
	began   chan struct{}
	release chan struct{}
}

func (p *fakePackages) upgradeDocker(ctx context.Context, docker *fakeDocker) error {
	p.mu.Lock()
	p.upgrades++
	next, fail, held := p.next, p.fail, p.held
	p.mu.Unlock()
	if held != nil {
		held.began <- struct{}{}
		select {
		case <-held.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail != nil {
		return fail
	}
	docker.change(func(d *fakeDocker) { d.summary.Info.ServerVersion = next })
	return nil
}

// upgradeTo makes an upgrade of Docker's packages take Docker to version.
func (p *fakePackages) upgradeTo(version string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next = version
}

// failWith makes an upgrade of Docker's packages fail with err.
func (p *fakePackages) failWith(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = err
}

// hold holds every upgrade from now on until the test lets it go.
func (p *fakePackages) hold() *heldUpgrade {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = &heldUpgrade{began: make(chan struct{}, 4), release: make(chan struct{})}
	return p.held
}

// waitBegan waits until a held upgrade has begun.
func (u *heldUpgrade) waitBegan(t *testing.T) {
	t.Helper()
	select {
	case <-u.began:
	case <-time.After(5 * time.Second):
		t.Fatal("Docker's upgrade never began")
	}
}

// upgraded is how many times Docker's packages were upgraded.
func (p *fakePackages) upgraded() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.upgrades
}

// cut drops every connection the agent has open, as a network failure
// would.
func (fa *fakeNodeAgent) cut() {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	for _, c := range fa.conns {
		c.Close()
	}
}

// reconnect lets the agent try to connect again, once it is waiting to.
func (fa *fakeNodeAgent) reconnect() {
	fa.t.Helper()
	select {
	case fa.retry <- time.Time{}:
	case <-time.After(5 * time.Second):
		fa.t.Fatal("the Node agent never waited to reconnect")
	}
}

// wantRemoved waits until the agent has taken itself off its machine.
func (fa *fakeNodeAgent) wantRemoved() {
	fa.t.Helper()
	select {
	case <-fa.removed:
	case <-time.After(5 * time.Second):
		fa.t.Fatal("the Node agent never took itself off its machine")
	}
}

// dialled is how many connections the agent has opened.
func (fa *fakeNodeAgent) dialled() int {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	return len(fa.conns)
}

// addBuildNode stores a ready Build Node, as setup leaves one, and
// returns its ID and the secret its Node agent proves itself with, kept
// as its SHA-256 as Pantalan keeps it.
func (s *seam) addBuildNode() (id, secret string) {
	s.t.Helper()
	return s.addNodeOf(domain.NodeRoleBuild)
}

// addAppNode stores a ready added App Node, as addBuildNode stores a
// Build Node.
func (s *seam) addAppNode() (id, secret string) {
	s.t.Helper()
	return s.addNodeOf(domain.NodeRoleApp)
}

func (s *seam) addNodeOf(role domain.NodeRole) (id, secret string) {
	s.t.Helper()
	secret = rand.Text()
	sum := sha256.Sum256([]byte(secret))
	n := domain.Node{ID: domain.NewID(), Role: role, State: domain.NodeReady}
	if err := s.store.AddNode(s.t.Context(), n, hex.EncodeToString(sum[:])); err != nil {
		s.t.Fatalf("add a Node: %v", err)
	}
	return n.ID, secret
}

// shortDir is a new temp dir with a path short enough for a unix socket.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// fakeNodeDocker is an added Node's Docker: each connection echoes what
// it gets, as it gets it, and says bye when its writer half-closes.
type fakeNodeDocker struct {
	socket string
	ended  atomic.Int32 // connections that have ended
	got    lockedBuffer // what every connection sent it
}

func newFakeNodeDocker(t *testing.T) *fakeNodeDocker {
	t.Helper()
	d := &fakeNodeDocker{socket: filepath.Join(shortDir(t), "docker.sock")}
	ln, err := net.Listen("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer d.ended.Add(1)
				defer c.Close()
				if _, err := io.Copy(c, io.TeeReader(c, &d.got)); err == nil {
					io.WriteString(c, "bye\n")
				}
			}()
		}
	}()
	return d
}

// received is what the Node's Docker has been sent so far.
func (d *fakeNodeDocker) received() string { return d.got.String() }

// waitBuilds waits until the Node's Docker has been sent n builds.
func (d *fakeNodeDocker) waitBuilds(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); strings.Count(d.received(), "build ") < n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the Node's Docker got %q, want %d builds", d.received(), n)
		}
	}
}

// waitEnded waits until n connections have ended.
func (d *fakeNodeDocker) waitEnded(t *testing.T, n int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); d.ended.Load() < n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections to the Node's Docker ended, want %d", d.ended.Load(), n)
		}
	}
}
