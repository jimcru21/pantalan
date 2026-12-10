package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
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

// deploymentCount is how many Deployments the App has.
func (s *seam) deploymentCount(app string) int {
	s.t.Helper()
	got := s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken))
	var deps []json.RawMessage
	if err := json.Unmarshal([]byte(got.body), &deps); err != nil {
		s.t.Fatalf("Deployments of %s %q: %v", app, got.body, err)
	}
	return len(deps)
}

func TestAStoppedAppStaysStoppedAcrossARestartWithItsDomainsStillRouted(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := s.deploy(app, "")
	s.runQueued()
	ctr := s.liveContainer(app)
	s.appAction(app, "stop")

	// A restart: a new Deployer with an empty route table on the same store.
	router := newFakeRouter()
	restarted := service.NewDeployer(service.DeployerDeps{
		Apps: s.store, Deployments: s.store, Runtime: s.runtime, Health: s.health,
		Router: router, Scheduler: &fakeScheduler{}, DataDir: s.dataDir, Log: slog.New(slog.DiscardHandler),
		Builders: map[domain.BuildType]service.Builder{},
	})
	if err := restarted.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}

	if s.running(ctr) {
		t.Error("the container runs again after a restart")
	}
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "run_state") != "stopped" {
		t.Errorf("GET after a restart = %q, want still stopped", got.body)
	}
	// Still routed to the stopped container, so the proxy answers its 502.
	want := map[string]string{"shop.example.test": s.upstreamOf(app, live)}
	if got := router.table(); !maps.Equal(got, want) {
		t.Errorf("routes after a restart = %v, want %v", got, want)
	}
}

func TestAStoppedAppsDomainStaysRoutedToItsStoppedContainer(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := s.deploy(app, "")
	s.runQueued()

	s.appAction(app, "stop")

	// The proxy answers 502 for a route whose container doesn't run.
	s.wantRoutes("after Stop", map[string]string{"shop.example.test": s.upstreamOf(app, live)})
}

func TestStartingAStoppedAppRunsTheSameContainerWithNoNewDeployment(t *testing.T) {
	s := newSeam(t)
	app, ctr := s.liveApp("shop")
	s.appAction(app, "stop")

	if got := s.appAction(app, "start"); field(t, got, "run_state") != "running" {
		t.Errorf("POST start = %q, want running", got.body)
	}
	if !s.running(ctr) {
		t.Error("the container doesn't run after Start")
	}
	if now := s.liveContainer(app); now != ctr {
		t.Errorf("live container after Start = %s, want the same %s", now, ctr)
	}
	if n := s.deploymentCount(app); n != 1 {
		t.Errorf("Deployments after Stop and Start = %d, want the one", n)
	}
}

func TestStopAndStartAreAConflictWithNoLiveDeployment(t *testing.T) {
	s := newSeam(t)
	never := s.createApp("never")
	queued := s.createApp("queued")
	s.deploy(queued, "")
	for _, app := range []string{never, queued} {
		for _, action := range []string{"stop", "start"} {
			if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/"+action, "", withToken(adminToken)); got.status != http.StatusConflict || field(t, got, "error") == "" {
				t.Errorf("POST %s with no live Deployment = %d %q, want 409 with an error", action, got.status, got.body)
			}
		}
	}
	for _, action := range []string{"stop", "start"} {
		if got := s.do(http.MethodPost, "/api/v1/apps/nope/"+action, "", withToken(adminToken)); got.status != http.StatusNotFound {
			t.Errorf("POST %s of an unknown App = %d %q, want 404", action, got.status, got.body)
		}
	}
}

func TestStoppingAnAppDoesntWaitForADeploymentThatBuilds(t *testing.T) {
	s := newSeam(t)
	app, ctr := s.liveApp("shop")
	builds := s.builder.hold()
	s.deploy(app, "")
	ran := s.runQueuedInBackground()
	builds.started(t)

	if got := s.appAction(app, "stop"); field(t, got, "run_state") != "stopped" {
		t.Errorf("POST stop while a Deployment builds = %q, want stopped", got.body)
	}
	if s.running(ctr) {
		t.Error("the live container still runs after Stop")
	}
	builds.finish()
	<-ran
}

func TestANewDeploymentGoingLiveLeavesAStoppedAppRunning(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")
	s.appAction(app, "stop")

	s.deploy(app, "")
	s.runQueued()

	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "run_state") != "running" {
		t.Errorf("GET after a new Deployment went live = %q, want running", got.body)
	}
	if !s.running(s.liveContainer(app)) {
		t.Error("the new live container doesn't run")
	}
}

func TestStoppingAnAppMakesNoNotification(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")

	s.appAction(app, "stop")

	s.wantNoNotification("after Stop")
}
