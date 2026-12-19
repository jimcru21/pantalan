package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// setUpAgainWith asks Pantalan to set Node id up again with body, a JSON
// AddBuildNode, and returns the response.
func (s *seam) setUpAgainWith(id, body string, opts ...option) response {
	s.t.Helper()
	if len(opts) == 0 {
		opts = []option{withToken(adminToken)}
	}
	return s.do(http.MethodPost, "/api/v1/nodes/"+id+"/setup", body, opts...)
}

// setUpAgain sets Node id up again, reached at host as user, its Node
// agent connecting to agentAddress, and reads the setup's log to its end.
func (s *seam) setUpAgain(id, host, user, agentAddress string) (log, done string) {
	s.t.Helper()
	return s.setUpAgainAs(id, map[string]any{"host": host, "ssh_port": 22, "ssh_user": user, "agent_address": agentAddress})
}

// setUpAgainAs is setUpAgain with req, the JSON AddBuildNode to send.
func (s *seam) setUpAgainAs(id string, req map[string]any) (log, done string) {
	s.t.Helper()
	body, _ := json.Marshal(req)
	got := s.setUpAgainWith(id, string(body))
	if got.status != http.StatusAccepted || field(s.t, got, "id") != id {
		s.t.Fatalf("POST /api/v1/nodes/%s/setup = %d %q, want 202 with the Node", id, got.status, got.body)
	}
	log, _, done = logText(s.t, s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken)))
	return log, done
}

// secretOn is the Node's secret in the settings on srv.
func secretOn(srv *fakeServer) string {
	conf, _ := srv.file(agentConfig)
	return secretIn(conf)
}

// secretIn is the Node's secret in the Node agent's settings conf.
func secretIn(conf string) string {
	_, after, _ := strings.Cut(conf, "secret=")
	return strings.SplitN(after, "\n", 2)[0]
}

// agentStatus is how Pantalan answers a Node agent proving itself with
// secret.
func (s *seam) agentStatus(secret string) int {
	s.t.Helper()
	return s.get("/node-agent", withToken(secret), withHeader("Upgrade", "pantalan-node-agent"), withHeader("Connection", "Upgrade")).status
}

func TestSettingABrokenNodeUpAgainRepairsItWithANewSecret(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	id, log, done := s.setUp("10.0.0.5", "alice")
	if done != "ready" {
		t.Fatalf("the first setup ended %q; its log:\n%s", done, log)
	}
	oldSecret := secretOn(srv)
	srv.agent.stop() // its Node agent broke
	s.nodeInList(id, unreachableNode(id, "build-1"))

	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	for k, want := range map[string]any{"address": "10.0.0.5", "ssh_port": float64(22), "ssh_user": "alice", "agent_address": s.agentAddress()} {
		if field(t, got, k) != want {
			t.Errorf("GET /api/v1/nodes/%s = %s, want %s %v to fill the Set up again form", id, got.body, k, want)
		}
	}

	log, done = s.setUpAgain(id, "10.0.0.5", "alice", s.agentAddress())

	if done != "ready" {
		t.Fatalf("setting it up again ended %q, want ready; its log:\n%s", done, log)
	}
	inOrder(t, log,
		"==> Signing in", "SHA256:build-1-host-key",
		"==> Checking the server and applying the installer's Docker rules",
		"==> Copying Pantalan's binary",
		"==> Writing the Node's secret and address",
		"==> Installing and starting the Node agent",
		"==> Waiting for the Node agent to connect",
		"==> Running a test build",
		"==> Marking the Node ready",
		"build-1 is ready")
	s.nodeInList(id, readyNode(id, "build-1"))
	if l, _ := field(t, wrapped(s.get("/api/v1/nodes", withToken(adminToken))), "list").([]any); len(l) != 2 || l[1].(map[string]any)["id"] != id {
		t.Errorf("the Nodes list = %v, want the App Node then the same Node", l)
	}
	newSecret := secretOn(srv)
	if newSecret == oldSecret || newSecret == "" {
		t.Errorf("the Node's secret on the server = %q, want a new one", newSecret)
	}
	if st := s.agentStatus(oldSecret); st != http.StatusUnauthorized {
		t.Errorf("a Node agent with the old secret = %d, want 401", st)
	}
	if strings.Contains(log, newSecret) {
		t.Errorf("the setup log shows the Node's secret:\n%s", log)
	}
}

func TestSettingANodeUpAgainCanChangeItsAddressesAndKey(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	id, log, done := s.setUp("10.0.0.5", "root")
	if done != "ready" {
		t.Fatalf("the first setup ended %q; its log:\n%s", done, log)
	}
	// The server moved, and now trusts only the Admin's own key.
	s.ssh.alsoAt("10.0.0.9:2222", srv)
	public, _ := s.ssh.PublicKey([]byte(pastedKey))
	srv.authorized = []string{public}
	_, port, _ := strings.Cut(s.agentAddress(), ":")
	newAddress := "localhost:" + port

	log, done = s.setUpAgainAs(id, map[string]any{"host": "10.0.0.9", "ssh_port": 2222, "ssh_user": "alice", "agent_address": newAddress, "private_key": pastedKey})

	if done != "ready" {
		t.Fatalf("setting it up again ended %q, want ready; its log:\n%s", done, log)
	}
	inOrder(t, log, "Signed in to 10.0.0.9:2222 as alice", "==> Marking the Node ready", "build-1 is ready")
	if conf, _ := srv.file(agentConfig); !strings.Contains(conf, "server="+newAddress+"\n") {
		t.Errorf("the server's %s = %q, want the Node agent to connect to %s", agentConfig, conf, newAddress)
	}
	s.nodeInList(id, `{"id":"`+id+`","address":"10.0.0.9","status":{"level":"ok","reasons":["Healthy"]}}`)
	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	for k, want := range map[string]any{"address": "10.0.0.9", "ssh_port": float64(2222), "ssh_user": "alice", "agent_address": newAddress} {
		if field(t, got, k) != want {
			t.Errorf("GET /api/v1/nodes/%s = %s, want %s %v", id, got.body, k, want)
		}
	}
	if strings.Contains(log, pastedKeySecret) || strings.Contains(got.body, pastedKeySecret) {
		t.Errorf("the pasted key shows in the log or the Node")
	}
}

func TestAFailedSetupAgainLeavesTheNodeAsItWasAndDeletesNothing(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	id, log, done := s.setUp("10.0.0.5", "alice")
	if done != "ready" {
		t.Fatalf("the first setup ended %q; its log:\n%s", done, log)
	}
	oldSecret := secretOn(srv)
	s.nodeBuilder.reason = "ERROR: failed to build: no space left on device"
	_, port, _ := strings.Cut(s.agentAddress(), ":")

	log, done = s.setUpAgain(id, "10.0.0.5", "alice", "localhost:"+port)

	if done != "failed" {
		t.Fatalf("setting it up again ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while running a test build: ERROR: failed to build: no space left on device",
		"==> Putting the Node agent's settings back as they were")
	if strings.Contains(log, "==> Removing") {
		t.Errorf("a failed setup again removed something:\n%s", log)
	}
	s.nodeInList(id, `{"id":"`+id+`","address":"10.0.0.5","status":{"level":"ok","reasons":["Healthy"]}}`)
	if got := s.get("/api/v1/nodes/"+id, withToken(adminToken)); field(t, got, "agent_address") != s.agentAddress() {
		t.Errorf("GET /api/v1/nodes/%s = %s, want its old agent_address %s", id, got.body, s.agentAddress())
	}
	if paths := srv.paths(); len(paths) != 3 {
		t.Errorf("the server was left with %v, want the Node agent's three files", paths)
	}
	for _, cmd := range srv.ran() {
		if strings.Contains(cmd, "rm ") || strings.Contains(cmd, "disable") {
			t.Errorf("a failed setup again ran %q, want nothing removed", cmd)
		}
	}
	if secretOn(srv) != oldSecret {
		t.Errorf("the server's Node agent settings weren't put back")
	}
	srv.mu.Lock()
	newSecret := secretIn(srv.confs[1])
	srv.mu.Unlock()
	if st := s.agentStatus(newSecret); st != http.StatusUnauthorized {
		t.Errorf("a Node agent with the failed setup's new secret = %d, want 401", st)
	}
}

func TestOnlyAnAddedNodeWhoseSetupIsntRunningIsSetUpAgain(t *testing.T) {
	s := newSeam(t)
	body := `{"host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`
	if got := s.setUpAgainWith("node", body, withSession(s.signedIn())); got.status != http.StatusConflict {
		t.Errorf("POST /api/v1/nodes/node/setup for the App Node = %d %q, want 409", got.status, got.body)
	}
	if got := s.setUpAgainWith("nope", body); got.status != http.StatusNotFound {
		t.Errorf("POST /api/v1/nodes/nope/setup = %d %q, want 404", got.status, got.body)
	}
	id, _ := s.addBuildNode()
	bad := `{"host":"","ssh_port":22,"ssh_user":"root","agent_address":"203.0.113.7:8443"}`
	if got := s.setUpAgainWith(id, bad); got.status != http.StatusBadRequest || field(t, got, "field") != "host" {
		t.Errorf("POST /api/v1/nodes/%s/setup with no host = %d %q, want 400 about host", id, got.status, got.body)
	}
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	body = `{"host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"127.0.0.1:1"}` // its Node agent never connects
	if got := s.setUpAgainWith(id, body); got.status != http.StatusAccepted {
		t.Fatalf("POST /api/v1/nodes/%s/setup = %d %q, want 202", id, got.status, got.body)
	}
	es := s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken))
	textUntil(t, es, "==> Waiting for the Node agent to connect")
	if got := s.setUpAgainWith(id, body); got.status != http.StatusConflict || !strings.Contains(got.body, "setup is running") {
		t.Errorf("POST /api/v1/nodes/%s/setup while its setup runs = %d %q, want 409", id, got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/nodes/"+id, "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("DELETE /api/v1/nodes/%s while it is set up again = %d %q, want 409", id, got.status, got.body)
	}
}
