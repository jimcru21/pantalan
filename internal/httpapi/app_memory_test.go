package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The notice and Notification of an App's out-of-memory kill.

// watchAppsOutOfMemory runs the Deployer's watch of out-of-memory kills
// until the test ends, and returns once it watches.
func (s *seam) watchAppsOutOfMemory() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	deployer := s.deployer
	go func() {
		defer close(done)
		deployer.WatchOutOfMemory(ctx)
	}()
	s.t.Cleanup(func() { cancel(); <-done })
	for !s.runtime.watchingOutOfMemory(domain.AppLabel) {
		time.Sleep(time.Millisecond)
	}
}

func (s *seam) dismissAppOutOfMemory(id string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/apps/"+id+"/out-of-memory", "", withToken(adminToken))
}

func TestAnAppKilledForMemoryShowsANoticeUntilDismissed(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("web")
	s.watchAppsOutOfMemory()
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "out_of_memory_at") != nil {
		t.Fatalf("GET before any kill = %q, want no out_of_memory_at", got.body)
	}

	s.runtime.killAppOutOfMemory(app, time.Date(2026, 1, 1, 3, 4, 5, 0, time.UTC))
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "out_of_memory_at") != "2026-01-01T03:04:05Z" {
		t.Fatalf("GET after the kill = %q, want out_of_memory_at 2026-01-01T03:04:05Z", got.body)
	}

	if got := s.dismissAppOutOfMemory(app); got.status != http.StatusNoContent {
		t.Fatalf("DELETE out-of-memory = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "out_of_memory_at") != nil {
		t.Errorf("GET after dismissing = %q, want no out_of_memory_at", got.body)
	}
	if got := s.dismissAppOutOfMemory("nope"); got.status != http.StatusNotFound {
		t.Errorf("DELETE out-of-memory of no App = %d, want 404", got.status)
	}
}

func TestAnAppKilledForMemoryNotifiesOnceAnHourNamingTheApp(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("chat.example.test")
	s.setWebhook("https://chat.example.test/hooks/pantalan")
	app, _ := s.liveApp("web")
	s.watchAppsOutOfMemory()

	s.runtime.killAppOutOfMemory(app, s.clock.Now())

	n := s.onlyNotification("after an out-of-memory kill")
	if n.Kind != "out_of_memory" || n.Subject.ID != app || n.Subject.AppID != app || n.Subject.Name != "web" || n.Message != "web in default was killed for running out of memory" {
		t.Errorf("Notification = %+v, want an out_of_memory of the App web in default", n)
	}
	sent := hook.nextCall(t).body.(map[string]any)["subject"].(map[string]any)
	if sent["id"] != app || sent["app_id"] != app || sent["name"] != "web" {
		t.Errorf("the webhook got subject %v, want the App web", sent)
	}

	s.clock.advance(30 * time.Minute)
	later := s.clock.Now()
	s.runtime.killAppOutOfMemory(app, later)
	s.onlyNotification("after a second kill within the hour")
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "out_of_memory_at") != later.UTC().Format(time.RFC3339Nano) {
		t.Errorf("GET after the second kill = %q, want out_of_memory_at %s", got.body, later.UTC().Format(time.RFC3339Nano))
	}

	// A kill in a container that is no App's changes nothing.
	s.runtime.killAppOutOfMemory("nope", later)
	s.onlyNotification("after a kill of no App")
}

func TestAnAppsOutOfMemoryNoticeClearsWhenANewDeploymentGoesLiveNotWhenLimitsChange(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("web")
	s.deployNow(app, "")
	s.watchAppsOutOfMemory()
	s.runtime.killAppOutOfMemory(app, s.clock.Now())

	if got := s.setLimits(app, "web", `"memory_limit_mb":512`); got.status != http.StatusOK || field(t, got, "out_of_memory_at") == nil {
		t.Fatalf("PUT Limits = %d %q, want 200 still with out_of_memory_at", got.status, got.body)
	}
	s.deployNow(app, "")
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "out_of_memory_at") != nil {
		t.Errorf("GET after a new Deployment went live = %q, want no out_of_memory_at", got.body)
	}
}
