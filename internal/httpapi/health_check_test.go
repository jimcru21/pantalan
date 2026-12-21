package httpapi_test

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// A Deployment of an App with a serving Domain goes live once its
// container answers HTTP. An App with none, such as a worker, may never
// answer HTTP, so its Deployment skips the health check: it goes live once
// its container has stayed running through a short settle period.

// settle is longer than the settle period, which is a few seconds.
const settle = 10 * time.Second

// deploymentStatus is the status of the App's Deployment, as the API says.
func (s *seam) deploymentStatus(appID, depID string) string {
	s.t.Helper()
	return field(s.t, s.get("/api/v1/apps/"+appID+"/deployments/"+depID, withToken(adminToken)), "status").(string)
}

// settleAfter times the settle period: on the clock while timedSettle,
// else at once.
func (s *seam) settleAfter(d time.Duration) <-chan time.Time {
	if s.timedSettle {
		return s.clock.After(d)
	}
	return s.clock.After(0)
}

// runQueuedThroughSettle runs every queued Deployment of an App with no
// serving Domain to its end, letting the settle period pass.
func (s *seam) runQueuedThroughSettle() {
	s.t.Helper()
	done := s.runQueuedInBackground()
	s.clock.waitForTimer(s.t)
	s.clock.advance(settle)
	<-done
}

func TestADeploymentOfAnAppWithNoDomainGoesLiveWithoutTheHealthCheckOnceItsContainerKeepsRunning(t *testing.T) {
	s := newSeam(t)
	s.timedSettle = true
	app := s.createPrivateApp("worker")
	dep := s.deploy(app, "")

	done := s.runQueuedInBackground()
	s.clock.waitForTimer(t)
	if got := s.deploymentStatus(app, dep); got != "starting" {
		t.Errorf("status during the settle period = %q, want starting", got)
	}
	assertPhaseTimings(t, s.plainLog(app, dep), "fetch", "build")
	s.clock.advance(settle)
	<-done

	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status after the settle period = %q, want live", got)
	}
	if got := s.health.calls(); len(got) != 0 {
		t.Errorf("health checks = %v, want none", got)
	}
	log := s.plainLog(app, dep)
	assertPhaseTimings(t, log, "fetch", "build", "start")
	inOrder(t, log, "skipping the HTTP health check: the App has no serving Domain",
		"==> the start took", "==> live, private")
}

func TestADeploymentWhoseContainerExitsDuringTheSettlePeriodFailsAndThePreviousStaysLive(t *testing.T) {
	s := newSeam(t)
	s.timedSettle = true
	app := s.createPrivateApp("worker")
	live := s.deploy(app, "")
	s.runQueuedThroughSettle()

	s.runtime.crash()
	next := s.deploy(app, "")
	s.runQueuedThroughSettle()

	if got := s.deploymentStatus(app, next); got != "failed" {
		t.Errorf("status of the Deployment whose container exited = %q, want failed", got)
	}
	log := s.plainLog(app, next)
	assertPhaseTimings(t, log, "fetch", "build", "start")
	inOrder(t, log, "for the container to keep running", "==> the start took",
		"==> deployment failed: the container stopped")
	if got := s.deploymentStatus(app, live); got != "live" {
		t.Errorf("status of the previous Deployment = %q, want live", got)
	}
	if got := s.runtime.containersOf(app); len(got) != 1 {
		t.Errorf("containers of the App = %v, want only the previous one", got)
	}
}

// A Domain that's off still serves the App once turned on, so the App
// must answer HTTP.
func TestADeploymentOfAnAppWhoseServingDomainsAreAllOffRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	if got := s.setEnabled(app, "web.example.test", false); got.status != 200 {
		t.Fatalf("turn the Domain off = %d %q, want 200", got.status, got.body)
	}
	dep := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}

// The App's Domains are read when its container has started, not when
// its Deployment began, so a serving Domain added mid-build counts.
func TestADeploymentOfAnAppGivenAServingDomainWhileItBuildsRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("web")
	builds := s.builder.hold()
	dep := s.deploy(app, "")
	ran := s.runQueuedInBackground()
	builds.started(t)

	s.mustAddDomain(app, "web.example.test")
	builds.finish()
	<-ran

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}

func TestADeploymentOfAnAppWithADomainRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	dep := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if log := s.plainLog(app, dep); !strings.Contains(log, "waiting for "+up+" to become healthy") {
		t.Errorf("Deployment Log %q does not name the health check", log)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}
