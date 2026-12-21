package httpapi_test

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Database work on an added App Node and that Node's Node refresh never
// overlap, since upgrading Docker can restart it: the refresh waits for
// the work running there, and what arrives while one runs, or waits to,
// is refused.

// heldDatabaseWork starts work on Databases on node-b, the Database id
// running there among them, that holds until finish.
type heldDatabaseWork func(s *seam, b *fakeRuntime, id string) (finish func())

// startingOn waits until Database id's health check has failed on b, so
// its start holds; finish lets it pass and wants the Database running.
func (s *seam) startingOn(b *fakeRuntime, id string) (finish func()) {
	s.t.Helper()
	s.clock.waitForTimer(s.t)
	return func() {
		s.t.Helper()
		b.execAnswers(0, "")
		s.clock.advance(time.Second)
		if got := s.waitForDatabase(id); field(s.t, got, "state") != "running" {
			s.t.Errorf("GET once its health check passes = %q, want running", got.body)
		}
	}
}

func TestANodeRefreshWaitsForTheDatabaseWorkOnItsAppNode(t *testing.T) {
	for name, held := range map[string]heldDatabaseWork{
		"a Backup": func(s *seam, b *fakeRuntime, id string) func() {
			dump := b.holdStreams()
			s.backUp(id)
			<-dump.logs
			return dump.finish
		},
		"a restore, past its Before restore Backup": func(s *seam, b *fakeRuntime, id string) func() {
			old := s.backUp(id)
			s.waitForBackup(id, old)
			before := b.holdStreams()
			s.restore(id, old)
			<-before.logs
			load := b.holdStreams()
			before.finish()
			<-load.logs
			return load.finish
		},
		"a create": func(s *seam, b *fakeRuntime, _ string) func() {
			b.execAnswers(1, "no response")
			return s.startingOn(b, s.createDatabase("other"))
		},
		"a start": func(s *seam, b *fakeRuntime, id string) func() {
			s.databaseAction(id, "stop")
			b.execAnswers(1, "no response")
			s.databaseAction(id, "start")
			return s.startingOn(b, id)
		},
		"a restart": func(s *seam, b *fakeRuntime, id string) func() {
			b.execAnswers(1, "no response")
			s.databaseAction(id, "restart")
			return s.startingOn(b, id)
		},
		"another Size": func(s *seam, b *fakeRuntime, id string) func() {
			b.execAnswers(1, "no response")
			s.changeSize(id, "medium")
			return s.startingOn(b, id)
		},
		"a password change": func(s *seam, b *fakeRuntime, id string) func() {
			statement := b.holdExecs()
			s.t.Cleanup(statement.finish) // the server closes once it has answered
			answered := make(chan response, 1)
			go func() { answered <- s.changePassword(id, "N3wPassword") }()
			<-statement.logs
			return func() {
				statement.finish()
				if got := <-answered; got.status != http.StatusNoContent {
					s.t.Errorf("POST the password = %d %q, want 204", got.status, got.body)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			node, _, agent := s.readyAppNode("node-b")
			s.onNode(node)
			id := s.runningDatabaseID("main")
			upgrade := agent.packages.hold()
			finish := held(s, s.appNode(node), id)

			s.refreshTicks <- time.Time{}

			upgrade.beginsOnlyAfter(t, finish)
		})
	}
}

// beginsOnlyAfter wants the held upgrade not to have begun until finish
// ends the work its Node refresh waits for, then lets it go.
func (u *heldUpgrade) beginsOnlyAfter(t *testing.T, finish func()) {
	t.Helper()
	select {
	case <-u.began:
		t.Fatal("Docker's upgrade began on node-b during the work")
	case <-time.After(100 * time.Millisecond):
	}
	finish()
	u.waitBegan(t)
	close(u.release)
}

func TestANodeRefreshWaitsForADatabaseStillStartingWhenPantalanRestarted(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	b.execAnswers(1, "no response")
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)
	s.restart()
	agent.reconnect()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	finish := s.startingOn(b, id)
	upgrade := agent.packages.hold()

	s.refreshTicks <- time.Time{}

	upgrade.beginsOnlyAfter(t, finish)
}

func TestAScheduledBackupDueDuringItsAppNodesRefreshIsTakenByACheckAfterItAndHoldsNoOtherUp(t *testing.T) {
	s := newSeam(t)
	nodeB, _, agent := s.readyAppNode("node-b")
	nodeC, _, _ := s.readyAppNode("node-c")
	s.onNode(nodeB)
	onB := s.runningDatabaseID("on b")
	s.onNode(nodeC)
	onC := s.runningDatabaseID("on c")
	upgrade := s.startRefresh(agent)

	tick(s.backupTicks)

	s.wantScheduled(onB, "during node-b's Node refresh")
	s.wantScheduled(onC, "during node-b's Node refresh", "2026-01-02T03:04:05Z done")
	if ns := s.listNotifications(); len(ns) != 0 {
		t.Errorf("Notifications = %+v, want none about the Backup skipped", ns)
	}
	if got := s.get("/api/v1/databases/"+onB, withToken(adminToken)); strings.Contains(got.body, "scheduled_backup_failed") {
		t.Errorf("GET the Database skipped = %q, want no warning", got.body)
	}

	close(upgrade.release)
	s.waitRefreshed(nodeB)
	tick(s.backupTicks)
	s.wantScheduled(onB, "after node-b's Node refresh", "2026-01-02T03:04:05Z done")
}

func TestDatabaseWorkThatArrivesWhileItsAppNodesRefreshRunsOrWaitsIsRefusedAndChangesNothing(t *testing.T) {
	// Each has node-b's Node refresh under way, and returns what ends it.
	for name, underWay := range map[string]func(s *seam, b *fakeRuntime, agent *fakeNodeAgent, busy string) (end func()){
		"runs": func(s *seam, _ *fakeRuntime, agent *fakeNodeAgent, _ string) func() {
			upgrade := s.startRefresh(agent)
			return func() { close(upgrade.release) }
		},
		"waits": func(s *seam, b *fakeRuntime, agent *fakeNodeAgent, busy string) func() {
			upgrade := agent.packages.hold()
			dump := b.holdStreams()
			s.backUp(busy)
			<-dump.logs
			s.refreshTicks <- time.Time{}
			time.Sleep(100 * time.Millisecond) // the refresh waits for the Backup
			return func() {
				dump.finish()
				upgrade.waitBegan(s.t)
				close(upgrade.release)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			node, _, agent := s.readyAppNode("node-b")
			s.onNode(node)
			b := s.appNode(node)
			id, stopped, failed, busy := s.runningDatabaseID("main"), s.runningDatabaseID("stopped"), s.runningDatabaseID("failed"), s.runningDatabaseID("busy")
			old := s.backUp(id)
			s.waitForBackup(id, old)
			s.databaseAction(stopped, "stop")
			b.crashSaying("FATAL: could not map anonymous shared memory\n")
			s.databaseAction(failed, "restart")
			s.waitForDatabase(failed)
			b.stopCrashing()
			end := underWay(s, b, agent, busy)
			stored := func() string {
				return s.get("/api/v1/databases?project_id="+s.project(), withToken(adminToken)).body + s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken)).body
			}
			before := stored()

			main := "/api/v1/databases/" + id
			for _, a := range []struct{ desc, method, path, body string }{
				{"create", http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "other", "node_id", strconv.Quote(node))},
				{"start a stopped one", http.MethodPost, "/api/v1/databases/" + stopped + "/start", ""},
				{"start a failed one", http.MethodPost, "/api/v1/databases/" + failed + "/start", ""},
				{"restart", http.MethodPost, main + "/restart", ""},
				{"change the Size", http.MethodPut, main + "/size", `{"size":"medium"}`},
				{"change the password", http.MethodPost, main + "/password", `{"password":"N3wPassword"}`},
				{"back up", http.MethodPost, main + "/backups", ""},
				{"restore", http.MethodPost, main + "/backups/" + old + "/restore", ""},
			} {
				got := s.do(a.method, a.path, a.body, withToken(adminToken))
				if got.status != http.StatusConflict || !strings.Contains(got.body, "Docker on the App Node node-b is being brought up to date; try again once that has ended") {
					t.Errorf("%s = %d %q, want 409 saying node-b's Docker is being brought up to date", a.desc, got.status, got.body)
				}
			}

			if after := stored(); after != before {
				t.Errorf("the Databases and main's Backups after the refused work = %s\nwant them as before: %s", after, before)
			}
			if got := s.passwordOf(id); got != "Secret123abc" {
				t.Errorf("the password after the refused change = %v, want the old one", got)
			}
			end()
			s.waitRefreshed(node)
			s.databaseAction(id, "restart")
			if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
				t.Errorf("GET after a Restart once the refresh ended = %q, want running", got.body)
			}
		})
	}
}

func TestRestartingADatabaseStillStartingWhileANodeRefreshWaitsForItIsRefusedAndItsStartGoesOn(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	b.execAnswers(1, "no response")
	id := s.createDatabase("main")
	finish := s.startingOn(b, id)
	upgrade := agent.packages.hold()
	s.refreshTicks <- time.Time{}
	time.Sleep(100 * time.Millisecond) // the refresh waits for the start

	if got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/restart", "", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "node-b") {
		t.Errorf("POST restart = %d %q, want 409 naming node-b", got.status, got.body)
	}

	upgrade.beginsOnlyAfter(t, finish) // finish wants it running
}

func TestWorkThatStartsNoContainerIsntRefusedDuringItsAppNodesRefresh(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	running, stopped := s.runningDatabaseID("running"), s.runningDatabaseID("stopped")
	s.databaseAction(stopped, "stop")
	b.execAnswers(1, "no response")
	starting := s.createDatabase("starting")
	finish := s.startingOn(b, starting)
	upgrade := agent.packages.hold()
	s.refreshTicks <- time.Time{}
	time.Sleep(100 * time.Millisecond) // the refresh waits for the start

	if got := s.databaseAction(running, "start"); field(t, got, "state") != "running" {
		t.Errorf("POST start of a running Database = %q, want it left running", got.body)
	}
	if got := s.databaseAction(starting, "start"); field(t, got, "state") != "starting" {
		t.Errorf("POST start of a starting Database = %q, want it left starting", got.body)
	}
	if got := s.changeSize(running, "small"); got.status != http.StatusOK || field(t, got, "state") != "running" {
		t.Errorf("PUT the Size it has = %d %q, want 200, running", got.status, got.body)
	}
	if got := s.changeSize(stopped, "medium"); got.status != http.StatusOK || field(t, got, "size") != "medium" || field(t, got, "state") != "stopped" {
		t.Errorf("PUT a stopped Database's Size = %d %q, want 200, medium and stopped", got.status, got.body)
	}

	upgrade.beginsOnlyAfter(t, finish)
}

func TestDatabaseWorkThatFailsOrIsCutShortGivesItsShareOfItsAppNodeBack(t *testing.T) {
	for name, work := range map[string]func(s *seam, b *fakeRuntime, id string){
		"a Backup that fails": func(s *seam, b *fakeRuntime, id string) {
			b.streamAnswers(1, "", "pg_dump: error: connection lost\n")
			s.waitForBackup(id, s.backUp(id))
		},
		"a restore that fails": func(s *seam, b *fakeRuntime, id string) {
			old := s.backUp(id)
			s.waitForBackup(id, old)
			b.restoreAnswers(1, "pg_restore: error: out of memory\n")
			s.restore(id, old)
			s.waitForRestore(id)
		},
		"a start that fails": func(s *seam, b *fakeRuntime, id string) {
			b.crashSaying("FATAL: could not map anonymous shared memory\n")
			s.databaseAction(id, "restart")
			s.waitForDatabase(id)
		},
		"a start Stop ends": func(s *seam, b *fakeRuntime, id string) {
			b.execAnswers(1, "no response")
			s.databaseAction(id, "restart")
			s.startingOn(b, id)
			s.databaseAction(id, "stop")
		},
		"a start Delete ends": func(s *seam, b *fakeRuntime, id string) {
			b.execAnswers(1, "no response")
			s.databaseAction(id, "restart")
			s.startingOn(b, id)
			if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
				s.t.Errorf("DELETE = %d %q, want 204", got.status, got.body)
			}
		},
		"a Size too large for its Node": func(s *seam, b *fakeRuntime, id string) {
			b.nodeHas(1, 1<<30)
			if got := s.changeSize(id, "xlarge"); got.status != http.StatusBadRequest {
				s.t.Errorf("PUT a Size over node-b's = %d %q, want 400", got.status, got.body)
			}
			if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "other", "size", `"xlarge"`, "node_id", strconv.Quote(s.appNodeID)), withToken(adminToken)); got.status != http.StatusBadRequest || field(s.t, got, "field") != "size" {
				s.t.Errorf("POST a Database over node-b's = %d %q, want 400 about size", got.status, got.body)
			}
		},
		"a password its engine refuses": func(s *seam, b *fakeRuntime, id string) {
			b.execAnswers(1, "ERROR:  role \"shop\" does not exist")
			s.changePassword(id, "N3wPassword")
		},
		"a Backup and a restore refused for an Upgrade": func(s *seam, _ *fakeRuntime, id string) {
			old := s.backUp(id)
			s.waitForBackup(id, old)
			s.findRelease("v1.3.0")
			s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))
			for _, path := range []string{"/backups", "/backups/" + old + "/restore"} {
				if got := s.do(http.MethodPost, "/api/v1/databases/"+id+path, "", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "Upgrade") {
					s.t.Errorf("POST %s during an Upgrade = %d %q, want 409 about the Upgrade", path, got.status, got.body)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			node, _, agent := s.readyAppNode("node-b")
			s.onNode(node)
			work(s, s.appNode(node), s.runningDatabaseID("main"))

			upgrade := s.startRefresh(agent)
			close(upgrade.release)
		})
	}
}

func TestANodeRefreshThatFailsLetsDatabaseWorkGoOnAfterwards(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	id := s.runningDatabaseID("main")
	agent.packages.failWith(errors.New("E: Could not get lock /var/lib/dpkg/lock-frontend"))
	close(s.startRefresh(agent).release)
	s.waitRefreshed(node)

	if listed := s.waitForBackup(id, s.backUp(id)); !strings.Contains(listed.body, `"state":"done"`) {
		t.Errorf("GET backups = %q, want the Backup done", listed.body)
	}
}

func TestDatabasesOnPantalansNodeArentRefusedDuringAnAppNodesRefresh(t *testing.T) {
	s := newSeam(t)
	s.appNodeID = "node"
	_, _, agent := s.readyAppNode("node-b")
	upgrade := s.startRefresh(agent)
	defer close(upgrade.release)

	id := s.runningDatabaseID("main")
	old := s.backUp(id)
	s.waitForBackup(id, old)
	if got := s.restore(id, old); got.status != http.StatusAccepted {
		t.Errorf("POST restore = %d %q, want 202", got.status, got.body)
	}
	s.waitForRestore(id)
	if got := s.changePassword(id, "N3wPassword"); got.status != http.StatusNoContent {
		t.Errorf("POST a password = %d %q, want 204", got.status, got.body)
	}
	if got := s.changeSize(id, "medium"); got.status != http.StatusOK {
		t.Errorf("PUT a Size = %d %q, want 200", got.status, got.body)
	}
	s.waitForDatabase(id)
	s.databaseAction(id, "restart")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after a Restart = %q, want running", got.body)
	}
}
