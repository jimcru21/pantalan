package httpapi_test

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A Deployment to an added App Node and that Node's Node refresh wait for
// each other, from just before the Deployment first uses that Node's
// Docker until its run ends: upgrading Docker can restart it.

// nodeBToBeUpToDate is the line a Deployment logs while it waits for
// node-b's Node refresh.
const nodeBToBeUpToDate = "==> waiting for the App Node node-b to be brought up to date"

// refreshingNodeB has the seam's Apps go on the added App Node node-b,
// whose Node refresh is upgrading Docker until the test lets it go.
func (s *seam) refreshingNodeB() (node string, upgrade *heldUpgrade) {
	s.t.Helper()
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	return node, s.startRefresh(agent)
}

// startRefresh has the daily tick start a Node refresh of agent's Node,
// and returns once it is upgrading Docker, until the test lets it go.
func (s *seam) startRefresh(agent *fakeNodeAgent) *heldUpgrade {
	s.t.Helper()
	upgrade := agent.packages.hold()
	s.refreshTicks <- time.Time{}
	upgrade.waitBegan(s.t)
	return upgrade
}

func TestAnImageAppsDeploymentThatArrivesDuringItsAppNodesRefreshPullsNothingUntilItEnds(t *testing.T) {
	s := newSeam(t)
	node, upgrade := s.refreshingNodeB()
	app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	if got := s.deploymentStatus(app, dep); got != "building" {
		t.Errorf("while it waits, the Deployment is %s, want building", got)
	}
	if pulls := s.appNode(node).pulls(); len(pulls) != 0 {
		t.Errorf("pulls on node-b during its Node refresh = %v, want none", pulls)
	}
	close(upgrade.release)
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), nodeBToBeUpToDate, "==> live on the App Node node-b")
}

func TestWaitingForTheAppNodeToBeBroughtUpToDateDoesntCountTowardsTheLimit(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	_, upgrade := s.refreshingNodeB()
	app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)
	time.Sleep(3 * buildLimit) // the refresh outlasts the limit

	close(upgrade.release)
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live: the wait for the App Node isn't building", status, s.deploymentError(app, dep))
	}
}

func TestABuiltAppsDeploymentThatReachesItsAppNodeDuringItsRefreshSendsNothingUntilItEnds(t *testing.T) {
	s := newSeam(t)
	node, upgrade := s.refreshingNodeB()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	if got := s.deploymentStatus(app, dep); got != "building" {
		t.Errorf("while it waits, the Deployment is %s, want building", got)
	}
	if images := s.appNode(node).images(); len(images) != 0 {
		t.Errorf("images on node-b during its Node refresh = %v, want none sent", images)
	}
	close(upgrade.release)
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), "==> the build took", nodeBToBeUpToDate, "==> sending the image to the App Node node-b", "==> live on the App Node node-b")
}

func TestAnAppBuiltOnTheBuildNodeIsntPulledDuringItsAppNodesRefreshAndTheWaitIsntPartOfTheBuild(t *testing.T) {
	s := newSeam(t, withBuildLimit(buildLimit))
	s.readyBuildNode("build-1")
	node, upgrade := s.refreshingNodeB() // the Build Node's passes at once
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)
	time.Sleep(3 * buildLimit) // the refresh outlasts the limit

	if pulls := s.appNode(node).pulls(); len(pulls) != 0 {
		t.Errorf("pulls on node-b during its Node refresh = %v, want none", pulls)
	}
	close(upgrade.release)
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	log := s.plainLog(app, dep)
	inOrder(t, log, "==> building on the Build Node build-1", nodeBToBeUpToDate, pullingOnNodeB, "==> live on the App Node node-b")
	for _, line := range []string{"==> the build", regexp.QuoteMeta(pullingOnNodeB)} {
		m := regexp.MustCompile("(?m)^" + line + ` took ([^\s:]+)`).FindStringSubmatch(log)
		if m == nil {
			t.Fatalf("the Deployment Log doesn't say how long %q took:\n%s", line, log)
		}
		// Not under buildLimit: the log rounds to 100ms, so 50ms reads as the limit.
		if took, err := time.ParseDuration(m[1]); err != nil || took >= 3*buildLimit {
			t.Errorf("%s took %s, want less than the refresh's %s: the wait for the App Node doesn't count", line, m[1], 3*buildLimit)
		}
	}
}

func TestANodeRefreshWaitsForTheDeploymentUsingItsAppNodesDocker(t *testing.T) {
	// Each starts a Deployment that holds at a point where it uses node-b's
	// Docker, and returns what lets it go on.
	for name, held := range map[string]func(s *seam, node string) (app, dep string, done <-chan struct{}, finish func()){
		"pulling": func(s *seam, node string) (string, string, <-chan struct{}, func()) {
			pull := s.appNode(node).holdPulls()
			app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")
			dep := s.deploy(app, "")
			done := s.runQueuedInBackground()
			pull.started(s.t)
			return app, dep, done, pull.finish
		},
		"started, its container settling": func(s *seam, node string) (string, string, <-chan struct{}, func()) {
			s.timedSettle = true
			app := s.createPrivateApp("worker")
			dep := s.deploy(app, "")
			done := s.runQueuedInBackground()
			s.waitForDeploymentLog(app, dep, "for the container to keep running")
			s.clock.waitForTimer(s.t)
			return app, dep, done, func() { s.clock.advance(settle) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			node, _, agent := s.readyAppNode("node-b")
			s.onNode(node)
			upgrade := agent.packages.hold()
			app, dep, done, finish := held(s, node)

			s.refreshTicks <- time.Time{}

			select {
			case <-upgrade.began:
				t.Fatal("Docker's upgrade began on node-b during the Deployment")
			case <-time.After(100 * time.Millisecond):
			}
			finish()
			<-done
			if status := s.deploymentStatus(app, dep); status != "live" {
				t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
			}
			if log := s.plainLog(app, dep); strings.Contains(log, nodeBToBeUpToDate) {
				t.Errorf("the Deployment Log says it waited, want nothing about a wait it didn't have:\n%s", log)
			}
			upgrade.waitBegan(t)
			close(upgrade.release)
		})
	}
}

func TestDeploymentsToAnAppNodeRunAtOnceButOneThatArrivesWhileItsRefreshWaitsWaitsBehindIt(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	pulls := s.appNode(node).holdPulls()
	upgrade := agent.packages.hold()
	var ended []<-chan struct{}
	start := func(name string) (app, dep string) {
		app = s.imageApp(name, "ghcr.io/acme/"+name+":1")
		dep = s.deploy(app, "")
		ended = append(ended, s.runQueuedInBackground())
		return app, dep
	}
	start("one")
	pulls.started(t)
	start("two")
	pulls.started(t) // beside the first
	s.refreshTicks <- time.Time{}
	time.Sleep(100 * time.Millisecond) // the refresh waits for both

	app, dep := start("three")
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	pulls.finish()
	upgrade.waitBegan(t)
	if got := s.appNode(node).pulls(); slices.Contains(got, "ghcr.io/acme/three:1") {
		t.Errorf("pulls on node-b = %v, want three's only after the Node refresh", got)
	}
	close(upgrade.release)
	for _, done := range ended {
		<-done
	}
	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
}

func TestADeploymentToPantalansNodeDoesntWaitForAnAppNodesRefresh(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	_, upgrade := s.refreshingNodeB()
	defer close(upgrade.release)

	dep, status, failure := s.deployed(app)

	if status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, failure)
	}
	if log := s.plainLog(app, dep); strings.Contains(log, "to be brought up to date") {
		t.Errorf("the Deployment Log says it waited, want no wait:\n%s", log)
	}
}

func TestANodeRefreshDoesntWaitForADeploymentStillBuildingElsewhere(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	build := s.builder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	build.started(t)

	tick(s.refreshTicks) // returns once a first refresh has ended

	if n := agent.packages.upgraded(); n < 1 {
		t.Errorf("Docker's packages on node-b were upgraded %d times during the build, want at least once", n)
	}
	build.finish()
	<-done
	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
}

func TestCancellingADeploymentThatWaitsForItsAppNodesRefreshEndsItAtOnceAndTheLiveOneServes(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")
	live, status, failure := s.deployed(app)
	if status != "live" {
		t.Fatalf("the first Deployment = %s %q, want live", status, failure)
	}
	upgrade := s.startRefresh(agent)
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	got := s.cancelDeployment(app, dep) // the refresh is held: no wait ends by itself

	if d := decodeDeployment(t, "cancel", got, http.StatusOK); d.Status != "cancelled" || d.Error != "" {
		t.Errorf("cancel answered %+v, want it cancelled", d)
	}
	<-done
	if got := s.deploymentStatus(app, live); got != "live" {
		t.Errorf("the first Deployment is %s, want live still", got)
	}
	if ctrs := s.appNode(node).containersOf(app); len(ctrs) != 1 {
		t.Errorf("the App's containers on node-b = %v, want the live one", ctrs)
	}
	close(upgrade.release)
	tick(s.refreshTicks) // the next Node refresh runs: it holds no share
}

func TestADeploymentThatFailsOrIsCancelledGivesItsShareOfItsAppNodeBack(t *testing.T) {
	for want, end := range map[string]func(s *seam, pull *heldBuilds, app, dep string){
		"failed": func(s *seam, pull *heldBuilds, _, _ string) { pull.finish() },
		"cancelled": func(s *seam, _ *heldBuilds, app, dep string) {
			decodeDeployment(s.t, "cancel", s.cancelDeployment(app, dep), http.StatusOK)
		},
	} {
		t.Run(want, func(t *testing.T) {
			s := newSeam(t)
			node, _, agent := s.readyAppNode("node-b")
			s.onNode(node)
			s.appNode(node).failPulls("manifest unknown")
			pull := s.appNode(node).holdPulls()
			app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")
			dep := s.deploy(app, "")
			done := s.runQueuedInBackground()
			pull.started(t)
			end(s, pull, app, dep)
			<-done
			if got := s.deploymentStatus(app, dep); got != want {
				t.Fatalf("the Deployment is %s, want %s", got, want)
			}

			upgrade := s.startRefresh(agent)
			close(upgrade.release)
		})
	}
}

func TestANodeRefreshThatFailsLetsTheDeploymentThatWaitsForItGoOn(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	agent.packages.failWith(errors.New("E: Could not get lock /var/lib/dpkg/lock-frontend"))
	upgrade := s.startRefresh(agent)
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	close(upgrade.release)
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
}
