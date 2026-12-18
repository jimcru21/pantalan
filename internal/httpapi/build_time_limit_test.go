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
	inOrder(t, s.plainLog(stuck, stuckDep), "==> deployment failed: "+want)
	if got := s.deploymentStatus(next, nextDep); got != "live" {
		t.Errorf("the next App's Deployment = %s, want live", got)
	}
}

func TestWaitingForTheBuildNodeToBeBroughtUpToDateDoesntCountTowardsTheLimit(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	s.readyBuildNode("build-1")
	s.pinned.differ()
	replace := s.pinned.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	<-replace.began
	time.Sleep(3 * buildLimit) // the Build Node's gate is held past the limit

	close(replace.release)
	<-done

	if status, failure := s.deploymentStatus(app, dep), s.deploymentError(app, dep); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live: the wait for the Build Node isn't building", status, failure)
	}
	m := regexp.MustCompile(`(?m)^==> the build took (\S+)$`).FindStringSubmatch(s.plainLog(app, dep))
	if m == nil {
		t.Fatalf("the Deployment Log doesn't say how long the build took:\n%s", s.plainLog(app, dep))
	}
	// Not under buildLimit: the log rounds to 100ms, so 50ms reads as the limit.
	if took, err := time.ParseDuration(m[1]); err != nil || took >= 3*buildLimit {
		t.Errorf("the build took %s, want less than the %s the gate was held: the wait for the Build Node doesn't count", m[1], 3*buildLimit)
	}
}

func TestAnImagePullPastTheLimitFailsTheSameWay(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	s.runtime.holdPulls()
	app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")

	_, status, failure := s.deployed(app)

	if want := "the build took longer than 100ms, its time limit"; status != "failed" || failure != want {
		t.Errorf("the Deployment = %s %q, want failed %q", status, failure, want)
	}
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
