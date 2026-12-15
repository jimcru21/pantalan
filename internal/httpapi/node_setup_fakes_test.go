package httpapi_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pantalan/pantalan/internal/service"
)

// fakeSSH is the network between Pantalan and the servers it adds: each
// server is reached at its host:port and answers what setup sends it as a
// server Pantalan supports would. A server whose Node agent is started
// runs the real Node agent in-process (startNodeAgent).
type fakeSSH struct {
	s *seam

	mu      sync.Mutex
	keys    int
	servers map[string]*fakeServer // by host:port
}

// pantalanVersion is the seam's Pantalan's version, which a Node agent
// runs unless a test says otherwise.
const pantalanVersion = "v1.2.0"

// fakeBinary is Pantalan's binary (binaryOf(pantalanVersion)), which
// setup copies to a server and a Node agent of another version is sent.
const fakeBinary = "the pantalan binary " + pantalanVersion

// fakeOwnBinary is Pantalan's own binary on the App Node's disk.
type fakeOwnBinary struct {
	mu      sync.Mutex
	content string
	// then is what it holds once opened, as if replaced on disk while
	// Pantalan sends it; "" leaves it as it is.
	then string
}

func (b *fakeOwnBinary) open() (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := strings.NewReader(b.content)
	if b.then != "" {
		b.content, b.then = b.then, ""
	}
	return io.NopCloser(r), nil
}

// changesOnceOpened has the binary hold then once it has been opened.
func (b *fakeOwnBinary) changesOnceOpened(then string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.then = then
}

func newFakeSSH(s *seam) *fakeSSH { return &fakeSSH{s: s, servers: map[string]*fakeServer{}} }

// fakeServer is a server Pantalan can add, as its SSH sees it.
type fakeServer struct {
	hostname, hostKey string
	// users who may sign in, and whether each is root or may sudo
	// without a password; authorized are the public keys they accept.
	users      map[string]fakeUser
	authorized []string
	// dockerRefusal, when set, is the installer's refusal of the
	// server's Docker; failing names a command that fails.
	dockerRefusal, failing string
	// stopsReceiving has the network drop Pantalan's binary on its way:
	// its copy is left half-written and never ends.
	stopsReceiving bool
	// listening are the processes listening on its TCP ports, by port.
	listening map[int]string

	mu    sync.Mutex
	files map[string]string
	// confs is every Node agent's settings setup wrote, in order.
	confs []string
	// commands are what ran, as the user ran them.
	commands []string
	agent    *fakeNodeAgent
	// docker is the server's Docker, which its Node agent serves; nil
	// is a Docker it can't reach.
	docker *fakeNodeDocker
}

type fakeUser struct{ root, sudo bool }

// server is a bare server at addr whose root accepts Pantalan's key
// (publicKey, as GET /api/v1/nodes/new shows it).
func (f *fakeSSH) server(addr, hostname, publicKey string) *fakeServer {
	f.mu.Lock()
	defer f.mu.Unlock()
	srv := &fakeServer{
		hostname: hostname, hostKey: "SHA256:" + hostname + "-host-key",
		users:      map[string]fakeUser{"root": {root: true}, "alice": {sudo: true}, "bob": {}},
		authorized: []string{publicKey},
		files:      map[string]string{},
		docker:     newFakeNodeDocker(f.s.t),
	}
	f.servers[addr] = srv
	return srv
}

// alsoAt makes srv reachable at addr too.
func (f *fakeSSH) alsoAt(addr string, srv *fakeServer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.servers[addr] = srv
}

func (f *fakeSSH) NewKey() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys++
	return fmt.Appendf(nil, "private-key-%d", f.keys), nil
}

// PublicKey reads Pantalan's keys (NewKey) and pasted ones (pastedKey);
// a pasted key with "encrypted" in it has a passphrase.
func (f *fakeSSH) PublicKey(key []byte) (string, error) {
	k := string(key)
	switch {
	case strings.Contains(k, "encrypted"):
		return "", fmt.Errorf("parse the key: %w", service.ErrSSHKeyPassphrase)
	case !strings.HasPrefix(k, "private-key-") && !strings.Contains(k, "PRIVATE KEY"):
		return "", errors.New("ssh: no key found")
	}
	return "ssh-ed25519 PUBLIC-" + k + " pantalan", nil
}

func (f *fakeSSH) Dial(_ context.Context, addr, user string, key []byte) (service.SSHSession, error) {
	f.mu.Lock()
	srv := f.servers[addr]
	f.mu.Unlock()
	if srv == nil {
		return nil, fmt.Errorf("dial tcp %s: connect: connection refused", addr)
	}
	public, _ := f.PublicKey(key)
	u, ok := srv.users[user]
	if !ok || !slices.Contains(srv.authorized, public) {
		return nil, service.ErrSSHKeyRefused
	}
	return &fakeSession{f: f, srv: srv, user: u}, nil
}

type fakeSession struct {
	f      *fakeSSH
	srv    *fakeServer
	user   fakeUser
	closed atomic.Bool
}

func (c *fakeSession) HostKey() string { return c.srv.hostKey }
func (c *fakeSession) Close() error    { c.closed.Store(true); return nil }

// The files setup writes on a server.
const (
	agentBinary = "/usr/local/bin/pantalan"
	agentConfig = "/etc/pantalan/agent.conf"
	agentUnit   = "/etc/systemd/system/pantalan-agent.service"
)

func (c *fakeSession) Run(ctx context.Context, cmd string, stdin io.Reader, out io.Writer) error {
	if c.closed.Load() {
		return errors.New("ssh: the connection is closed")
	}
	srv := c.srv
	srv.mu.Lock()
	srv.commands = append(srv.commands, cmd)
	srv.mu.Unlock()
	if srv.stopsReceiving && strings.Contains(cmd, "cat > "+agentBinary) {
		srv.mu.Lock()
		srv.files[agentBinary] = "" // half-written
		srv.mu.Unlock()
		<-ctx.Done()
		c.Close() // as the SSH port does once ctx ends
		return ctx.Err()
	}
	in := ""
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		in = string(b)
	}
	if rest, ok := strings.CutPrefix(cmd, "sudo -n "); ok {
		if !c.user.sudo {
			fmt.Fprintln(out, "sudo: a password is required")
			return errors.New("Process exited with status 1")
		}
		cmd = rest
	} else if !c.user.root && cmd != "id -u" {
		fmt.Fprintln(out, "Permission denied")
		return errors.New("Process exited with status 1")
	}
	if srv.failing != "" && strings.Contains(cmd, srv.failing) {
		fmt.Fprintf(out, "%s: failed\n", srv.failing)
		return errors.New("Process exited with status 1")
	}
	switch {
	case cmd == "id -u":
		if c.user.root {
			fmt.Fprintln(out, "0")
		} else {
			fmt.Fprintln(out, "1000")
		}
	case cmd == "true":
	case cmd == "cat "+agentConfig:
		conf, ok := srv.file(agentConfig)
		if !ok {
			fmt.Fprintf(out, "cat: %s: No such file or directory\n", agentConfig)
			return errors.New("Process exited with status 1")
		}
		fmt.Fprint(out, conf)
	case cmd == "sh -s" && strings.Contains(in, "prepare_node"):
		if srv.dockerRefusal != "" {
			fmt.Fprintln(out, "pantalan-install: "+srv.dockerRefusal)
			return errors.New("Process exited with status 1")
		}
		if strings.HasSuffix(strings.TrimSpace(in), " 'app'") { // an App Node's proxy needs 80 and 443
			for _, port := range []int{80, 443} {
				if holder := srv.listening[port]; holder != "" {
					fmt.Fprintf(out, "pantalan-install: port %d is in use by %s, and an App Node's proxy needs it\n", port, holder)
					return errors.New("Process exited with status 1")
				}
			}
		}
		fmt.Fprintln(out, "Installing Docker CE from Docker's apt repository")
	default:
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if strings.Contains(cmd, "rm -f") {
			if strings.Contains(cmd, "disable --now pantalan-agent") && srv.agent != nil {
				srv.agent.stop()
				srv.agent = nil
			}
			for _, path := range []string{agentBinary, agentConfig, agentUnit} {
				if strings.Contains(cmd, "rm -f "+path) || strings.Contains(cmd, " "+path+" ") {
					delete(srv.files, path)
				}
			}
			return nil
		}
		for _, path := range []string{agentBinary, agentConfig, agentUnit} {
			if strings.Contains(cmd, "cat > "+path) {
				srv.files[path] = in
				if path == agentConfig {
					srv.confs = append(srv.confs, in)
				}
			}
		}
		if strings.Contains(cmd, "restart pantalan-agent.service") {
			if srv.agent != nil {
				srv.agent.stop()
			}
			conf := map[string]string{}
			sc := bufio.NewScanner(strings.NewReader(srv.files[agentConfig]))
			for sc.Scan() {
				k, v, _ := strings.Cut(sc.Text(), "=")
				conf[k] = v
			}
			opts := []agentOption{toServer(conf["server"]), withKeyPin(conf["dashboard-key"])}
			if srv.docker != nil {
				opts = append(opts, withDocker(srv.docker.socket))
			}
			srv.agent = c.f.s.startNodeAgent(conf["secret"], srv.hostname, opts...)
		}
	}
	return nil
}

// file is what setup left at path on the server, and whether it is there.
func (srv *fakeServer) file(path string) (string, bool) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	data, ok := srv.files[path]
	return data, ok
}

// nodeAgent is the Node agent running on the server, nil when none is.
func (srv *fakeServer) nodeAgent() *fakeNodeAgent {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return srv.agent
}

// paths are the files setup left on the server.
func (srv *fakeServer) paths() []string {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return slices.Sorted(maps.Keys(srv.files))
}

func (srv *fakeServer) ran() []string {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return slices.Clone(srv.commands)
}
