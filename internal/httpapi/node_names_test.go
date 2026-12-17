package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// renameNode asks Pantalan to rename Node id name.
func (s *seam) renameNode(id, name string, opts ...option) response {
	s.t.Helper()
	if len(opts) == 0 {
		opts = []option{withToken(adminToken)}
	}
	return s.do(http.MethodPut, "/api/v1/nodes/"+id, `{"name":"`+name+`"}`, opts...)
}

// Node names: every Node's, the one Pantalan is installed on included,
// which the Admin can change and which names it everywhere.

func TestANodeIsNamedByItsAddressUntilItConnectsThenByItsHostname(t *testing.T) {
	s := newSeam(t)
	s.nodeInList("node", `{"id":"node","name":"node"}`)

	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	got := s.do(http.MethodPost, "/api/v1/nodes", `{"role":"build","host":"10.0.0.5","ssh_port":22,"ssh_user":"root","agent_address":"127.0.0.1:1"}`, withToken(adminToken))
	id, _ := field(t, got, "id").(string)
	textUntil(t, s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken)), "==> Waiting for the Node agent to connect")
	s.nodeInList(id, `{"id":"`+id+`","name":"10.0.0.5","status":{"level":"setting_up","reasons":["Setting up"]}}`)
}

func TestASetUpNodeIsNamedByItsHostname(t *testing.T) {
	s := newSeam(t)
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())

	id, log, done := s.setUp("10.0.0.5", "root")

	if done != "ready" {
		t.Fatalf("setup ended %q, want ready; its log:\n%s", done, log)
	}
	s.nodeInList(id, `{"id":"`+id+`","name":"build-1","hostname":"build-1","address":"10.0.0.5"}`)
}

func TestTheAdminRenamesAnyNodeTheOnePantalanIsInstalledOnIncluded(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, `{"id":"`+id+`","name":"build-1"}`)

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		for node, to := range map[string]string{"node": "web " + name, id: "builder " + name} {
			got := s.renameNode(node, to, cred)
			if got.status != http.StatusOK || field(t, got, "name") != to {
				t.Errorf("rename %s to %q with %s = %d %q, want 200 with the new name", node, to, name, got.status, got.body)
			}
		}
	}
	if got := s.renameNode(id, "  builder  "); got.status != http.StatusOK || field(t, got, "name") != "builder" {
		t.Errorf("rename to %q = %d %q, want 200 named builder", "  builder  ", got.status, got.body)
	}
	s.renameNode("node", "web")
	s.nodeInList("node", `{"id":"node","name":"web"}`)
	if got := s.get("/api/v1/node", withToken(adminToken)); field(t, got, "name") != "web" {
		t.Errorf("GET /api/v1/node = %s, want the Overview's Node named web", got.body)
	}
	s.nodeInList(id, `{"id":"`+id+`","name":"builder","hostname":"build-1"}`)
	if got := s.get("/api/v1/nodes/"+id, withToken(adminToken)); field(t, got, "name") != "builder" {
		t.Errorf("GET the renamed Node = %s, want it named builder", got.body)
	}

	s.restart()
	s.nodeInList("node", `{"id":"node","name":"web"}`)
	if got := s.renameNode("nope", "x"); got.status != http.StatusNotFound {
		t.Errorf("rename no Node = %d %q, want 404", got.status, got.body)
	}
	if got := s.renameNode("node", "x", withHeader("X-None", "")); got.status != http.StatusUnauthorized {
		t.Errorf("rename with no credentials = %d %q, want 401", got.status, got.body)
	}
}

func TestANameAnotherNodeHasIsAConflictAndAnEmptyOneIsInvalid(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, `{"id":"`+id+`","name":"build-1"}`)

	for to, want := range map[string]int{"build-1": http.StatusConflict, "BUILD-1": http.StatusConflict, "": http.StatusBadRequest, "   ": http.StatusBadRequest} {
		got := s.renameNode("node", to)
		if got.status != want || field(t, got, "field") != "name" {
			t.Errorf("rename the first Node to %q = %d %q, want %d about name", to, got.status, got.body, want)
		}
	}
	s.nodeInList("node", `{"id":"node","name":"node"}`)
	if got := s.renameNode(id, "BUILD-1"); got.status != http.StatusOK {
		t.Errorf("rename build-1 to its own name in capitals = %d %q, want 200", got.status, got.body)
	}
}

func TestRenamingANodeChangesNothingElseAndANewHostnameDoesntRenameIt(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	dialled := agent.dialled()

	s.renameNode(id, "builder")
	s.renameNode("node", "web")

	s.nodeInList(id, `{"id":"`+id+`","name":"builder","status":{"level":"ok","reasons":["Healthy"]}}`)
	if got := agent.dialled(); got != dialled {
		t.Errorf("the Node agent opened %d connections after the rename, want none: %d before, %d after", got-dialled, dialled, got)
	}
	s.startNodeAgent(secret, "build-2")
	s.nodeInList(id, `{"id":"`+id+`","name":"builder","hostname":"build-2"}`)
}

func TestANodeKeepsTheNameItFirstConnectedWithWhenItReportsANewHostname(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, `{"id":"`+id+`","name":"build-1"}`)

	s.startNodeAgent(secret, "build-2")

	s.nodeInList(id, `{"id":"`+id+`","name":"build-1","hostname":"build-2"}`)
}

func TestNotificationsAndTheWebhookNameANodeByItsNameAndKeepTheNameTheyWereMadeWith(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("chat.example.test")
	s.setWebhook("https://chat.example.test/hooks/pantalan")
	healthyNode(s)
	tick(s.nodeTicks)
	lowMemory(s)
	tick(s.nodeTicks)
	hook.nextCall(t)

	s.renameNode("node", "web")
	s.clock.advance(2 * time.Minute)
	dockerDown(s)
	tick(s.nodeTicks)

	ns := s.listNotifications()
	if len(ns) != 2 || ns[1].Subject.Name != "node" || !strings.HasPrefix(ns[1].Message, "node has a warning") ||
		ns[0].Subject.Name != "web" || !strings.HasPrefix(ns[0].Message, "web has a problem") {
		t.Fatalf("Notifications = %+v, want the one before the rename naming node, the one after naming web", ns)
	}
	call := hook.nextCall(t)
	body, _ := call.body.(map[string]any)
	if subject, _ := body["subject"].(map[string]any); subject["name"] != "web" || !strings.HasPrefix(fmt.Sprint(body["message"]), "web has a problem") {
		t.Errorf("the webhook got %v, want the Notification naming web", call.body)
	}
}

func TestAnAddedNodesNotificationsAndTheDeploymentLogNameItByItsName(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	s.renameNode(id, "builder")
	tick(s.nodeTicks)

	agent.fillDisk(5)
	tick(s.nodeTicks)
	if n := s.onlyNotification("after its disk filled"); n.Subject.Name != "builder" || !strings.HasPrefix(n.Message, "builder has a warning") {
		t.Errorf("Notification = %+v, want it naming builder", n)
	}

	app := s.createApp("shop")
	dep, status, failure := s.deployed(app)
	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	inOrder(t, s.plainLog(app, dep), "==> building on the Build Node builder", "==> the build on the Build Node builder moved", "==> the build took")
}
