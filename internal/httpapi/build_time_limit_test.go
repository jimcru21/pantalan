package httpapi_test

import (
	"regexp"
	"testing"
	"time"
)

// A Deployment still building past the build time limit (an hour, short
// here) fails, and its worker goes on to the next Deployment.

const buildLimit = 100 * time.Millisecond

func TestADeploymentStillBuildingPastTheLimitFailsAndTheNextAppsDeploymentStarts(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	held := s.builder.hold()
	stuck, next := s.createApp("stuck"), s.createApp("next")
	stuckDep, nextDep := s.deploy(stuck, ""), s.deploy(next, "")

	done := s.runQueuedInBackground() // one worker: next waits for stuck
	held.started(t)
	held.started(t) // stuck's build ran out of time, so next's started
	held.finish()
	<-done

	if got := s.deploymentStatus(stuck, stuckDep); got != "failed" {
		t.Errorf("the stuck Deployment = %s, want failed", got)
	}
	want := "the build took longer than 100ms, its time limit"
	if got := s.deploymentError(stuck, stuckDep); got != want {
		t.Errorf("the stuck Deployment's error = %q, want %q", got, want)
	}
	log := s.plainLog(stuck, stuckDep)
	assertPhaseTimings(t, log, "fetch", "build")
	inOrder(t, log, "==> the build took", "==> deployment failed: "+want)
	if got := s.deploymentStatus(next, nextDep); got != "live" {
		t.Errorf("the next App's Deployment = %s, want live", got)
	}
}

func TestAnImagePullPastTheLimitFailsTheSameWay(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	s.runtime.holdPulls()
	app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")

	dep, status, failure := s.deployed(app)

	if want := "the build took longer than 100ms, its time limit"; status != "failed" || failure != want {
		t.Errorf("the Deployment = %s %q, want failed %q", status, failure, want)
	}
	assertPhaseTimings(t, s.plainLog(app, dep), "pull")
}

func TestABuildOnTheAppNodeLogsHowLongItTook(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")

	dep, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if took := regexp.MustCompile(`(?m)^==> the build took [0-9.hmµns]+$`); !took.MatchString(s.plainLog(app, dep)) {
		t.Errorf("the Deployment Log doesn't say how long the build took:\n%s", s.plainLog(app, dep))
	}
}

// deploymentError is the error Deployment depID of appID failed with.
func (s *seam) deploymentError(appID, depID string) string {
	s.t.Helper()
	got := s.get("/api/v1/apps/"+appID+"/deployments/"+depID, withToken(adminToken))
	failure, _ := field(s.t, got, "error").(string)
	return failure
}
