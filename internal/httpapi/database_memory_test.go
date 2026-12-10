package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// A Database's memory and CPU on its Overview, and the notice of an
// out-of-memory kill.

// watchOutOfMemory runs the DatabaseService's watch of out-of-memory
// kills until the test ends, and returns once it watches.
func (s *seam) watchOutOfMemory() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	databases := s.databases
	go func() {
		defer close(done)
		databases.WatchOutOfMemory(ctx)
	}()
	s.t.Cleanup(func() { cancel(); <-done })
	for !s.runtime.watchingOutOfMemory(domain.DatabaseLabel) {
		time.Sleep(time.Millisecond)
	}
}

func (s *seam) dismissOutOfMemory(id string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/databases/"+id+"/out-of-memory", "", withToken(adminToken))
}

func TestADatabaseKilledForMemoryShowsANoticeUntilDismissed(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.watchOutOfMemory()
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "out_of_memory_at") != nil {
		t.Fatalf("GET before any kill = %q, want no out_of_memory_at", got.body)
	}

	at := time.Date(2026, 1, 1, 3, 4, 5, 0, time.UTC)
	s.runtime.killOutOfMemory(id, at)
	got := s.get("/api/v1/databases/"+id, withToken(adminToken))
	if field(t, got, "out_of_memory_at") != "2026-01-01T03:04:05Z" {
		t.Fatalf("GET after the kill = %q, want out_of_memory_at 2026-01-01T03:04:05Z", got.body)
	}

	if got := s.dismissOutOfMemory(id); got.status != http.StatusNoContent {
		t.Fatalf("DELETE out-of-memory = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "out_of_memory_at") != nil {
		t.Errorf("GET after dismissing = %q, want no out_of_memory_at", got.body)
	}
	if got := s.dismissOutOfMemory("nope"); got.status != http.StatusNotFound {
		t.Errorf("DELETE out-of-memory of no Database = %d, want 404", got.status)
	}

	// A kill in a container that is no Database's changes nothing.
	s.runtime.killOutOfMemory("nope", at)
}

func TestASizeChangeClearsTheOutOfMemoryNotice(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.watchOutOfMemory()
	s.runtime.killOutOfMemory(id, s.clock.Now())

	if got := s.changeSize(id, "medium"); got.status != http.StatusOK || field(t, got, "out_of_memory_at") != nil {
		t.Fatalf("PUT size = %d %q, want 200 and no out_of_memory_at", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "out_of_memory_at") != nil {
		t.Errorf("GET after the Size change = %q, want no out_of_memory_at", got.body)
	}
}

func TestARunningDatabasesMemoryAndCPUAreItsContainersStats(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	stopped := s.runningDatabaseID("old")
	s.databaseAction(stopped, "stop")
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			{ID: "c-other", State: "running"},
			{ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: id}},
			{ID: "c-old", State: "exited", Labels: map[string]string{domain.DatabaseLabel: stopped}},
		}
		d.stats = map[string]nodeinfo.ContainerStats{
			"c-other": {MemUsed: 1, MemLimit: 2},
			"c-db":    {MemUsed: 100 << 20, MemLimit: 256 << 20, CPUPercent: 12.5, HasCPU: true},
		}
	})

	got := s.get("/api/v1/databases/"+id+"/stats", withToken(adminToken))
	if got.status != http.StatusOK || field(t, got, "memory_used") != float64(100<<20) ||
		field(t, got, "memory_limit") != float64(256<<20) || field(t, got, "cpu") != 0.125 {
		t.Errorf("GET stats = %d %q, want 100 MiB of 256 MiB and CPU 0.125", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+stopped+"/stats", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("GET stats of a stopped Database = %d %q, want 409", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/nope/stats", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET stats of no Database = %d, want 404", got.status)
	}

	s.docker.change(func(d *fakeDocker) { d.down = errors.New("docker: connection refused") })
	if got := s.get("/api/v1/databases/"+id+"/stats", withToken(adminToken)); got.status != http.StatusServiceUnavailable {
		t.Errorf("GET stats with Docker down = %d, want 503", got.status)
	}
}
