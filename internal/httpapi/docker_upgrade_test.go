package httpapi_test

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// On the daily maintenance tick each connected added Node upgrades
// Docker's packages through its Node agent, once its builds have ended,
// holding new ones meanwhile. The first Node's Docker is never touched.

func TestTheDailyTickUpgradesDockerOnTheBuildNodeAndItsPageShowsIt(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.packages.upgradeTo("29.2.0")

	tick(s.dailyTicks)

	if n := agent.packages.upgraded(); n != 1 {
		t.Errorf("Docker's packages were upgraded %d times, want once", n)
	}
	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	if v := field(t, got, "docker_version"); v != "29.2.0" {
		t.Errorf("docker_version = %v, want the upgraded 29.2.0", v)
	}
	if at := field(t, got, "docker_upgraded_at"); at != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("docker_upgraded_at = %v, want now", at)
	}
	if e := field(t, got, "docker_upgrade_error"); e != nil {
		t.Errorf("docker_upgrade_error = %v, want none", e)
	}
	if at := field(t, s.get("/api/v1/nodes/node", withToken(adminToken)), "docker_upgraded_at"); at != nil {
		t.Errorf("the first Node's docker_upgraded_at = %v, want none: its Docker is never upgraded", at)
	}
}

func TestAFailedDockerUpgradeShowsWhyOnTheNodesPageAndNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.docker.change(func(d *fakeDocker) { d.summary.Info.ServerVersion = "29.1.0" })
	s.clock.advance(time.Minute) // the Node agent reads Docker's summary once a minute
	const reason = "E: Could not get lock /var/lib/dpkg/lock-frontend"
	agent.packages.failWith(errors.New(reason))

	tick(s.dailyTicks)

	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	if e, _ := field(t, got, "docker_upgrade_error").(string); !strings.Contains(e, reason) {
		t.Errorf("docker_upgrade_error = %q, want it to say %q", e, reason)
	}
	if at := field(t, got, "docker_upgraded_at"); at != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("docker_upgraded_at = %v, want now", at)
	}
	if v := field(t, got, "docker_version"); v != "29.1.0" {
		t.Errorf("docker_version = %v, want the one it still has, 29.1.0", v)
	}
	s.wantNoNotification("after a failed upgrade")

	agent.packages.failWith(nil)
	agent.packages.upgradeTo("29.2.0")
	tick(s.dailyTicks)
	if e := field(t, s.get("/api/v1/nodes/"+id, withToken(adminToken)), "docker_upgrade_error"); e != nil {
		t.Errorf("after the next upgrade worked, docker_upgrade_error = %v, want none", e)
	}
}

func TestTheDockerUpgradeWaitsForTheBuildRunningOnTheBuildNode(t *testing.T) {
	s := newSeam(t)
	_, _, agent := s.readyBuildNode("build-1")
	upgrade := agent.packages.hold()
	build := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	build.started(t)

	s.dailyTicks <- time.Time{}

	select {
	case <-upgrade.began:
		t.Fatal("Docker's upgrade began while a build was running on the Build Node")
	case <-time.After(100 * time.Millisecond):
	}
	build.finish()
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
	select {
	case <-upgrade.began:
	case <-time.After(5 * time.Second):
		t.Fatal("Docker's upgrade never began once the build had ended")
	}
	close(upgrade.release)
	s.dailyTicks <- time.Time{} // taken once the upgrade has ended
	if n := agent.packages.upgraded(); n < 1 {
		t.Errorf("Docker's packages were upgraded %d times, want at least once", n)
	}
}

func TestABuildThatArrivesDuringTheDockerUpgradeWaitsForItThenRuns(t *testing.T) {
	s := newSeam(t)
	_, docker, agent := s.readyBuildNode("build-1")
	upgrade := agent.packages.hold()
	s.dailyTicks <- time.Time{}
	select {
	case <-upgrade.began:
	case <-time.After(5 * time.Second):
		t.Fatal("Docker's upgrade never began")
	}

	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Build Node's Docker upgrade to end")
	if n := len(s.nodeBuilder.requests()); n != 0 || docker.received() != "" {
		t.Errorf("%d builds ran on the Build Node during Docker's upgrade, want none", n)
	}

	close(upgrade.release)
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
	inOrder(t, s.plainLog(app, dep), "==> waiting for the Build Node's Docker upgrade to end", "==> building on the Build Node build-1")
	if n := len(s.nodeBuilder.requests()); n != 1 {
		t.Errorf("builds on the Build Node = %d, want 1", n)
	}
}

// waitForDeploymentLog waits until the Deployment Log says want.
func (s *seam) waitForDeploymentLog(app, dep, want string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(s.plainLog(app, dep), want); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("the Deployment Log never said %q:\n%s", want, s.plainLog(app, dep))
		}
	}
}
