package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Stop, Start, Restart and Delete of a Database. A Database's data is on
// its volume, read off the runtime fake.

// databaseAction POSTs to /api/v1/databases/{id}/{action} and returns
// the Database it answers with.
func (s *seam) databaseAction(id, action string) response {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/"+action, "", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("POST %s = %d %q, want 200", action, got.status, got.body)
	}
	return got
}

func TestAStoppedDatabaseStaysStoppedAndStartsAgainWithItsData(t *testing.T) {
	s := newSeam(t)
	id := s.createDatabase("main")
	s.waitForDatabase(id)
	c, _ := s.runtime.databaseContainer(id)
	if c.stopTimeout <= 10*time.Second {
		t.Errorf("stop timeout = %s, want longer than Docker's 10s", c.stopTimeout)
	}
	s.runtime.writeVolume(c.mounts[0].Volume, "orders")

	if got := s.databaseAction(id, "stop"); field(t, got, "state") != "stopped" {
		t.Errorf("POST stop = %q, want stopped", got.body)
	}
	if running, _ := s.runtime.Running(t.Context(), "pantalan-db-"+id); running {
		t.Error("the container still runs after Stop")
	}
	s.restartDatabases()
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "stopped" {
		t.Errorf("GET after Pantalan restarts = %q, want still stopped", got.body)
	}

	if got := s.databaseAction(id, "start"); field(t, got, "state") != "starting" {
		t.Errorf("POST start = %q, want starting", got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after Start = %q, want running", got.body)
	}
	if data := s.runtime.volume(c.mounts[0].Volume); data != "orders" {
		t.Errorf("volume after Stop and Start = %q, want the data kept", data)
	}
}

// volumeOf is the name of the Database's volume.
func (s *seam) volumeOf(id string) string {
	s.t.Helper()
	c, ok := s.runtime.databaseContainer(id)
	if !ok || len(c.mounts) != 1 {
		s.t.Fatalf("no container with a volume runs Database %s", id)
	}
	return c.mounts[0].Volume
}

func TestADatabaseThatFailedItsFirstStartStartsAgainFromAnEmptyVolume(t *testing.T) {
	s := newSeam(t)
	s.runtime.crashSaying("initdb: error: could not write to file\n")
	id := s.createDatabase("main")
	if got := s.waitForDatabase(id); field(t, got, "state") != "failed" {
		t.Fatalf("GET = %q, want failed", got.body)
	}
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "half a data directory")
	s.runtime.stopCrashing()

	s.databaseAction(id, "start")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after Start = %q, want running", got.body)
	}
	if data := s.runtime.volume(volume); data != "" {
		t.Errorf("volume after Start = %q, want it emptied first", data)
	}
}

func TestADatabaseThatHasRunKeepsItsDataWhenItFailsAndRestarts(t *testing.T) {
	s := newSeam(t)
	id := s.createDatabase("main")
	s.waitForDatabase(id)
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "orders")
	before, _ := s.runtime.Running(t.Context(), "pantalan-db-"+id)

	if got := s.databaseAction(id, "start"); field(t, got, "state") != "running" {
		t.Errorf("POST start on a running Database = %q, want it left running", got.body)
	}
	s.runtime.crashSaying("FATAL: could not map anonymous shared memory\n")
	if got := s.databaseAction(id, "restart"); field(t, got, "state") != "starting" {
		t.Errorf("POST restart = %q, want starting", got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "anonymous shared memory") {
		t.Fatalf("GET after a failed Restart = %q, want failed with its log lines", got.body)
	}
	s.runtime.stopCrashing()
	s.databaseAction(id, "start")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || !before {
		t.Errorf("GET after Start = %q, want running", got.body)
	}
	if data := s.runtime.volume(volume); data != "orders" {
		t.Errorf("volume after a failed Restart and a Start = %q, want the data kept", data)
	}
}

func TestStoppingAStartingDatabaseKeepsItStopped(t *testing.T) {
	s := newSeam(t)
	s.runtime.execAnswers(1, "no response")
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)

	if got := s.databaseAction(id, "stop"); field(t, got, "state") != "stopped" {
		t.Errorf("POST stop = %q, want stopped", got.body)
	}
	s.runtime.execAnswers(0, "")
	s.clock.advance(3 * time.Minute)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "stopped" {
		t.Errorf("GET after the start's timeout = %q, want still stopped", got.body)
	}
}

func TestDeletingADatabaseRemovesItsContainerAndVolume(t *testing.T) {
	s := newSeam(t)
	id := s.createDatabase("main")
	s.waitForDatabase(id)
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "orders")

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET a deleted Database = %d, want 404", got.status)
	}
	if _, ok := s.runtime.databaseContainer(id); ok {
		t.Error("a container still runs the deleted Database")
	}
	if s.runtime.hasVolume(volume) {
		t.Error("the deleted Database's volume is still there")
	}
}

func TestAnUnknownDatabaseIDIsNotFound(t *testing.T) {
	s := newSeam(t)
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/databases/nope/stop"},
		{http.MethodPost, "/api/v1/databases/nope/start"},
		{http.MethodPost, "/api/v1/databases/nope/restart"},
		{http.MethodDelete, "/api/v1/databases/nope"},
	} {
		if got := s.do(req.method, req.path, "", withToken(adminToken)); got.status != http.StatusNotFound {
			t.Errorf("%s %s = %d %q, want 404", req.method, req.path, got.status, got.body)
		}
	}
}

func TestDeletingAProjectThatStillHasADatabaseIsAConflict(t *testing.T) {
	s := newSeam(t)
	id := s.createDatabase("main")
	s.waitForDatabase(id)

	got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", withToken(adminToken))
	if got.status != http.StatusConflict || !strings.Contains(got.body, "Databases") {
		t.Errorf("DELETE a Project with a Database = %d %q, want 409 naming its Databases", got.status, got.body)
	}
	if _, ok := s.runtime.networkList()["pantalan-"+s.project()]; !ok {
		t.Error("the Project's network is gone after the refused deletion")
	}
	s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken))
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Errorf("DELETE the Project once its Database is gone = %d %q, want 204", got.status, got.body)
	}
}
