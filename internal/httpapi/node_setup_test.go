package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
)

// publicKey is Pantalan's public key, as the Add Build Node form shows it.
func (s *seam) publicKey() string {
	s.t.Helper()
	got := s.get("/api/v1/nodes/new", withToken(adminToken))
	key, _ := field(s.t, got, "public_key").(string)
	if got.status != http.StatusOK || key == "" {
		s.t.Fatalf("GET /api/v1/nodes/new = %d %q, want Pantalan's public key", got.status, got.body)
	}
	return key
}

// agentAddress is where an added Node's Node agent reaches the seam.
func (s *seam) agentAddress() string { return s.srv.Listener.Addr().String() }

// addNode asks Pantalan to add the server at host as a Build Node, signing
// in as user, and returns the response.
func (s *seam) addNode(host, user string, opts ...option) response {
	s.t.Helper()
	return s.addNodeWithKey(host, user, "", opts...)
}

// addNodeWithKey is addNode signing in with privateKey, pasted in the
// form; "" is Pantalan's key.
func (s *seam) addNodeWithKey(host, user, privateKey string, opts ...option) response {
	s.t.Helper()
	return s.addNodeAs("build", host, user, privateKey, opts...)
}

// addNodeAs is addNodeWithKey adding a Node of role.
func (s *seam) addNodeAs(role, host, user, privateKey string, opts ...option) response {
	s.t.Helper()
	req := map[string]any{"role": role, "host": host, "ssh_port": 22, "ssh_user": user, "agent_address": s.agentAddress()}
	if privateKey != "" {
		req["private_key"] = privateKey
	}
	body, _ := json.Marshal(req)
	if len(opts) == 0 {
		opts = []option{withToken(adminToken)}
	}
	return s.do(http.MethodPost, "/api/v1/nodes", string(body), opts...)
}

// setUp adds the server at host as user, and reads its setup's log to
// its end: the Node's ID, the log's text and how setup ended.
func (s *seam) setUp(host, user string) (id, log, done string) {
	s.t.Helper()
	return s.setUpWithKey(host, user, "")
}

// setUpWithKey is setUp signing in with privateKey; "" is Pantalan's key.
func (s *seam) setUpWithKey(host, user, privateKey string) (id, log, done string) {
	s.t.Helper()
	return s.setUpAs("build", host, user, privateKey)
}

// setUpAs is setUpWithKey adding a Node of role.
func (s *seam) setUpAs(role, host, user, privateKey string) (id, log, done string) {
	s.t.Helper()
	got := s.addNodeAs(role, host, user, privateKey)
	id, _ = field(s.t, got, "id").(string)
	if got.status != http.StatusAccepted || id == "" {
		s.t.Fatalf("POST /api/v1/nodes = %d %q, want 202 with the Node's ID", got.status, got.body)
	}
	log, _, done = logText(s.t, s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken)))
	return id, log, done
}

// wantNoAddedNode fails unless the Nodes list has only the App Node.
func (s *seam) wantNoAddedNode() {
	s.t.Helper()
	got := s.get("/api/v1/nodes", withToken(adminToken))
	if l, _ := field(s.t, wrapped(got), "list").([]any); len(l) != 1 {
		s.t.Errorf("the Nodes list = %s, want only the App Node", got.body)
	}
}

// inOrder fails unless each of want is in text, in that order.
func inOrder(t *testing.T, text string, want ...string) {
	t.Helper()
	rest := text
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Fatalf("the log has no %q after what came before; the log:\n%s", w, text)
		}
		rest = rest[i+len(w):]
	}
}

func TestTheAddBuildNodeFormShowsPantalansOneKeyAndWhereTheNodeAgentConnects(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set("203.0.113.7")

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		got := s.get("/api/v1/nodes/new", cred)
		if got.status != http.StatusOK || field(t, got, "agent_address") != "203.0.113.7:8443" {
			t.Errorf("GET /api/v1/nodes/new with %s = %d %q, want the Public IP and the Dashboard port", name, got.status, got.body)
		}
	}
	key := s.publicKey()
	if !strings.HasPrefix(key, "ssh-ed25519 ") {
		t.Errorf("Pantalan's public key = %q, want an ed25519 key for authorized_keys", key)
	}
	if again := s.publicKey(); again != key {
		t.Errorf("Pantalan's public key changed from %q to %q", key, again)
	}
	s.restart()
	if after := s.publicKey(); after != key {
		t.Errorf("after a restart Pantalan's public key = %q, want the same %q", after, key)
	}

	s.publicIP.set("")
	if got := s.get("/api/v1/nodes/new", withToken(adminToken)); field(t, got, "agent_address") != "" {
		t.Errorf("with no Public IP GET /api/v1/nodes/new = %s, want no address to suggest", got.body)
	}
}

func TestABuildNodeIsSetUpOverSSHAndShowsReady(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())

	id, log, done := s.setUp("10.0.0.5", "root")

	if done != "ready" {
		t.Fatalf("setup ended %q, want ready; its log:\n%s", done, log)
	}
	inOrder(t, log,
		"==> Signing in", "SHA256:build-1-host-key",
		"==> Checking the user is root or can sudo without a password",
		"==> Checking the server and applying the installer's Docker rules", "Installing Docker CE",
		"==> Copying Pantalan's binary",
		"==> Writing the Node's secret and address",
		"==> Installing and starting the Node agent",
		"==> Waiting for the Node agent to connect",
		"==> Running a test build",
		"==> Marking the Node ready",
		"build-1 is ready")
	if reqs := s.nodeBuilder.requests(); len(reqs) != 1 || !strings.Contains(srv.docker.received(), "build "+reqs[0].Image) {
		t.Errorf("setup built %+v, and the server's Docker got %q; want one test build on it", reqs, srv.docker.received())
	}
	s.nodeInList(id, `{"id":"`+id+`","role":"build","hostname":"build-1","address":"10.0.0.5","status":{"level":"ok","reasons":["Healthy"]}}`)
	if got := s.get("/api/v1/nodes/"+id, withToken(adminToken)); field(t, got, "address") != "10.0.0.5" {
		t.Errorf("GET /api/v1/nodes/%s = %d %q, want the address it was added by", id, got.status, got.body)
	}

	if bin, _ := srv.file(agentBinary); bin != fakeBinary {
		t.Errorf("the server's %s = %q, want Pantalan's own binary", agentBinary, bin)
	}
	conf, _ := srv.file(agentConfig)
	for _, want := range []string{"server=" + s.agentAddress() + "\n", "secret=", "dashboard-key=" + dashboardKey(s) + "\n"} {
		if !strings.Contains(conf, want) {
			t.Errorf("the server's %s = %q, want %q in it", agentConfig, conf, want)
		}
	}
	unit, _ := srv.file(agentUnit)
	if !strings.Contains(unit, "ExecStart=/usr/local/bin/pantalan agent\n") || strings.Contains(unit, "User=") {
		t.Errorf("the server's %s = %q, want it to run pantalan agent as root", agentUnit, unit)
	}
	if secret := secretOn(srv); len(secret) < 26 {
		t.Errorf("the Node's secret = %q, want a long random one", secret)
	}
	if _, after, _ := strings.Cut(conf, "secret="); strings.Contains(log, strings.SplitN(after, "\n", 2)[0]) {
		t.Errorf("the setup log shows the Node's secret:\n%s", log)
	}
}

func TestAnAppNodeIsSetUpOverSSHAndShowsReadyWithItsPublicIP(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.6:22", "app-1", s.publicKey())

	id, log, done := s.setUpAs("app", "10.0.0.6", "root", "")

	if done != "ready" {
		t.Fatalf("setup ended %q, want ready; its log:\n%s", done, log)
	}
	inOrder(t, log,
		"==> Signing in",
		"==> Checking the user is root or can sudo without a password",
		"==> Checking the server and applying the installer's Docker rules", "Installing Docker CE",
		"==> Copying Pantalan's binary",
		"==> Writing the Node's secret and address",
		"==> Installing and starting the Node agent",
		"==> Waiting for the Node agent to connect",
		"==> Marking the Node ready",
		"app-1 is ready")
	if strings.Contains(log, "test build") || len(s.nodeBuilder.requests()) != 0 {
		t.Errorf("an App Node's setup ran a test build; its log:\n%s", log)
	}
	srv.nodeAgent().publicIP.set("203.0.113.20")
	s.nodeInList(id, `{"id":"`+id+`","role":"app","hostname":"app-1","address":"10.0.0.6","public_ip":"203.0.113.20","status":{"level":"ok","reasons":["Healthy"]}}`)
}

func TestAnAppNodeSetupStopsBeforeItChangesAnythingWhilePort80Or443IsInUse(t *testing.T) {
	for port, holder := range map[int]string{80: "nginx", 443: "caddy"} {
		s := newSeam(t)
		srv := s.ssh.server("10.0.0.6:22", "app-1", s.publicKey())
		srv.listening = map[int]string{port: holder}

		id, log, done := s.setUpAs("app", "10.0.0.6", "root", "")

		if done != "failed" {
			t.Fatalf("setup with port %d in use ended %q, want failed; its log:\n%s", port, done, log)
		}
		why := fmt.Sprintf("port %d is in use by %s", port, holder)
		inOrder(t, log, "==> Setup failed while checking the server and applying the installer's Docker rules: "+why)
		s.wantNoAddedNode()
		if paths := srv.paths(); len(paths) != 0 {
			t.Errorf("the server was left with %v, want nothing", paths)
		}
		if ns := s.listNotifications(); len(ns) != 1 || ns[0].Subject.ID != id || !strings.Contains(ns[0].Message, "Setting up 10.0.0.6 as an App Node failed") || !strings.Contains(ns[0].Message, why) {
			t.Errorf("Notifications = %+v, want one that the App Node's setup failed, saying why", ns)
		}
	}
}

func TestAUserWhoCanSudoWithoutAPasswordSetsTheNodeUpThroughSudo(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())

	_, log, done := s.setUp("10.0.0.5", "alice")

	if done != "ready" {
		t.Fatalf("setup as a user who can sudo ended %q, want ready; its log:\n%s", done, log)
	}
	if _, ok := srv.file(agentConfig); !ok {
		t.Errorf("setup through sudo wrote no %s", agentConfig)
	}
}

func TestAUserWhoIsNeitherRootNorCanSudoStopsSetupBeforeItChangesAnything(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())

	_, log, done := s.setUp("10.0.0.5", "bob")

	if done != "failed" {
		t.Fatalf("setup as a user who can't sudo ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while checking the user is root or can sudo without a password: bob is neither root nor can sudo without a password")
	if strings.Contains(log, "==> Checking the server") {
		t.Errorf("setup went on past the user check:\n%s", log)
	}
	s.wantNoAddedNode()
	if paths := srv.paths(); len(paths) != 0 {
		t.Errorf("the server was left with %v, want nothing", paths)
	}
}

func TestAServerWhoseDockerTheInstallerRefusesStopsSetupWithTheInstallersReason(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	srv.dockerRefusal = "this server has Docker from the docker.io package; Pantalan needs Docker CE 28 or newer and never removes it"

	_, log, done := s.setUp("10.0.0.5", "root")

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while checking the server and applying the installer's Docker rules: "+srv.dockerRefusal)
	s.wantNoAddedNode()
	if paths := srv.paths(); len(paths) != 0 {
		t.Errorf("the server was left with %v, want nothing", paths)
	}
}

func TestASetupThatFailsAfterInstallingTheNodeAgentRemovesItsFilesButNotDocker(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	srv.failing = "restart pantalan-agent"

	_, log, done := s.setUp("10.0.0.5", "alice")

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while installing and starting the Node agent: restart pantalan-agent: failed", "==> Removing what setup added")
	s.wantNoAddedNode()
	if paths := srv.paths(); len(paths) != 0 {
		t.Errorf("the server was left with %v, want setup's files removed", paths)
	}
	for _, cmd := range srv.ran() {
		if strings.Contains(cmd, "docker") || strings.Contains(cmd, "apt") || strings.Contains(cmd, "ufw") || strings.Contains(cmd, "useradd") {
			t.Errorf("setup ran %q, want Docker, the firewall and the users left alone", cmd)
		}
	}
}

func TestASetupWhoseServerStopsReceivingPantalansBinaryFailsAndRemovesWhatItAdded(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	srv.stopsReceiving = true
	got := s.addNode("10.0.0.5", "root")
	id, _ := field(t, got, "id").(string)
	es := s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken))
	textUntil(t, es, "==> Copying Pantalan's binary")

	s.clock.waitForTimer(t)
	s.clock.advance(time.Minute)

	log, _, done := logText(t, es)
	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	why := "the server stopped receiving data for 60 seconds: check the network between Pantalan and 10.0.0.5, such as a firewall or an MTU that drops large packets"
	inOrder(t, log, "==> Setup failed while copying Pantalan's binary: "+why, "==> Removing what setup added")
	s.wantNoAddedNode()
	if paths := srv.paths(); len(paths) != 0 {
		t.Errorf("the server was left with %v, want the half-written binary removed", paths)
	}
	if ns := s.listNotifications(); len(ns) != 1 || !strings.Contains(ns[0].Message, why) {
		t.Errorf("Notifications = %+v, want one that setup failed, saying why", ns)
	}
}

func TestASetupWhoseTestBuildFailsLeavesNoNode(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	srv.docker = nil // its Node agent can't reach it

	_, log, done := s.setUp("10.0.0.5", "root")

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Running a test build", "==> Setup failed while running a test build: ERROR: failed to build", "==> Removing what setup added")
	s.wantNoAddedNode()
	if paths := srv.paths(); len(paths) != 0 {
		t.Errorf("the server was left with %v, want setup's files removed", paths)
	}
}

func TestASetupThatCantSignInLeavesNoNode(t *testing.T) {
	s := newSeam(t)
	s.ssh.server("10.0.0.5:22", "build-1", "ssh-ed25519 SOMEONE-ELSES-KEY")

	id, log, done := s.setUp("10.0.0.5", "root")

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while signing in: 10.0.0.5:22 refused Pantalan's key for root")
	s.wantNoAddedNode()
	ns := s.listNotifications()
	if len(ns) != 1 || ns[0].Kind != "node_setup_failed" || ns[0].Subject.ID != id ||
		!strings.HasPrefix(ns[0].Message, "Setting up 10.0.0.5 as a Build Node failed while signing in: 10.0.0.5:22 refused Pantalan's key for root") {
		t.Errorf("Notifications = %+v, want one that the setup of %s failed, with why", ns, id)
	}
}

func TestASecondBuildNodeIsRefused(t *testing.T) {
	s := newSeam(t)
	key := s.publicKey()
	s.ssh.server("10.0.0.5:22", "build-1", key)
	s.ssh.server("10.0.0.6:22", "build-2", key)
	if _, log, done := s.setUp("10.0.0.5", "root"); done != "ready" {
		t.Fatalf("the first setup ended %q; its log:\n%s", done, log)
	}

	got := s.addNode("10.0.0.6", "root", withSession(s.signedIn()))

	if got.status != http.StatusConflict || !strings.Contains(got.body, "supports one Build Node") {
		t.Errorf("POST /api/v1/nodes for a second Build Node = %d %q, want 409 saying this version supports one", got.status, got.body)
	}
	if l, _ := field(t, wrapped(s.get("/api/v1/nodes", withToken(adminToken))), "list").([]any); len(l) != 2 {
		t.Errorf("the Nodes list has %d Nodes, want the App Node and one Build Node", len(l))
	}
}

func TestSeveralAppNodesAreSetUpBesideTheBuildNode(t *testing.T) {
	s := newSeam(t)
	key := s.publicKey()
	s.ssh.server("10.0.0.5:22", "build-1", key)
	if _, log, done := s.setUp("10.0.0.5", "root"); done != "ready" {
		t.Fatalf("the Build Node's setup ended %q; its log:\n%s", done, log)
	}
	for _, host := range []string{"10.0.0.6", "10.0.0.7"} {
		s.ssh.server(host+":22", "app-"+host, key)
		if _, log, done := s.setUpAs("app", host, "root", ""); done != "ready" {
			t.Fatalf("the App Node %s's setup ended %q; its log:\n%s", host, done, log)
		}
	}

	if l, _ := field(t, wrapped(s.get("/api/v1/nodes", withToken(adminToken))), "list").([]any); len(l) != 4 {
		t.Errorf("the Nodes list has %d Nodes, want the first Node, the Build Node and two App Nodes", len(l))
	}
}

func TestAddingABuildNodeChecksWhatItIsGiven(t *testing.T) {
	s := newSeam(t)
	for name, tc := range map[string]struct{ body, field string }{
		"no host":                   {`{"role":"build","host":"","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`, "host"},
		"a port out of range":       {`{"role":"build","host":"10.0.0.5","ssh_port":70000,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`, "ssh_port"},
		"no user":                   {`{"role":"build","host":"10.0.0.5","ssh_port":22,"ssh_user":"","agent_address":"203.0.113.7:8443"}`, "ssh_user"},
		"an address with no port":   {`{"role":"build","host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7"}`, "agent_address"},
		"a host with a space in it": {`{"role":"build","host":"10.0.0.5 -oProxyCommand=x","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`, "host"},
		"no role":                   {`{"host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`, "role"},
		"a role there is no such":   {`{"role":"db","host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`, "role"},
	} {
		got := s.do(http.MethodPost, "/api/v1/nodes", tc.body, withToken(adminToken))
		if got.status != http.StatusBadRequest || field(t, got, "field") != tc.field {
			t.Errorf("POST /api/v1/nodes with %s = %d %q, want 400 about %s", name, got.status, got.body, tc.field)
		}
	}
	s.wantNoAddedNode()
	if got := s.get("/api/v1/nodes/nope/setup/stream", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET the setup log of no Node = %d %q, want 404", got.status, got.body)
	}
}

func TestASetupCutOffByARestartLeavesNoNode(t *testing.T) {
	s := newSeam(t)
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	body := `{"role":"build","host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"127.0.0.1:1"}`
	got := s.do(http.MethodPost, "/api/v1/nodes", body, withToken(adminToken))
	id, _ := field(t, got, "id").(string)
	es := s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken))
	textUntil(t, es, "==> Waiting for the Node agent to connect")
	s.nodeInList(id, `{"id":"`+id+`","role":"build","hostname":"","address":"10.0.0.5","status":{"level":"setting_up","reasons":["Setting up"]}}`)

	s.killAndRestart()

	s.wantNoAddedNode()
	if ns := s.listNotifications(); len(ns) != 1 || ns[0].Kind != "node_setup_failed" || !strings.Contains(ns[0].Message, "Pantalan stopped") {
		t.Errorf("Notifications = %+v, want one that the setup was cut off", ns)
	}
	if _, _, done := logText(t, s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken))); done != "failed" {
		t.Errorf("after the restart the setup's log ends %q, want failed", done)
	}
}

func dashboardKey(s *seam) string { return dashtls.KeyPin(s.srv.Certificate()) }
