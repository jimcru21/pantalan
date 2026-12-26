package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// agentConnectWait is how long setup waits for a Node agent it started
// to connect.
const agentConnectWait = 2 * time.Minute

// The Node agent's files on a server Pantalan adds.
const (
	agentBinary = "/usr/local/bin/pantalan"
	agentConfig = "/etc/pantalan/agent.conf"
	agentUnit   = "/etc/systemd/system/pantalan-agent.service"
)

// agentUnitFile runs the Node agent as root: it holds the Node's Docker.
const agentUnitFile = `# Written by Pantalan when it added this server as a Node.
[Unit]
Description=Pantalan Node agent
Wants=network-online.target docker.service
After=network-online.target docker.service

[Service]
Type=simple
ExecStart=` + agentBinary + ` agent
Restart=always
RestartSec=2s

[Install]
WantedBy=multi-user.target
`

type NodeSetupDeps struct {
	Nodes *NodeService
	Repo  NodeRepository
	SSH   SSH
	// Binary opens Pantalan's own binary, which setup copies to the Node.
	Binary func() (io.ReadCloser, error)
	// PrepareNode is the installer's script that checks a server and
	// applies its Docker rules, for a Node of the architecture arch and
	// role (deploy.PrepareNode).
	PrepareNode func(arch, role string) string
	// DashboardKey is the Dashboard certificate's key pin
	// (dashtls.KeyPin), which the Node agent trusts Pantalan by.
	DashboardKey func() string
	// TestBuild builds on the Build Node, as builds there do; a Build
	// Node's setup ends with a small test build through it.
	TestBuild Builder
	DataDir   string // setup logs go in DataDir/node-setups
	// Notifications records a first setup that failed.
	Notifications *NotificationService
	Log           *slog.Logger
	// After times the wait for the Node agent and a stalled binary copy;
	// nil means time.After.
	After func(time.Duration) <-chan time.Time
}

// NodeSetupService adds a Build Node or an App Node: it signs in to the server over SSH
// with Pantalan's key, prepares it with the installer's rules, installs
// the Node agent and waits for it to connect. A setup leaves a ready
// Node or none.
type NodeSetupService struct {
	deps NodeSetupDeps
	ctx  context.Context // setups run until it ends

	keyMu   sync.Mutex
	mu      sync.Mutex
	running map[string]bool // Node IDs whose setup runs
	ended   map[string]bool // Node IDs whose setup has ended: whether it left them ready
	setups  sync.WaitGroup
}

// NewNodeSetupService runs setups until ctx ends; Wait waits for them.
func NewNodeSetupService(ctx context.Context, deps NodeSetupDeps) *NodeSetupService {
	if deps.After == nil {
		deps.After = time.After
	}
	return &NodeSetupService{deps: deps, ctx: ctx, running: map[string]bool{}, ended: map[string]bool{}}
}

// Wait returns once every setup has ended.
func (s *NodeSetupService) Wait() { s.setups.Wait() }

// PublicKey is Pantalan's SSH public key, made once for the whole
// install when first asked for.
func (s *NodeSetupService) PublicKey(ctx context.Context) (string, error) {
	key, err := s.key(ctx)
	if err != nil {
		return "", err
	}
	return s.deps.SSH.PublicKey(key)
}

func (s *NodeSetupService) key(ctx context.Context) ([]byte, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	key, err := s.deps.Repo.SSHKey(ctx)
	// Recovery may use restored credentials, never provision an unrelated key.
	if !errors.Is(err, domain.ErrNotFound) || s.deps.Nodes.recoveryLink {
		return key, err
	}
	if key, err = s.deps.SSH.NewKey(); err != nil {
		return nil, fmt.Errorf("make Pantalan's SSH key: %w", err)
	}
	if err := s.deps.Repo.AddSSHKey(ctx, key); err != nil {
		return nil, err
	}
	return s.deps.Repo.SSHKey(ctx)
}

// SSHKeys lists the keys setup can sign in with: Pantalan's first, then
// the ones the Admin saved, by name.
func (s *NodeSetupService) SSHKeys(ctx context.Context) ([]domain.SSHKey, error) {
	public, err := s.PublicKey(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return s.deps.Repo.SavedSSHKeys(ctx)
	}
	if err != nil {
		return nil, err
	}
	saved, err := s.deps.Repo.SavedSSHKeys(ctx)
	if err != nil {
		return nil, err
	}
	return append([]domain.SSHKey{{ID: domain.PantalanSSHKeyID, Name: pantalansKey, PublicKey: public}}, saved...), nil
}

const pantalansKey = "Pantalan's key"

// SaveSSHKey keeps private, a key with no passphrase, under name, for
// setup to sign in with when the Admin picks it.
func (s *NodeSetupService) SaveSSHKey(ctx context.Context, name string, private []byte) (domain.SSHKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.SSHKey{}, domain.InvalidField("name", "give the key a name")
	}
	public, err := s.checkKey(private)
	if err != nil {
		return domain.SSHKey{}, err
	}
	now := time.Now().UTC()
	k := domain.SSHKey{ID: domain.NewID(), Name: name, PublicKey: public, PrivateKey: private, CreatedAt: &now}
	if err := s.deps.Repo.SaveSSHKey(ctx, k); err != nil {
		return domain.SSHKey{}, err
	}
	return k, nil
}

// DeleteSSHKey deletes saved key id. Nodes set up with it keep running:
// a key is used only during setup.
func (s *NodeSetupService) DeleteSSHKey(ctx context.Context, id string) error {
	if id == domain.PantalanSSHKeyID {
		return fmt.Errorf("%w: Pantalan's own key can't be deleted", domain.ErrConflict)
	}
	return s.deps.Repo.DeleteSavedSSHKey(ctx, id)
}

// NodeRequest is the server to add as a Node of Role: where to reach it
// over SSH, and the host:port its Node agent connects to. Setup signs in
// with PrivateKey when set, the Admin's own key pasted for this setup
// only and never stored or logged; else with saved key SSHKeyID; else
// with Pantalan's. Setting a Node up again keeps its role.
type NodeRequest struct {
	Role domain.NodeRole
	domain.NodeAccess
	PrivateKey []byte
	SSHKeyID   string
}

func (r *NodeRequest) check() error {
	if r.SSHPort == 0 {
		r.SSHPort = 22
	}
	switch {
	case r.Address == "" || strings.ContainsAny(r.Address, " \t\n/@"):
		return domain.InvalidField("host", "give the server's hostname or IP address")
	case r.SSHPort < 1 || r.SSHPort > 65535:
		return domain.InvalidField("ssh_port", "give a port from 1 to 65535")
	case r.SSHUser == "" || strings.ContainsAny(r.SSHUser, " \t\n@:"):
		return domain.InvalidField("ssh_user", "give the user to sign in as")
	}
	host, port, err := net.SplitHostPort(r.AgentAddress)
	if p, perr := strconv.Atoi(port); err != nil || host == "" || strings.ContainsAny(host, " \t\r\n\x00") || perr != nil || p < 1 || p > 65535 {
		return domain.InvalidField("agent_address", "give the host and port the Node agent connects to, such as 203.0.113.7:8443")
	}
	return nil
}

// Add stores a Node that is setting up, and sets it up in the
// background; its log follows it (OpenLog). This version supports one
// Build Node, and any number of App Nodes.
func (s *NodeSetupService) Add(ctx context.Context, req NodeRequest) (domain.Node, error) {
	if req.Role != domain.NodeRoleApp && req.Role != domain.NodeRoleBuild {
		return domain.Node{}, domain.InvalidField("role", "pick the Node's role: app or build")
	}
	if err := req.check(); err != nil {
		return domain.Node{}, err
	}
	key, keyName, err := s.signInKey(ctx, req)
	if err != nil {
		return domain.Node{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nodes, err := s.deps.Repo.ListNodes(ctx)
	if err != nil {
		return domain.Node{}, err
	}
	if _, ok := buildNodeIn(nodes); ok && req.Role == domain.NodeRoleBuild {
		return domain.Node{}, fmt.Errorf("%w: this version of Pantalan supports one Build Node, and it has one", domain.ErrConflict)
	}
	n := domain.Node{ID: domain.NewID(), Role: req.Role, Name: req.Address, State: domain.NodeSettingUp, NodeAccess: req.NodeAccess}
	log, err := createFile(s.logPath(n.ID))
	if err != nil {
		return domain.Node{}, err
	}
	secret, err := s.deps.Nodes.add(ctx, n)
	if err != nil {
		log.Close()
		return domain.Node{}, err
	}
	s.running[n.ID] = true
	s.setups.Go(func() { s.setup(n, req, key, keyName, secret, log, false) })
	return n, nil
}

// Again sets added Node id up again, as Add sets a Node up, at the
// addresses in req and with a new secret, keeping the Node and its Usage.
// A failure leaves the Node as it was, with its old secret and addresses,
// and removes nothing from the server: the Node agent's old settings are
// put back.
// shortcut: a setup again cut off by a stop keeps the old secret, so the
// Node agent may be left with the new one; set it up again once more.
func (s *NodeSetupService) Again(ctx context.Context, id string, req NodeRequest) (domain.Node, error) {
	if err := req.check(); err != nil {
		return domain.Node{}, err
	}
	key, keyName, err := s.signInKey(ctx, req)
	if err != nil {
		return domain.Node{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.deps.Repo.GetNode(ctx, id)
	switch {
	case err != nil:
		return domain.Node{}, err
	case !n.Added():
		return domain.Node{}, fmt.Errorf("%w: the Node Pantalan is installed on isn't set up over SSH", domain.ErrConflict)
	case s.running[id] || n.State == domain.NodeSettingUp:
		return domain.Node{}, fmt.Errorf("%w: this Node's setup is running: wait for it to end", domain.ErrConflict)
	}
	log, err := createFile(s.logPath(id))
	if err != nil {
		return domain.Node{}, err
	}
	secret := s.deps.Nodes.newSecret(id)
	s.running[id] = true
	delete(s.ended, id)
	s.setups.Go(func() { s.setup(n, req, key, keyName, secret, log, true) })
	return n, nil
}

// signInKey is the key setup signs in with, and what the setup log calls
// it: pasted, once checked; else the saved key req names; else Pantalan's.
func (s *NodeSetupService) signInKey(ctx context.Context, req NodeRequest) ([]byte, string, error) {
	switch {
	case len(req.PrivateKey) > 0:
		_, err := s.checkKey(req.PrivateKey)
		return req.PrivateKey, "the pasted key", err
	case req.SSHKeyID != "" && req.SSHKeyID != domain.PantalanSSHKeyID:
		k, err := s.deps.Repo.SavedSSHKey(ctx, req.SSHKeyID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil, "", domain.InvalidField("ssh_key_id", "no saved SSH key has this ID: it may have been deleted, so pick another")
		}
		return k.PrivateKey, fmt.Sprintf("the SSH key %q", k.Name), err
	}
	key, err := s.key(ctx)
	return key, pantalansKey, err
}

// checkKey is the public key of private key pasted, refused as a field
// error when Pantalan can't sign in with it.
func (s *NodeSetupService) checkKey(pasted []byte) (string, error) {
	public, err := s.deps.SSH.PublicKey(pasted)
	switch {
	case errors.Is(err, ErrSSHKeyPassphrase):
		return "", domain.InvalidField("private_key", "this key is protected by a passphrase, which Pantalan can't use: paste a key with no passphrase, or use Pantalan's key")
	case err != nil:
		return "", domain.InvalidField("private_key", "this isn't an SSH private key: paste the whole private key, from its BEGIN line to its END line")
	}
	return public, nil
}

// Running reports whether Node id's setup runs.
func (s *NodeSetupService) Running(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id]
}

// Ready reports whether Node id is set up; once its setup has ended, it
// is ready or gone.
func (s *NodeSetupService) Ready(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	ready, ended := s.ended[id]
	s.mu.Unlock()
	if ended {
		return ready, nil
	}
	n, err := s.deps.Repo.GetNode(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return n.State == domain.NodeReady, err
}

// OpenLog opens Node id's setup log, which is written while it runs and
// kept after; domain.ErrNotFound when it has none.
func (s *NodeSetupService) OpenLog(id string) (*os.File, error) {
	f, err := os.Open(s.logPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("setup log of %s: %w", id, domain.ErrNotFound)
	}
	return f, err
}

// Recover deletes the Nodes whose setup a stop cut off, as a failed setup
// does, saying so in their setup logs.
func (s *NodeSetupService) Recover(ctx context.Context) error {
	nodes, err := s.deps.Repo.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.State != domain.NodeSettingUp {
			continue
		}
		if f, err := os.OpenFile(s.logPath(n.ID), os.O_APPEND|os.O_WRONLY, 0); err == nil {
			fmt.Fprintln(f, "==> Setup failed: Pantalan stopped while it ran")
			f.Close()
		}
		if err := s.deps.Repo.DeleteNode(ctx, n.ID); err != nil {
			return err
		}
		s.notifyFailed(ctx, n, "because Pantalan stopped while it ran")
	}
	return nil
}

// notifyFailed records the Notification of n's first setup failing, why
// saying how ("while signing in: ...").
func (s *NodeSetupService) notifyFailed(ctx context.Context, n domain.Node, why string) {
	subject := domain.NotificationSubject{ID: n.ID, Name: n.Name}
	as := "a Build Node"
	if n.Role == domain.NodeRoleApp {
		as = "an App Node"
	}
	if err := s.deps.Notifications.Notify(ctx, domain.NotificationNodeSetupFailed, subject, "Setting up "+subject.Name+" as "+as+" failed "+why); err != nil {
		s.deps.Log.Error("notify of a failed Node setup", "node", n.ID, "err", err)
	}
}

func (s *NodeSetupService) logPath(id string) string {
	return filepath.Join(s.deps.DataDir, "node-setups", id+".log")
}

func createFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	return os.Create(path)
}

// setupRun is one setup: its steps and what it added to the server.
type setupRun struct {
	s    *NodeSetupService
	node domain.Node
	req  NodeRequest
	key  []byte
	// keyName is what the log calls key: Pantalan's, pasted or saved.
	keyName string
	secret  string
	log     io.Writer

	// again is a setup of a Node that was set up before; oldConf is
	// its Node agent's settings before this setup wrote new ones.
	again   bool
	oldConf []byte

	conn  SSHSession
	sudo  string   // "sudo -n " when the user isn't root
	added []string // the Node agent's files setup has (maybe) written
}

// stepError is a step that failed, and why.
type stepError struct{ step, reason string }

func (e *stepError) Error() string { return e.step + ": " + e.reason }

func (s *NodeSetupService) setup(n domain.Node, req NodeRequest, key []byte, keyName, secret string, log *os.File, again bool) {
	ctx := s.ctx
	r := &setupRun{s: s, node: n, req: req, key: key, keyName: keyName, secret: secret, log: log, again: again}
	err := r.run(ctx)
	if err != nil {
		var se *stepError
		if !errors.As(err, &se) {
			se = &stepError{reason: err.Error()}
		}
		why := strings.ToLower(se.step[:1]) + se.step[1:] + ": " + se.reason
		fmt.Fprintf(log, "==> Setup failed while %s\n", why)
		if again {
			r.putBack(context.WithoutCancel(ctx))
			s.deps.Nodes.dropNewSecret(n.ID)
		} else {
			r.removeAdded(context.WithoutCancel(ctx))
			if err := s.deps.Repo.DeleteNode(context.WithoutCancel(ctx), n.ID); err != nil {
				s.deps.Log.Error("delete a Node whose setup failed", "node", n.ID, "err", err)
			}
			s.notifyFailed(context.WithoutCancel(ctx), n, "while "+why)
		}
	}
	if r.conn != nil {
		r.conn.Close()
	}
	if err := log.Close(); err != nil {
		s.deps.Log.Warn("close a setup log", "node", n.ID, "err", err)
	}
	s.mu.Lock()
	delete(s.running, n.ID)
	s.ended[n.ID] = err == nil
	s.mu.Unlock()
}

func (r *setupRun) run(ctx context.Context) error {
	for _, step := range []struct {
		name string
		do   func(context.Context) error
	}{
		{"Signing in", r.signIn},
		{"Checking the user is root or can sudo without a password", r.checkUser},
		{"Checking the server and applying the installer's Docker rules", func(ctx context.Context) error {
			return r.remote(ctx, "sh -s", strings.NewReader(r.s.deps.PrepareNode(runtime.GOARCH, string(r.node.Role))))
		}},
		{"Copying Pantalan's binary", r.copyBinary},
		{"Writing the Node's secret and address", func(ctx context.Context) error {
			if r.again {
				// Kept in memory only, never logged: it holds the old secret.
				var old bytes.Buffer
				if err := r.conn.Run(ctx, r.sudo+"cat "+agentConfig, nil, &old); err == nil {
					r.oldConf = old.Bytes()
				}
			}
			return r.writeAgentConfig(ctx)
		}},
		{"Installing and starting the Node agent", func(ctx context.Context) error {
			r.added = append(r.added, agentUnit)
			// restart, not enable --now: a Node agent already running must read its new settings.
			return r.remote(ctx, "sh -c 'cat > "+agentUnit+" && systemctl daemon-reload && systemctl enable pantalan-agent.service && systemctl restart pantalan-agent.service'", strings.NewReader(agentUnitFile))
		}},
		{"Waiting for the Node agent to connect", r.waitForAgent},
		{"Running a test build", r.testBuild}, // a Build Node's only
		{"Marking the Node ready", func(ctx context.Context) error {
			if r.again {
				n := r.node
				n.NodeAccess = r.req.NodeAccess
				return r.s.deps.Nodes.setUp(ctx, n)
			}
			return r.s.deps.Repo.SetNodeState(ctx, r.node.ID, domain.NodeReady)
		}},
	} {
		if step.name == "Running a test build" && r.node.Role != domain.NodeRoleBuild {
			continue
		}
		fmt.Fprintf(r.log, "==> %s\n", step.name)
		if err := step.do(ctx); err != nil {
			return &stepError{step: step.name, reason: err.Error()}
		}
	}
	if n, err := r.s.deps.Repo.GetNode(ctx, r.node.ID); err == nil {
		fmt.Fprintf(r.log, "%s is ready.\n", n.Name)
	}
	return nil
}

func (r *setupRun) signIn(ctx context.Context) error {
	addr := net.JoinHostPort(r.req.Address, strconv.Itoa(r.req.SSHPort))
	conn, err := r.s.deps.SSH.Dial(ctx, addr, r.req.SSHUser, r.key)
	switch {
	case errors.Is(err, ErrSSHKeyRefused) && r.keyName == pantalansKey:
		return fmt.Errorf("%s refused Pantalan's key for %s: add Pantalan's public key to %s's ~/.ssh/authorized_keys", addr, r.req.SSHUser, r.req.SSHUser)
	case errors.Is(err, ErrSSHKeyRefused):
		return fmt.Errorf("%s refused %s for %s: check its public key is in %s's ~/.ssh/authorized_keys", addr, r.keyName, r.req.SSHUser, r.req.SSHUser)
	case err != nil:
		return err
	}
	r.conn = conn
	fmt.Fprintf(r.log, "Signed in to %s as %s. The server's SSH host key fingerprint is %s.\n", addr, r.req.SSHUser, conn.HostKey())
	return nil
}

func (r *setupRun) checkUser(ctx context.Context) error {
	var uid bytes.Buffer
	if err := r.conn.Run(ctx, "id -u", nil, &uid); err != nil {
		return fmt.Errorf("id -u: %w", err)
	}
	if strings.TrimSpace(uid.String()) == "0" {
		fmt.Fprintln(r.log, "The user is root.")
		return nil
	}
	if err := r.conn.Run(ctx, "sudo -n true", nil, io.Discard); err != nil {
		return fmt.Errorf("%s is neither root nor can sudo without a password", r.req.SSHUser)
	}
	r.sudo = "sudo -n "
	fmt.Fprintf(r.log, "%s can sudo without a password; setup runs its commands with sudo.\n", r.req.SSHUser)
	return nil
}

// copyStall is how long the binary's copy may send nothing before setup
// gives up on it: a network that drops large packets stalls it for good.
const copyStall = 60 * time.Second

func (r *setupRun) copyBinary(ctx context.Context) error {
	bin, err := r.s.deps.Binary()
	if err != nil {
		return fmt.Errorf("open Pantalan's binary: %w", err)
	}
	defer bin.Close()
	r.added = append(r.added, agentBinary)
	stalled := fmt.Errorf("the server stopped receiving data for %.0f seconds: check the network between Pantalan and %s, such as a firewall or an MTU that drops large packets", copyStall.Seconds(), r.req.Address)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sent := make(chan struct{}, 1)
	go func() {
		timeout := r.s.deps.After(copyStall)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sent:
				timeout = r.s.deps.After(copyStall)
			case <-timeout:
				cancel(stalled)
				return
			}
		}
	}()
	err = r.remote(ctx, "sh -c 'cat > "+agentBinary+".new && chmod 0755 "+agentBinary+".new && mv -f "+agentBinary+".new "+agentBinary+"'", progress{bin, sent})
	if err != nil && context.Cause(ctx) == stalled {
		return stalled
	}
	return err
}

// progress signals sent each time the copy takes more of r: SSH reads
// stdin again only once what it read before is sent.
type progress struct {
	src  io.Reader
	sent chan<- struct{}
}

func (p progress) Read(b []byte) (int, error) {
	select {
	case p.sent <- struct{}{}:
	default:
	}
	return p.src.Read(b)
}

func (r *setupRun) waitForAgent(ctx context.Context) error {
	deadline := r.s.deps.After(agentConnectWait)
	connected := r.s.deps.Nodes.Connected
	if r.again {
		connected = r.s.deps.Nodes.connectedWithNewSecret
	}
	for !connected(r.node.ID) {
		select {
		case <-deadline:
			return fmt.Errorf("the Node agent didn't connect to %s within %v: check that the server can reach that address", r.req.AgentAddress, agentConnectWait)
		case <-ctx.Done():
			return errors.New("Pantalan stopped while it waited")
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// testBuildImage is what the test build makes, on the App Node.
const testBuildImage = "pantalan/build-node-test:latest"

// testBuild builds a one-file image on the Node, as every build will
// run there, and loads it into the App Node's Docker.
func (r *setupRun) testBuild(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "pantalan-test-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCOPY test-build /\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "test-build"), []byte("Built on the Build Node by Pantalan's setup.\n"), 0o644); err != nil {
		return err
	}
	return r.s.deps.TestBuild.Build(ctx, BuildRequest{Dir: dir, Image: testBuildImage, Logs: r.log})
}

// remote runs cmd on the server as root, its output to the log. A
// failure's reason is the last line it wrote.
func (r *setupRun) remote(ctx context.Context, cmd string, stdin io.Reader) error {
	var out bytes.Buffer
	err := r.conn.Run(ctx, r.sudo+cmd, stdin, io.MultiWriter(r.log, &out))
	if err == nil {
		return nil
	}
	if ctx.Err() != nil { // the SSH port closed the connection
		r.conn = nil
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return errors.New(strings.TrimPrefix(last, "pantalan-install: "))
	}
	return err
}

func (r *setupRun) writeAgentConfig(ctx context.Context) error {
	r.added = append(r.added, agentConfig)
	return r.writeConf(ctx, fmt.Appendf(nil, "server=%s\nsecret=%s\ndashboard-key=%s\nrole=%s\n", r.req.AgentAddress, r.secret, r.s.deps.DashboardKey(), r.node.Role))
}

// writeConf writes the Node agent's settings, readable by root only.
func (r *setupRun) writeConf(ctx context.Context, conf []byte) error {
	return r.remote(ctx, "sh -c 'umask 077 && mkdir -p /etc/pantalan && cat > "+agentConfig+".new && mv -f "+agentConfig+".new "+agentConfig+"'", bytes.NewReader(conf))
}

// putBack puts back, as far as it can, the Node agent's settings a setup
// again replaced, and restarts it, so the Node is left as it was. It
// removes nothing.
func (r *setupRun) putBack(ctx context.Context) {
	if r.conn == nil || r.oldConf == nil || !slices.Contains(r.added, agentConfig) {
		return
	}
	fmt.Fprintln(r.log, "==> Putting the Node agent's settings back as they were")
	err := r.writeConf(ctx, r.oldConf)
	if err == nil {
		err = r.remote(ctx, "systemctl restart pantalan-agent.service", nil)
	}
	if err != nil {
		fmt.Fprintf(r.log, "Couldn't put them back: %v\n", err)
	}
}

// removeWait bounds removing what setup added, signing in again included.
const removeWait = time.Minute

// removeAdded removes, as far as it can, the Node agent's files setup
// added. It never removes Docker.
func (r *setupRun) removeAdded(ctx context.Context) {
	if len(r.added) == 0 {
		return
	}
	fmt.Fprintln(r.log, "==> Removing what setup added to the server")
	ctx, cancel := context.WithTimeout(ctx, removeWait)
	defer cancel()
	if r.conn == nil { // closed when a step was cut off
		if err := r.signIn(ctx); err != nil {
			fmt.Fprintf(r.log, "Couldn't sign in again to remove them: %v\n", err)
			return
		}
	}
	var script []string
	for _, path := range slices.Backward(r.added) { // the Node agent stopped first
		switch path {
		case agentUnit:
			script = append(script, "systemctl disable --now pantalan-agent.service", "rm -f "+agentUnit, "systemctl daemon-reload")
		case agentConfig:
			script = append(script, "rm -f "+agentConfig, "rmdir /etc/pantalan")
		default:
			script = append(script, "rm -f "+path+" "+path+".new")
		}
	}
	cmd := "sh -c '" + strings.Join(script, " 2>/dev/null; ") + " 2>/dev/null; true'"
	if err := r.remote(ctx, cmd, nil); err != nil {
		fmt.Fprintf(r.log, "Couldn't remove them: %v\n", err)
	}
}
