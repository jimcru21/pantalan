package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// What the Dashboard shows about running Apps and Databases comes back
// from an added App Node too: their Logs, Usage, Traffic and Crashes.

func TestTheAppLogAndDatabaseLogOfAProjectOnAnAddedAppNodeStreamFromThatNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.appNodeID = node
	b := s.appNode(node)
	app, ctr := s.liveApp("web")
	db, dbCtr := s.runningDatabase("main")
	b.print(ctr, "listening on node-b\n")
	b.print(dbCtr, "ready on node-b\n")

	es := s.stream(appLogPath(app), withToken(adminToken))
	if text, _ := textUntil(t, es, "listening on node-b\n"); text != "listening on node-b\n" {
		t.Errorf("the App Log = %q, want node-b's container's output", text)
	}
	b.print(ctr, "a request\n")
	if text, _ := textUntil(t, es, "a request\n"); text != "a request\n" {
		t.Errorf("then = %q, want the new line", text)
	}

	es = s.stream(databaseLogPath(db), withToken(adminToken))
	if text, _ := textUntil(t, es, "ready on node-b\n"); text != "ready on node-b\n" {
		t.Errorf("the Database Log = %q, want node-b's container's output", text)
	}
}

func TestTheUsageOfAnAppAndADatabaseOnAnAddedAppNodeIsReadThereAndShowsOver7Days(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.appNodeID = node
	b := s.appNode(node)
	app := s.createApp("web")
	live, status, _ := s.deployed(app)
	if status != "live" {
		t.Fatalf("the Deployment = %s, want live", status)
	}
	db := s.runningDatabaseID("main")
	s.appNodeDocker(node).change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live), {ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: db}}}
		d.stats = map[string]nodeinfo.ContainerStats{"c-web": {MemUsed: 100 << 20, MemLimit: 1 << 30}, "c-db": {MemUsed: 50 << 20, MemLimit: 512 << 20}}
	})
	if got := s.get("/api/v1/databases/"+db+"/stats", withToken(adminToken)); got.status != http.StatusOK ||
		field(t, got, "memory_used") != float64(50<<20) || field(t, got, "memory_limit") != float64(512<<20) {
		t.Errorf("GET Database stats = %d %q, want 50 MiB of 512 MiB read on node-b", got.status, got.body)
	}
	b.execAnswers(0, "12 3000000\n")  // node-b's Database's connections, data bytes
	s.clock.advance(55 * time.Second) // to 03:05:00
	s.usageMinute()

	w := s.usage("/api/v1/apps/"+app+"/usage", "7d")
	if g := w.Buckets[len(w.Buckets)-1]; val(g.MemoryUsed) != 100<<20 || val(g.MemoryLimit) != 1<<30 {
		t.Errorf("the App's last 30 minutes = %+v, want 100 MiB of 1 GiB read on node-b", g)
	}
	d := s.usage("/api/v1/databases/"+db+"/usage", "7d")
	if g := d.Buckets[len(d.Buckets)-1]; val(g.MemoryUsed) != 50<<20 || val(g.Connections) != 12 || val(g.DataBytes) != 3000000 {
		t.Errorf("the Database's last 30 minutes = %+v, want 50 MiB, 12 connections and 3000000 bytes from node-b", g)
	}
}

func TestTheTrafficAnAddedAppNodesProxyCountsIsTakenFromItEachMinute(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	s.backendOn(node)
	app := s.createApp("shop")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	agent.waitServes("shop.example.test", http.StatusOK)
	agent.request("shop.example.test")
	s.usageMinute()
	agent.request("shop.example.test")
	s.usageMinute()

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if first, second := u.Buckets[58], u.Buckets[59]; val(first.Requests) != 2 || val(first.Errors) != 0 || val(second.Requests) != 1 {
		t.Errorf("requests = %v then %v (%v 5xx), want 2 then 1, as node-b's proxy counted them", val(first.Requests), val(second.Requests), val(first.Errors))
	}
}

func TestAnAppsTrafficOnTwoAppNodesInAMinuteAddsUpWithTheSlowestP95(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	s.backendOn(node)
	app := s.createApp("shop")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	agent.waitServes("shop.example.test", http.StatusOK)
	s.usageMinute() // takes what waiting for it counted
	agent.request("shop.example.test")
	s.router.served(app, service.Traffic{Requests: 3, Errors: 1, P95: time.Hour})
	s.usageMinute()
	agent.cut() // node-b's is not taken: only the first Node's counts
	s.router.served(app, service.Traffic{Requests: 2, P95: time.Second})
	s.usageMinute()

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if both := u.Buckets[58]; val(both.Requests) != 4 || val(both.Errors) != 1 || val(both.P95Ms) != 3600000 {
		t.Errorf("the minute on both Nodes = %v requests, %v 5xx, p95 %v ms, want 4, 1 and the first Node's hour", val(both.Requests), val(both.Errors), val(both.P95Ms))
	}
	if first := u.Buckets[59]; val(first.Requests) != 2 || val(first.Errors) != 0 || val(first.P95Ms) != 1000 {
		t.Errorf("the minute node-b couldn't be reached = %v requests, %v 5xx, p95 %v ms, want the first Node's 2, 0 and 1000", val(first.Requests), val(first.Errors), val(first.P95Ms))
	}
}

// watchingOn waits until Pantalan follows the out-of-memory kills of
// both Apps and Databases on the App Node with ID node.
func (s *seam) watchingOn(node string) {
	s.t.Helper()
	b := s.appNode(node)
	for deadline := time.Now().Add(5 * time.Second); !b.watchingOutOfMemory(domain.AppLabel) || !b.watchingOutOfMemory(domain.DatabaseLabel); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("no out-of-memory watch on %s", node)
		}
	}
}

func TestACrashOrAnOutOfMemoryKillOnAnAddedAppNodeIsRecordedAndNotifiesAsOnTheFirstNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	app, _ := s.liveApp("web")
	db := s.runningDatabaseID("main")
	s.appAction(app, "restart") // Pantalan's own stop: no Crash
	s.clock.advance(time.Minute)

	attrs, _ := b.attributesOf(s.liveContainer(app))
	attrs["exitCode"] = "1"
	s.appNodeEventsOf(node).send(dockerEvent("die", s.liveContainer(app), attrs, s.clock.Now()))
	if u := s.usage("/api/v1/apps/"+app+"/usage", "1h"); len(u.Crashes) != 1 || u.Crashes[0].ExitCode == nil || *u.Crashes[0].ExitCode != 1 {
		t.Errorf("the App's crashes = %+v, want the one node-b's Docker reported, exit code 1", u.Crashes)
	}
	if n := s.onlyNotification("after a crash on node-b"); n.Kind != "crashed" || n.Subject.AppID != app {
		t.Errorf("Notification = %+v, want a crashed of the App web", n)
	}

	s.watchingOn(node)
	b.killAppOutOfMemory(app, s.clock.Now())
	if ns := s.listNotifications(); len(ns) != 2 || ns[0].Kind != "out_of_memory" || ns[0].Subject.AppID != app || ns[0].Message != "web in on "+node+" was killed for running out of memory" {
		t.Errorf("Notifications = %+v, want an out_of_memory of the App web", ns)
	}
	b.killOutOfMemory(db, s.clock.Now())
	if ns := s.listNotifications(); len(ns) != 3 || ns[0].Kind != "out_of_memory" || ns[0].Subject.ID != db {
		t.Errorf("Notifications = %+v, want the Database's out_of_memory too", ns)
	}
	if got := s.get("/api/v1/databases/"+db, withToken(adminToken)); field(t, got, "out_of_memory_at") == nil {
		t.Errorf("GET the Database = %q, want its out-of-memory notice", got.body)
	}
}

func TestTheLiveMemoryAndCPUOfAnAppAndADatabaseOnAnAddedAppNodeAreReadThere(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	live, status, _ := s.deployed(app)
	if status != "live" {
		t.Fatalf("the Deployment = %s, want live", status)
	}
	db := s.runningDatabaseID("main")
	s.appNodeDocker(node).change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live), {ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: db}}}
		d.stats = map[string]nodeinfo.ContainerStats{
			"c-web": {MemUsed: 100 << 20, MemLimit: 1 << 30, CPUPercent: 12.5, HasCPU: true},
			"c-db":  {MemUsed: 50 << 20, MemLimit: 512 << 20},
		}
	})

	if got := s.get("/api/v1/apps/"+app+"/stats", withToken(adminToken)); got.status != http.StatusOK ||
		field(t, got, "memory_used") != float64(100<<20) || field(t, got, "cpu") != 0.125 {
		t.Errorf("GET the App's stats = %d %q, want 100 MiB and CPU 0.125 read on node-b", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+db+"/stats", withToken(adminToken)); got.status != http.StatusOK ||
		field(t, got, "memory_used") != float64(50<<20) || field(t, got, "memory_limit") != float64(512<<20) {
		t.Errorf("GET the Database's stats = %d %q, want 50 MiB of 512 MiB read on node-b", got.status, got.body)
	}
}
