package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

func TestDatabasesChooseTheirOwnAppNode(t *testing.T) {
	s := newSeam(t)
	project := s.project()
	build, _ := s.addBuildNode()
	offline, _ := s.addAppNode()
	remote, _, _ := s.readyAppNode("node-b")
	create := func(project, name, node, size string) response {
		nodeField := ""
		if node != "" {
			nodeField = fmt.Sprintf("%q", node)
		}
		return s.do(http.MethodPost, "/api/v1/databases",
			databaseBody(project, name, "node_id", nodeField, "size", fmt.Sprintf("%q", size)), withToken(adminToken))
	}
	for name, target := range map[string]string{"ambiguous": "", "unknown": "unknown", "build": build, "offline": offline} {
		got := create(project, name, target, "small")
		if got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" {
			t.Errorf("create on %s = %d %q, want 400 about node_id", name, got.status, got.body)
		}
	}
	left := create(project, "Local", "node", "small")
	right := create(project, "Remote", remote, "medium")
	other := create(s.createProject("Other"), "Other DB", remote, "small")
	for _, c := range []struct {
		got  response
		node string
	}{{left, "node"}, {right, remote}, {other, remote}} {
		if c.got.status != http.StatusCreated || field(t, c.got, "node_id") != c.node {
			t.Fatalf("create Database = %d %q, want assigned to %s", c.got.status, c.got.body, c.node)
		}
	}
	id := field(t, right, "id").(string)
	path := "/api/v1/databases/" + id
	if got := s.do(http.MethodPut, path+"/size", `{"size":"large","node_id":"node"}`, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("attempt to move the Database = %d %q, want 400", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "node_id") != remote || field(t, got, "size") != "medium" || field(t, got, "state") != "running" {
		t.Errorf("Database after refused move = %q, want running on node-b at its original Size", got.body)
	}
	for node, want := range map[string]float64{"node": 256 << 20, remote: 768 << 20} {
		got := s.get("/api/v1/nodes/"+node+"/capacity", withToken(adminToken))
		if got.status != http.StatusOK || field(t, got, "committed_memory") != want {
			t.Errorf("capacity on %s = %d %q, want %v bytes committed", node, got.status, got.body, want)
		}
	}
	if got := s.removeNode(remote); got.status != http.StatusConflict || !strings.Contains(got.body, "Database") {
		t.Errorf("remove App Node with only Databases = %d %q, want 409 naming a Database", got.status, got.body)
	}
	for _, r := range []response{right, other} {
		if got := s.do(http.MethodDelete, "/api/v1/databases/"+field(t, r, "id").(string), "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Fatalf("delete Database = %d %q, want 204", got.status, got.body)
		}
	}
	if got := s.removeNode(remote); got.status != http.StatusNoContent {
		t.Errorf("remove App Node after deleting its Databases = %d %q, want 204", got.status, got.body)
	}
}

func TestDatabasePlacementWithADisconnectedProjectPeer(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) {
		cfg.privateSocket = func(*service.PrivateApps) error { return nil }
	})
	source, _, agent := s.readyAppNode("source")
	replacement, _, _ := s.readyAppNode("replacement")
	s.onNode(source)
	app := s.createApp("files")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("source App did not deploy: %s %q", status, failure)
	}
	oldDB := s.runningDatabaseID("Original")
	create := func() response {
		return s.do(http.MethodPost, "/api/v1/databases",
			databaseBody(s.project(), "Restored", "node_id", fmt.Sprintf("%q", replacement)), withToken(adminToken))
	}

	// A connected agent with a broken bridge still blocks the preflight.
	if got := create(); got.status != http.StatusInternalServerError ||
		!strings.Contains(s.notifyLog.String(), "verify the private path to files") {
		t.Fatalf("create with a broken peer bridge = %d %q", got.status, got.body)
	}

	agent.stop()
	s.nodeInList(source, `{"id":"`+source+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	got := create()
	if got.status != http.StatusCreated {
		t.Fatalf("create with the old peer disconnected = %d %q, want 201", got.status, got.body)
	}
	if db := s.waitForDatabase(field(t, got, "id").(string)); field(t, db, "node_id") != replacement || field(t, db, "state") != "running" {
		t.Fatalf("replacement Database is not running on its App Node: %q", db.body)
	}
	if got := s.get("/api/v1/databases/"+oldDB, withToken(adminToken)); got.status != http.StatusOK || field(t, got, "node_id") != source {
		t.Fatalf("original Database assignment was changed: %d %q", got.status, got.body)
	}
}

// Databases in a Project on an added App Node run in that Node's Docker,
// reached through its Node agent's link; their Backups are kept on the
// Node Pantalan is installed on.

func TestADatabaseInAProjectOnAnAddedAppNodeRunsThereOnTheProjectsNetworkUnderItsInternalName(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	web := s.createApp("web")
	if _, status, failure := s.deployed(web); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	id := s.runningDatabaseID("Shop DB")
	for _, path := range []string{"/api/v1/apps/" + web, "/api/v1/databases/" + id} {
		if got := s.get(path, withToken(adminToken)); got.status != http.StatusOK || field(t, got, "node_id") != node {
			t.Errorf("GET %s = %d %q, want assigned to %s", path, got.status, got.body, node)
		}
	}

	b := s.appNode(node)
	c, ok := b.databaseContainer(id)
	if !ok {
		t.Fatalf("no container on node-b runs the Database")
	}
	network := "pantalan-" + s.project()
	if c.network != network || c.alias != "shop-db" {
		t.Errorf("the Database's container on node-b is on %q as %q, want %s as shop-db", c.network, c.alias, network)
	}
	if net, _ := b.networkOf(b.containersOf(web)[0]); net != network {
		t.Errorf("the App's container on node-b is on %q, want %s with the Database", net, network)
	}
	if _, ok := s.runtime.databaseContainer(id); ok {
		t.Error("the first Node runs the Database too, want it on node-b only")
	}
	if got := s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken)); got.status != http.StatusOK || field(t, got, "url") != "postgresql://shop:Secret123abc@shop-db:5432/shop" {
		t.Errorf("GET connection = %d %q, want the URL at its Internal name", got.status, got.body)
	}
}

func TestStopStartSizePasswordAndDeleteWorkOnADatabaseOnAnAddedAppNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.appNodeID = node
	b := s.appNode(node)
	b.nodeHas(1, 1<<30)
	id := s.runningDatabaseID("main")
	running := func() bool {
		t.Helper()
		ok, _ := b.Running(t.Context(), "pantalan-db-"+id)
		return ok
	}

	if got := s.databaseAction(id, "stop"); field(t, got, "state") != "stopped" || running() {
		t.Errorf("POST stop = %q, node-b's container running %v; want stopped there", got.body, running())
	}
	s.databaseAction(id, "start")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || !running() {
		t.Errorf("after start = %q, node-b's container running %v; want running there", got.body, running())
	}

	if got := s.changeSize(id, "xlarge"); got.status != http.StatusBadRequest || field(t, got, "field") != "size" || !strings.Contains(got.body, "1 CPUs") {
		t.Errorf("PUT a Size over node-b's 1 CPU = %d %q, want 400 about size naming node-b's totals", got.status, got.body)
	}
	if got := s.changeSize(id, "large"); got.status != http.StatusOK {
		t.Fatalf("PUT the large Size = %d %q, want 200", got.status, got.body)
	}
	s.waitForDatabase(id)
	if c, _ := b.databaseContainer(id); c.memory != 1<<30 {
		t.Errorf("the container on node-b has %d bytes, want the large Size's 1 GiB", c.memory)
	}

	b.execAnswers(1, "ERROR:  role \"shop\" does not exist")
	if got := s.changePassword(id, "N3wPassword"); got.status/100 != 5 {
		t.Errorf("POST a password node-b's engine refuses = %d %q, want a server error", got.status, got.body)
	}
	b.execAnswers(0, "")
	if got := s.changePassword(id, "N3wPassword"); got.status != http.StatusNoContent {
		t.Errorf("POST a password = %d %q, want 204", got.status, got.body)
	}

	volume := func() string { c, _ := b.databaseContainer(id); return c.mounts[0].Volume }()
	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE = %d %q, want 204", got.status, got.body)
	}
	if _, ok := b.databaseContainer(id); ok || b.hasVolume(volume) {
		t.Errorf("node-b still has the deleted Database's container (%v) or volume (%v)", ok, b.hasVolume(volume))
	}
}

func TestBackupsOfADatabaseOnAnAddedAppNodeAreKeptOnTheFirstNodeAndRestoredThere(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.appNodeID = node
	b := s.appNode(node)
	id := s.runningDatabaseID("main")
	tick(s.backupTicks)
	s.wantScheduled(id, "the first scheduled Backup", "2026-01-02T03:04:05Z done")

	b.streamAnswers(0, "PGDMP node-b's data", "")
	backup := s.backUp(id)
	if listed := s.waitForBackup(id, backup); !strings.Contains(listed.body, `"state":"done"`) {
		t.Fatalf("GET backups = %q, want the manual Backup done", listed.body)
	}
	if got := s.get("/api/v1/databases/"+id+"/backups/"+backup+"/download", withToken(adminToken)); got.status != http.StatusOK || got.body != "PGDMP node-b's data" {
		t.Errorf("GET download = %d %q, want node-b's dump", got.status, got.body)
	}
	if files := s.backupFiles(); len(files) != 2 {
		t.Errorf("Backup files on the first Node = %v, want the scheduled and the manual one", files)
	}

	b.streamAnswers(0, "PGDMP the data now", "")
	if got := s.restore(id, backup); got.status != http.StatusAccepted {
		t.Fatalf("POST restore = %d %q, want 202", got.status, got.body)
	}
	if done := s.waitForRestore(id); strings.Contains(done.body, "restore_error") {
		t.Errorf("GET after the restore = %q, want no restore error", done.body)
	}
	if restored := b.restoredInputs(); len(restored) != 1 || restored[0] != "PGDMP node-b's data" {
		t.Errorf("restore commands fed on node-b = %q, want the Backup's file", restored)
	}
	if restored := s.runtime.restoredInputs(); len(restored) != 0 {
		t.Errorf("restore commands fed on the first Node = %q, want none", restored)
	}
}

func TestADatabaseOnAnAppNodeThatCantBeReachedRefusesItsActionsAtOnceAndAMissedScheduledBackupNotifies(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	id := s.runningDatabaseID("main")
	backup := s.backUp(id)
	s.waitForBackup(id, backup)
	tick(s.backupTicks) // the first scheduled Backup
	s.advanceTo(3, 2, 0)
	agent.cut()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)

	const reason = "the App Node node-b can't be reached: its Node agent isn't connected"
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "other", "node_id", fmt.Sprintf("%q", node)), withToken(adminToken)); got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" || !strings.Contains(got.body, reason) {
		t.Errorf("create on an unreachable App Node = %d %q, want 400 about node_id naming node-b", got.status, got.body)
	}
	for _, a := range []struct{ desc, method, path, body string }{
		{"stop", http.MethodPost, "/api/v1/databases/" + id + "/stop", ""},
		{"restart", http.MethodPost, "/api/v1/databases/" + id + "/restart", ""},
		{"change the Size", http.MethodPut, "/api/v1/databases/" + id + "/size", `{"size":"medium"}`},
		{"change the password", http.MethodPost, "/api/v1/databases/" + id + "/password", `{"password":"N3wPassword"}`},
		{"back up", http.MethodPost, "/api/v1/databases/" + id + "/backups", ""},
		{"restore", http.MethodPost, "/api/v1/databases/" + id + "/backups/" + backup + "/restore", ""},
		{"delete", http.MethodDelete, "/api/v1/databases/" + id, ""},
	} {
		if got := s.do(a.method, a.path, a.body, withToken(adminToken)); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, reason) {
			t.Errorf("%s = %d %q, want 503 saying node-b can't be reached", a.desc, got.status, got.body)
		}
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "running" {
		t.Errorf("GET after the refused actions = %q, want it running as before", got.body)
	}
	if got := s.get("/api/v1/databases/"+id+"/backups/"+backup+"/download", withToken(adminToken)); got.status != http.StatusOK {
		t.Errorf("GET download while node-b can't be reached = %d, want 200 from the first Node", got.status)
	}

	tick(s.backupTicks)
	want := "main in on " + node + " couldn't start its scheduled Backup: " + reason
	var found bool
	for _, n := range s.listNotifications() {
		found = found || n.Kind == "backup_failed" && n.Subject.ID == id && n.Message == want
	}
	if !found {
		t.Errorf("Notifications = %+v, want %q", s.listNotifications(), want)
	}
	s.wantScheduled(id, "with node-b unreachable", "2026-01-02T03:04:05Z done")

	agent.reconnect()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	tick(s.backupTicks)
	s.wantScheduled(id, "once node-b is back", "2026-01-03T02:00:00Z done", "2026-01-02T03:04:05Z done")
}

func TestADatabaseStartingOnAnAppNodeWhenPantalanRestartsRunsOnceItsNodeAgentIsBack(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	b.execAnswers(1, "") // the health check doesn't pass yet
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)

	s.restart()
	s.clock.waitForTimer(t)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "starting" {
		t.Fatalf("GET before node-b's Node agent is back = %q, want still starting", got.body)
	}
	b.execAnswers(0, "")
	agent.reconnect()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	s.clock.advance(time.Second)

	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET once node-b is back = %q, want running", got.body)
	}
}
