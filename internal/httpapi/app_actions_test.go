package httpapi_test

import (
	"net/http"
	"testing"
)

// Stop and Start of an App: they act on its live Deployment's container,
// whose state is read off the runtime fake, and record its run state.

// appAction POSTs to /api/v1/apps/{id}/{action} and returns the App it
// answers with.
func (s *seam) appAction(id, action string) response {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/apps/"+id+"/"+action, "", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("POST %s = %d %q, want 200", action, got.status, got.body)
	}
	return got
}

// running is whether the container with ID id runs.
func (s *seam) running(id string) bool {
	s.t.Helper()
	running, err := s.runtime.Running(s.t.Context(), id)
	if err != nil {
		s.t.Fatalf("container %s: %v", id, err)
	}
	return running
}

func TestStoppingAnAppStopsItsLiveContainerAndRecordsItStopped(t *testing.T) {
	s := newSeam(t)
	app, ctr := s.liveApp("shop")
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "run_state") != "running" {
		t.Errorf("GET a live App = %q, want running", got.body)
	}

	if got := s.appAction(app, "stop"); field(t, got, "run_state") != "stopped" {
		t.Errorf("POST stop = %q, want stopped", got.body)
	}
	if s.running(ctr) {
		t.Error("the container still runs after Stop")
	}
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "run_state") != "stopped" {
		t.Errorf("GET after Stop = %q, want stopped", got.body)
	}
}
