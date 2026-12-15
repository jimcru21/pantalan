package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// Crashes (see GLOSSARY.md): an App's live container or a Database's
// container stopping when the Admin didn't stop it, as Docker's event
// stream reports it, listed with their Usage.

// usageCrash is a Crash as GET …/usage lists it.
type usageCrash struct {
	At          string `json:"at"`
	ExitCode    *int   `json:"exit_code"`
	OutOfMemory bool   `json:"out_of_memory"`
}

// dockerEvent is action of the container with ID id, with attrs (its
// name, labels, exit code), at at, as Docker's event stream reports it.
func dockerEvent(action, id string, attrs map[string]string, at time.Time) nodeinfo.Event {
	ev := nodeinfo.Event{Action: action, TimeNano: at.UnixNano()}
	ev.Actor.ID, ev.Actor.Attributes = id, attrs
	return ev
}

// dockerReports has Docker report action of the container with ID id at
// the clock's now, with exitCode unless it is "", and returns once
// Pantalan has heard it.
func (s *seam) dockerReports(action, id, exitCode string) {
	s.t.Helper()
	attrs, ok := s.runtime.attributesOf(id)
	if !ok {
		s.t.Fatalf("no container %s", id)
	}
	if exitCode != "" {
		attrs["exitCode"] = exitCode
	}
	s.events.send(dockerEvent(action, id, attrs, s.clock.Now()))
}

// dbContainer is the ID of the Database's container.
func (s *seam) dbContainer(db string) string {
	s.t.Helper()
	c, ok := s.runtime.databaseContainer(db)
	if !ok {
		s.t.Fatalf("no container of Database %s", db)
	}
	return c.id
}

func TestADieWithNoAdminActionIsACrashWithItsExitCodeAndAnOOMOneOutOfMemory(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")

	s.clock.advance(time.Minute)
	s.dockerReports("die", s.liveContainer(app), "1")
	diedAt := s.clock.Now().UTC().Format(time.RFC3339)
	s.clock.advance(time.Minute)
	// The kernel's kill for memory, then the die it causes: one Crash.
	s.dockerReports("oom", s.dbContainer(db), "")
	s.dockerReports("die", s.dbContainer(db), "137")

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if len(u.Crashes) != 1 || u.Crashes[0].At != diedAt || u.Crashes[0].ExitCode == nil || *u.Crashes[0].ExitCode != 1 || u.Crashes[0].OutOfMemory {
		t.Errorf("the App's crashes = %+v, want one at %s with exit code 1", u.Crashes, diedAt)
	}
	d := s.usage("/api/v1/databases/"+db+"/usage", "1h")
	if len(d.Crashes) != 1 || !d.Crashes[0].OutOfMemory {
		t.Errorf("the Database's crashes = %+v, want one, out of memory", d.Crashes)
	}
}

func TestStopRestartANewDeploymentARestoreAndASizeChangeMakeNoCrash(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")

	s.appAction(app, "stop")
	s.appAction(app, "start")
	s.appAction(app, "restart")
	s.deploy(app, "")
	s.runQueued()

	s.databaseAction(db, "restart")
	s.waitForDatabase(db)
	s.databaseAction(db, "stop")
	s.databaseAction(db, "start")
	s.waitForDatabase(db)
	backup := s.backupWith(db, "PGDMP the data")
	if got := s.restore(db, backup); got.status != http.StatusAccepted {
		t.Fatalf("POST restore = %d %q, want 202", got.status, got.body)
	}
	s.waitForRestore(db)
	if got := s.changeSize(db, "large"); got.status != http.StatusOK {
		t.Fatalf("PUT size = %d %q, want 200", got.status, got.body)
	}
	s.waitForDatabase(db)

	if u := s.usage("/api/v1/apps/"+app+"/usage", "1h"); len(u.Crashes) != 0 {
		t.Errorf("the App's crashes = %+v, want none", u.Crashes)
	}
	if u := s.usage("/api/v1/databases/"+db+"/usage", "1h"); len(u.Crashes) != 0 {
		t.Errorf("the Database's crashes = %+v, want none", u.Crashes)
	}
}

func TestCrashesAreListedByRangeKept7DaysAndDeletedWithTheirAppOrDatabase(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")
	first := s.clock.Now()
	s.dockerReports("die", s.liveContainer(app), "2")
	s.dockerReports("die", s.dbContainer(db), "1")
	s.clock.advance(2 * time.Hour)
	s.dockerReports("die", s.liveContainer(app), "3")

	if u := s.usage("/api/v1/apps/"+app+"/usage", "1h"); len(u.Crashes) != 1 || *u.Crashes[0].ExitCode != 3 {
		t.Errorf("1h crashes = %+v, want only the last, exit code 3", u.Crashes)
	}
	if u := s.usage("/api/v1/apps/"+app+"/usage", "24h"); len(u.Crashes) != 2 || *u.Crashes[0].ExitCode != 2 || *u.Crashes[1].ExitCode != 3 {
		t.Errorf("24h crashes = %+v, want both, oldest first", u.Crashes)
	}

	crashes := func(subject string) int {
		t.Helper()
		// No range reaches past 7 days: only the store shows one older is gone.
		got, err := s.store.ListCrashes(t.Context(), subject, time.Time{}, first.Add(30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := crashes(db); n != 1 {
		t.Fatalf("the Database's crashes = %d, want 1 before it is deleted", n)
	}
	if got := s.do(http.MethodDelete, "/api/v1/databases/"+db, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the Database = %d %q", got.status, got.body)
	}
	if n := crashes(db); n != 0 {
		t.Errorf("the Database's crashes after deleting it = %d, want none", n)
	}

	s.clock.advance(7*24*time.Hour - time.Hour)
	s.usageMinute() // the first Crash is now over 7 days old
	if n := crashes(app); n != 1 {
		t.Errorf("the App's crashes after 7 days = %d, want 1: the first deleted", n)
	}
	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q", got.status, got.body)
	}
	if n := crashes(app); n != 0 {
		t.Errorf("the App's crashes after deleting it = %d, want none", n)
	}
}

func TestACrashNotifiesButOneOutOfMemoryLeavesThatToItsOwnNotification(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")

	s.dockerReports("oom", s.dbContainer(db), "")
	s.dockerReports("die", s.dbContainer(db), "137")
	s.wantNoNotification("after an out-of-memory kill, whose watch notifies of it")

	s.dockerReports("die", s.liveContainer(app), "1")
	n := s.onlyNotification("after the App crashed")
	if n.Kind != "crashed" || n.Subject.ID != app || n.Subject.AppID != app || n.Message != "web in default crashed with exit code 1" {
		t.Errorf("Notification = %+v, want a crashed of web in default, with its exit code", n)
	}
}
