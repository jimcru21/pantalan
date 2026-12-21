package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

// The Admin can cancel a Deployment while it is queued or building: it
// ends cancelled, not failed, with no Notification, and its worker goes
// on to the next Deployment.

// cancelDeployment asks for Deployment deploymentID of appID to be cancelled.
func (s *seam) cancelDeployment(appID, deploymentID string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/deployments/"+deploymentID+"/cancel", "", withToken(adminToken))
}

func TestCancellingABuildingDeploymentEndsItCancelledAndTheNextAppsDeploymentStarts(t *testing.T) {
	s := newSeam(t)
	held := s.builder.hold()
	app, next := s.createApp("shop"), s.createApp("next")
	dep, nextDep := s.deploy(app, ""), s.deploy(next, "")
	done := s.runQueuedInBackground() // one worker: next waits for shop
	held.started(t)
	assertPhaseTimings(t, s.plainLog(app, dep), "fetch")

	got := s.cancelDeployment(app, dep)

	if d := decodeDeployment(t, "cancel", got, http.StatusOK); d.Status != "cancelled" || d.Error != "" || d.FinishedAt == nil {
		t.Errorf("cancel answered %+v, want it cancelled and finished, with no error", d)
	}
	held.started(t) // the worker went on to next's build
	held.finish()
	<-done
	if got := s.deploymentStatus(app, dep); got != "cancelled" {
		t.Errorf("the cancelled Deployment = %s, want cancelled", got)
	}
	if got := s.deploymentError(app, dep); got != "" {
		t.Errorf("the cancelled Deployment's error = %q, want none", got)
	}
	log := s.plainLog(app, dep)
	assertPhaseTimings(t, log, "fetch", "build")
	inOrder(t, log, "==> the build took", "==> cancelled by the Admin")
	if lines := strings.Split(strings.TrimSpace(log), "\n"); lines[len(lines)-1] != "==> cancelled by the Admin" {
		t.Errorf("the Deployment Log ends %q, want ==> cancelled by the Admin", lines[len(lines)-1])
	}
	if n := s.listNotifications(); len(n) != 0 {
		t.Errorf("Notifications = %+v, want none", n)
	}
	if got := s.deploymentStatus(next, nextDep); got != "live" {
		t.Errorf("the next App's Deployment = %s, want live", got)
	}
}

func TestCancellingABuildOnTheBuildNodeStopsItThere(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	held := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	docker.waitBuilds(t, 1)

	got := s.cancelDeployment(app, dep)

	decodeDeployment(t, "cancel", got, http.StatusOK)
	docker.waitEnded(t, 1)
	<-done
	if got := s.deploymentStatus(app, dep); got != "cancelled" {
		t.Errorf("the Deployment = %s, want cancelled", got)
	}
}

func TestCancellingAQueuedDeploymentMeansItNeverRunsAndTheOneBehindItDoes(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	first, second := s.deploy(app, "v1"), s.deploy(app, "v2")

	got := s.cancelDeployment(app, first)

	if d := decodeDeployment(t, "cancel", got, http.StatusOK); d.Status != "cancelled" || d.Error != "" || d.FinishedAt == nil || d.StartedAt != nil {
		t.Errorf("cancel answered %+v, want it cancelled and finished without starting", d)
	}
	s.runQueued()
	if got := s.deploymentStatus(app, first); got != "cancelled" {
		t.Errorf("the cancelled Deployment = %s, want cancelled", got)
	}
	if log := s.plainLog(app, first); log != "" {
		t.Errorf("the cancelled Deployment's log = %q, want none", log)
	}
	if reqs := s.builder.requests(); len(reqs) != 1 {
		t.Errorf("%d builds ran, want only the one behind it", len(reqs))
	}
	if got := s.deploymentStatus(app, second); got != "live" {
		t.Errorf("the Deployment behind it = %s, want live", got)
	}
}

func TestCancellingADeploymentPastBuildingIsRefused(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	superseded, live := s.deploy(app, "v1"), s.deploy(app, "v2")
	s.runQueued()
	failed := s.deploy(app, unfetchableRef)
	s.runQueued()
	cancelled := s.deploy(app, "v3")
	decodeDeployment(t, "cancel", s.cancelDeployment(app, cancelled), http.StatusOK)
	s.timedSettle = true
	worker := s.createPrivateApp("worker")
	starting := s.deploy(worker, "")
	done := s.runQueuedInBackground()
	s.clock.waitForTimer(t) // its container settles

	for _, c := range []struct{ app, id, status string }{
		{worker, starting, "starting"},
		{app, live, "live"},
		{app, failed, "failed"},
		{app, superseded, "superseded"},
		{app, cancelled, "cancelled"},
	} {
		before := s.get("/api/v1/apps/"+c.app+"/deployments/"+c.id, withToken(adminToken))
		got := s.cancelDeployment(c.app, c.id)
		if got.status != http.StatusConflict {
			t.Errorf("cancel the %s Deployment = %d %q, want 409", c.status, got.status, got.body)
		}
		if msg, _ := field(t, got, "error").(string); !strings.Contains(msg, "the Deployment is already "+c.status) {
			t.Errorf("cancel the %s Deployment error = %q, want it to say the Deployment is already %[1]s", c.status, msg)
		}
		if after := s.get("/api/v1/apps/"+c.app+"/deployments/"+c.id, withToken(adminToken)); after.body != before.body {
			t.Errorf("a refused cancel changed the %s Deployment from %q to %q", c.status, before.body, after.body)
		}
	}
	s.clock.advance(settle)
	<-done
	if got := s.deploymentStatus(worker, starting); got != "live" {
		t.Errorf("the starting Deployment = %s, want it to go on to live", got)
	}
}

func TestCancellingANewerDeploymentLeavesTheLiveOneServingAndTheAppsRunStateAlone(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	live, _, _ := s.deployed(app)
	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/stop", "", withToken(adminToken)); got.status >= 300 {
		t.Fatalf("stop = %d %q", got.status, got.body)
	}
	newer := s.deploy(app, "v2")

	decodeDeployment(t, "cancel", s.cancelDeployment(app, newer), http.StatusOK)

	if got := s.deploymentStatus(app, live); got != "live" {
		t.Errorf("the live Deployment = %s, want still live", got)
	}
	if got := s.appState(app); got != "stopped" {
		t.Errorf("the App = %s, want still stopped", got)
	}
}

func TestAnAppWhoseOnlyDeploymentIsCancelledIsNotDeployed(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	dep := s.deploy(app, "")

	decodeDeployment(t, "cancel", s.cancelDeployment(app, dep), http.StatusOK)

	if got := s.appState(app); got != "not_deployed" {
		t.Errorf("the App = %s, want not_deployed", got)
	}
}

func TestACancelledDeploymentStaysCancelledAcrossARestart(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	dep := s.deploy(app, "")
	decodeDeployment(t, "cancel", s.cancelDeployment(app, dep), http.StatusOK)

	s.killAndRestart()
	s.runQueued()

	if got := s.deploymentStatus(app, dep); got != "cancelled" {
		t.Errorf("after a restart the Deployment = %s, want still cancelled", got)
	}
	if reqs := s.builder.requests(); len(reqs) != 0 {
		t.Errorf("%d builds ran, want none", len(reqs))
	}
}

// appState is App appID's state, as the Apps list has it.
func (s *seam) appState(appID string) string {
	s.t.Helper()
	for _, a := range s.listApps(withToken(adminToken)) {
		if a.ID == appID {
			return a.State
		}
	}
	s.t.Fatalf("App %s isn't listed", appID)
	return ""
}
