package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

// Changing a Database's Size: a new container on the same volume, with
// the new Size's limits and engine settings.

// changeSize PUTs size to the Database's size route.
func (s *seam) changeSize(id, size string) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/databases/"+id+"/size", `{"size":"`+size+`"}`, withToken(adminToken))
}

func TestARunningDatabaseComesBackRunningAtItsNewSizeWithItsData(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "orders")

	got := s.changeSize(id, "large")
	if got.status != http.StatusOK || field(t, got, "size") != "large" || field(t, got, "state") != "starting" {
		t.Fatalf("PUT size large = %d %q, want 200, large and starting", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "size") != "large" {
		t.Errorf("GET after the change = %q, want running at large", got.body)
	}
	c, _ := s.runtime.databaseContainer(id)
	if c.cpus != 1 || c.memory != 1<<30 || !containsRun(c.args, []string{"-c", "max_connections=100"}) {
		t.Errorf("container = %v CPUs, %d bytes, args %q; want Large's limits and settings", c.cpus, c.memory, c.args)
	}
	if data := s.runtime.volume(volume); data != "orders" || s.volumeOf(id) != volume {
		t.Errorf("volume after the change = %q, want the same volume with the data kept", data)
	}

	// Shrinking isn't checked against what the Database uses.
	if got := s.changeSize(id, "small"); got.status != http.StatusOK {
		t.Fatalf("PUT size small = %d %q, want 200", got.status, got.body)
	}
	s.waitForDatabase(id)
	if c, _ := s.runtime.databaseContainer(id); c.memory != 256<<20 {
		t.Errorf("container memory after shrinking = %d, want 256 MB", c.memory)
	}
	if got := s.get("/api/v1/nodes/node/capacity", withToken(adminToken)); field(t, got, "committed_memory") != float64(256<<20) {
		t.Errorf("GET capacity = %q, want the Database counted at its new Size", got.body)
	}
}

func TestAStoppedDatabaseStaysStoppedAtItsNewSizeUntilStarted(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.databaseAction(id, "stop")

	if got := s.changeSize(id, "medium"); got.status != http.StatusOK || field(t, got, "state") != "stopped" || field(t, got, "size") != "medium" {
		t.Fatalf("PUT size of a stopped Database = %d %q, want 200, medium and stopped", got.status, got.body)
	}
	if running, _ := s.runtime.Running(t.Context(), "pantalan-db-"+id); running {
		t.Error("a container runs the stopped Database after its Size changed")
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "stopped" {
		t.Errorf("GET after the change = %q, want still stopped", got.body)
	}

	s.databaseAction(id, "start")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after Start = %q, want running", got.body)
	}
	if c, _ := s.runtime.databaseContainer(id); c.memory != 512<<20 {
		t.Errorf("container memory after Start = %d, want Medium's 512 MB", c.memory)
	}
}

func TestADatabaseThatFailsAtItsNewSizeIsFailedAndCanBeChangedBack(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "orders")

	s.runtime.crashSaying("FATAL: could not map anonymous shared memory\n")
	s.changeSize(id, "2xlarge")
	got := s.waitForDatabase(id)
	if field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "anonymous shared memory") {
		t.Fatalf("GET after a failed start at the new Size = %q, want failed with its log lines", got.body)
	}

	s.runtime.stopCrashing()
	if got := s.changeSize(id, "small"); got.status != http.StatusOK {
		t.Fatalf("PUT the Size back = %d %q, want 200", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "size") != "small" {
		t.Errorf("GET after changing the Size back = %q, want running at small", got.body)
	}
	if data := s.runtime.volume(volume); data != "orders" {
		t.Errorf("volume after the failed change and back = %q, want the data kept", data)
	}
}

func TestASizeChangeIsRefusedForAnUnknownSizeOrDatabaseWhileStartingAndWhileABackupRuns(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")

	for _, size := range []string{"tiny", "Large", ""} {
		if got := s.changeSize(id, size); got.status != http.StatusBadRequest || field(t, got, "field") != "size" {
			t.Errorf("PUT size %q = %d %q, want 400 about size", size, got.status, got.body)
		}
	}
	if got := s.changeSize("nope", "large"); got.status != http.StatusNotFound {
		t.Errorf("PUT size of an unknown Database = %d %q, want 404", got.status, got.body)
	}

	s.runtime.execAnswers(2, "127.0.0.1:5432 - no response")
	starting := s.createDatabase("starting")
	s.clock.waitForTimer(t)
	if got := s.changeSize(starting, "large"); got.status != http.StatusConflict || !strings.Contains(got.body, "starting") {
		t.Errorf("PUT size while starting = %d %q, want 409 about it starting", got.status, got.body)
	}
	s.runtime.execAnswers(0, "")

	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	if got := s.changeSize(id, "large"); got.status != http.StatusConflict || !strings.Contains(got.body, "Backup") {
		t.Errorf("PUT size while backing up = %d %q, want 409 about the Backup", got.status, got.body)
	}
	held.finish()
	s.waitForBackup(id, backup)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "size") != "small" || field(t, got, "state") != "running" {
		t.Errorf("GET after the refused changes = %q, want still small and running", got.body)
	}
}
