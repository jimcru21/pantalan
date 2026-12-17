package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// A Node refresh upgrades Docker's packages on a connected added Node
// through its Node agent and, on the Build Node, puts its pinned
// containers back on their pins, once its builds have ended, holding new
// ones meanwhile. It runs once a day on each, and on the Build Node also
// when the Admin presses Refresh now. The first Node's Docker is never
// touched.

func TestTheDailyTickUpgradesDockerOnTheBuildNodeAndItsPageShowsIt(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.packages.upgradeTo("29.2.0")

	tick(s.refreshTicks)

	if n := agent.packages.upgraded(); n != 1 {
		t.Errorf("Docker's packages were upgraded %d times, want once", n)
	}
	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	if v := field(t, got, "docker_version"); v != "29.2.0" {
		t.Errorf("docker_version = %v, want the upgraded 29.2.0", v)
	}
	if at := field(t, got, "refreshed_at"); at != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("refreshed_at = %v, want now", at)
	}
	if e := field(t, got, "refresh_error"); e != nil {
		t.Errorf("refresh_error = %v, want none", e)
	}
	if at := field(t, s.get("/api/v1/nodes/node", withToken(adminToken)), "refreshed_at"); at != nil {
		t.Errorf("the first Node's refreshed_at = %v, want none: its Docker is never upgraded", at)
	}
}

func TestAFailedNodeRefreshShowsWhyOnTheNodesPageAndNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.docker.change(func(d *fakeDocker) { d.summary.Info.ServerVersion = "29.1.0" })
	s.clock.advance(time.Minute) // the Node agent reads Docker's summary once a minute
	const reason = "E: Could not get lock /var/lib/dpkg/lock-frontend"
	agent.packages.failWith(errors.New(reason))

	tick(s.refreshTicks)

	got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
	if e, _ := field(t, got, "refresh_error").(string); !strings.Contains(e, reason) {
		t.Errorf("refresh_error = %q, want it to say %q", e, reason)
	}
	if at := field(t, got, "refreshed_at"); at != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("refreshed_at = %v, want now", at)
	}
	if v := field(t, got, "docker_version"); v != "29.1.0" {
		t.Errorf("docker_version = %v, want the one it still has, 29.1.0", v)
	}
	s.wantNoNotification("after a failed upgrade")

	agent.packages.failWith(nil)
	agent.packages.upgradeTo("29.2.0")
	tick(s.refreshTicks)
	if e := field(t, s.get("/api/v1/nodes/"+id, withToken(adminToken)), "refresh_error"); e != nil {
		t.Errorf("after the next upgrade worked, refresh_error = %v, want none", e)
	}
}

func TestTheDailyTickPutsTheBuildNodesPinnedContainersBackOnTheirPins(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	s.pinned.differ()

	tick(s.refreshTicks)

	if n := s.pinned.replaced(); n != 1 {
		t.Errorf("the pinned containers were replaced %d times, want once", n)
	}
}

func TestRefreshNowWaitsForTheRunningBuildThenRecordsItsOutcomeAndNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.packages.upgradeTo("29.2.0")
	s.pinned.differ()
	build := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	build.started(t)

	got := s.do(http.MethodPost, "/api/v1/nodes/"+id+"/refresh", "", withToken(adminToken))

	if got.status != http.StatusAccepted || field(t, got, "refreshing") != true {
		t.Fatalf("Refresh now = %d %s, want 202 with the Node refreshing", got.status, got.body)
	}
	time.Sleep(100 * time.Millisecond)
	if n := agent.packages.upgraded(); n != 0 {
		t.Errorf("Docker's packages were upgraded %d times while a build ran, want none", n)
	}
	if r := field(t, s.get("/api/v1/nodes/"+id, withToken(adminToken)), "refreshing"); r != true {
		t.Errorf("refreshing = %v while the refresh waits, want true", r)
	}
	build.finish()
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
	node := s.waitRefreshed(id)
	if n := agent.packages.upgraded(); n != 1 {
		t.Errorf("Docker's packages were upgraded %d times, want once", n)
	}
	if n := s.pinned.replaced(); n != 1 {
		t.Errorf("the pinned containers were replaced %d times, want once", n)
	}
	if v := field(t, node, "docker_version"); v != "29.2.0" {
		t.Errorf("docker_version = %v, want the upgraded 29.2.0", v)
	}
	if at := field(t, node, "refreshed_at"); at != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("refreshed_at = %v, want now", at)
	}
	if e := field(t, node, "refresh_error"); e != nil {
		t.Errorf("refresh_error = %v, want none", e)
	}
	s.wantNoNotification("after Refresh now")
}

func TestABuildThatArrivesDuringRefreshNowWaitsForIt(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	upgrade := agent.packages.hold()
	if got := s.do(http.MethodPost, "/api/v1/nodes/"+id+"/refresh", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("Refresh now = %d %s, want 202", got.status, got.body)
	}
	select {
	case <-upgrade.began:
	case <-time.After(5 * time.Second):
		t.Fatal("the Node refresh never began")
	}

	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Build Node to be brought up to date")
	if n := len(s.nodeBuilder.requests()); n != 0 {
		t.Errorf("%d builds ran on the Build Node during its refresh, want none", n)
	}
	close(upgrade.release)
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
}

func TestAFailedRefreshNowShowsWhyAndNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	const reason = "E: Could not get lock /var/lib/dpkg/lock-frontend"
	agent.packages.failWith(errors.New(reason))

	if got := s.do(http.MethodPost, "/api/v1/nodes/"+id+"/refresh", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("Refresh now = %d %s, want 202", got.status, got.body)
	}

	if e, _ := field(t, s.waitRefreshed(id), "refresh_error").(string); !strings.Contains(e, reason) {
		t.Errorf("refresh_error = %q, want it to say %q", e, reason)
	}
	s.wantNoNotification("after a failed Refresh now")
}

func TestRefreshNowIsRefusedSayingWhyForANodeItCantRunOn(t *testing.T) {
	s := newSeam(t)
	appNode, _, _ := s.readyAppNode("node-b")
	cutID, _, agent := s.readyBuildNode("build-1")
	agent.cut()
	s.nodeInList(cutID, unreachableNode(cutID, "build-1"))
	settingUp := domain.Node{ID: domain.NewID(), Role: domain.NodeRoleBuild, Name: "build-2", State: domain.NodeSettingUp}
	if err := s.store.AddNode(t.Context(), settingUp, "x"); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]string{
		"node":       "only the Build Node",
		appNode:      "only the Build Node",
		settingUp.ID: "isn't ready",
		cutID:        "Node agent isn't connected",
	} {
		got := s.do(http.MethodPost, "/api/v1/nodes/"+id+"/refresh", "", withToken(adminToken))
		if e, _ := field(t, got, "error").(string); got.status != http.StatusConflict || !strings.Contains(e, want) {
			t.Errorf("Refresh now of %s = %d %s, want 409 saying %q", id, got.status, got.body, want)
		}
	}
}

// waitRefreshed waits until Node id's refresh has ended, and returns the
// Node then.
func (s *seam) waitRefreshed(id string) response {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got := s.get("/api/v1/nodes/"+id, withToken(adminToken))
		if field(s.t, got, "refreshing") == nil {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Node %s's refresh never ended: %s", id, got.body)
		}
	}
}

func TestTheNodeRefreshWaitsForTheBuildRunningOnTheBuildNode(t *testing.T) {
	s := newSeam(t)
	_, _, agent := s.readyBuildNode("build-1")
	upgrade := agent.packages.hold()
	build := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	build.started(t)

	s.refreshTicks <- time.Time{}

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
	s.refreshTicks <- time.Time{} // taken once the upgrade has ended
	if n := agent.packages.upgraded(); n < 1 {
		t.Errorf("Docker's packages were upgraded %d times, want at least once", n)
	}
}

func TestANodeRefreshWaitingForABuildDoesntHoldUpTheDailyMaintenance(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	build := s.nodeBuilder.hold()
	app := s.createApp("shop")
	s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	build.started(t)
	s.refreshTicks <- time.Time{} // waits for the build
	s.mustAddDomain(app, "shop.test")
	s.certs.issue(t, "shop.test", "letsencrypt", s.clock.Now().Add(60*24*time.Hour))
	s.waitForCertificate(app, "shop.test", "issued")
	s.clock.advance(54 * 24 * time.Hour)

	checked := make(chan struct{})
	go func() {
		tick(s.dailyTicks)
		close(checked)
	}()
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("the daily maintenance waited for Docker's upgrade")
	}

	if n := s.onlyNotification("after the daily check"); n.Kind != "certificate_failed" {
		t.Errorf("Notification = %+v, want the daily check's, of a Certificate near expiry", n)
	}
	build.finish()
	<-deployed
}

func TestABuildThatArrivesDuringTheNodeRefreshWaitsForItThenRuns(t *testing.T) {
	s := newSeam(t)
	_, docker, agent := s.readyBuildNode("build-1")
	upgrade := agent.packages.hold()
	s.refreshTicks <- time.Time{}
	select {
	case <-upgrade.began:
	case <-time.After(5 * time.Second):
		t.Fatal("Docker's upgrade never began")
	}

	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Build Node to be brought up to date")
	if n := len(s.nodeBuilder.requests()); n != 0 || docker.received() != "" {
		t.Errorf("%d builds ran on the Build Node during Docker's upgrade, want none", n)
	}

	close(upgrade.release)
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
	inOrder(t, s.plainLog(app, dep), "==> waiting for the Build Node to be brought up to date", "==> building on the Build Node build-1")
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
