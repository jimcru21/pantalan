package httpapi_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// A Deployment waits, still queued, for its added App Node's Node agent to
// connect and to run Pantalan's version, as a build does for the Build
// Node's: after an Upgrade every Node agent has to do both.

func TestADeploymentQueuedAcrossARestartWaitsForItsAppNodesNodeAgentAndGoesLive(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	s.scheduler.take() // the queue is in memory: a restart empties it
	s.restart()
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, waitingForNodeB)
	if got := s.deploymentStatus(app, dep); got != "queued" {
		t.Errorf("while it waits, the Deployment is %s, want queued", got)
	}

	agent.reconnect()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), waitingForNodeB, "==> deploying on the App Node node-b", "==> live on the App Node node-b")
}

// replacingNodeB is the line a Deployment logs while it waits for node-b's
// Node agent to replace itself.
const replacingNodeB = "==> waiting for the App Node node-b's Node agent to replace itself with Pantalan's version"

// replacingAppNode adds the App Node node-b, whose Node agent has swapped
// in Pantalan's binary and restarts into it once release is called, and
// has the seam's Apps go on it.
func (s *seam) replacingAppNode() (release func()) {
	s.t.Helper()
	node, secret := s.addAppNode()
	gate := make(chan struct{})
	agent := s.startNodeAgent(secret, "node-b", withDocker(newFakeNodeDocker(s.t).socket), running("v1.1.0"), restartHeld(gate))
	release = sync.OnceFunc(func() { close(gate) })
	s.t.Cleanup(release) // before the agent stops
	agent.waitBinary(fakeBinary)
	s.onNode(node)
	return release
}

// appNodeWaits are a Deployment's two waits for node-b's Node agent: what
// each logs, and what has the next Deployment wait so until ready is called.
var appNodeWaits = map[string]struct {
	line string
	set  func(s *seam) (ready func())
}{
	"to connect": {waitingForNodeB, func(s *seam) func() {
		node, _, agent := s.readyAppNode("node-b")
		s.onNode(node)
		agent.cut()
		s.nodeInList(node, `{"id":"`+node+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
		return agent.reconnect
	}},
	"to replace itself": {replacingNodeB, (*seam).replacingAppNode},
}

func TestPantalanStoppingWhileADeploymentWaitsForItsAppNodesNodeAgentLeavesItQueuedForTheRestart(t *testing.T) {
	for name, wait := range appNodeWaits {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			ready := wait.set(s)
			app := s.createApp("shop")
			dep := s.deploy(app, "")
			stop := s.runQueuedUntilStopped()
			s.waitForDeploymentLog(app, dep, wait.line)

			stop()

			got := decodeDeployment(t, "GET", s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken)), http.StatusOK)
			if got.Status != "queued" || got.Error != "" || got.StartedAt != nil || got.FinishedAt != nil {
				t.Errorf("the Deployment = %+v, want it queued still", got)
			}

			s.restart()
			done := s.runQueuedInBackground()
			ready()
			<-done
			if status := s.deploymentStatus(app, dep); status != "live" {
				t.Errorf("after the restart the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
			}
		})
	}
}

func TestCancellingADeploymentThatWaitsForItsAppNodesNodeAgentEndsItAtOnce(t *testing.T) {
	for name, wait := range appNodeWaits {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			wait.set(s)
			app := s.createApp("shop")
			dep := s.deploy(app, "")
			done := s.runQueuedInBackground()
			s.waitForDeploymentLog(app, dep, wait.line)

			got := s.cancelDeployment(app, dep) // the clock stands still: no wait ends by itself

			if d := decodeDeployment(t, "cancel", got, http.StatusOK); d.Status != "cancelled" || d.Error != "" || d.StartedAt != nil {
				t.Errorf("cancel answered %+v, want it cancelled without starting", d)
			}
			<-done
			if n := len(s.builder.requests()); n != 0 {
				t.Errorf("%d builds ran, want none", n)
			}
		})
	}
}

func TestADeploymentWaitsForItsAppNodesNodeAgentToReplaceItself(t *testing.T) {
	s := newSeam(t)
	release := s.replacingAppNode()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, replacingNodeB)

	release()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), replacingNodeB, "==> deploying on the App Node node-b", "==> live on the App Node node-b")
}

func TestADeploymentFailsWhenItsAppNodesNodeAgentDoesntReplaceItselfInTime(t *testing.T) {
	s := newSeam(t)
	s.replacingAppNode()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, replacingNodeB)

	s.clock.advance(2 * time.Minute)
	<-done

	const reason = "the App Node node-b can't be reached: its Node agent runs v1.1.0, not Pantalan's v1.2.0, and didn't connect again running it within 2m0s. Set it up again"
	if status, failure := s.deploymentStatus(app, dep), s.deploymentError(app, dep); status != "failed" || failure != reason {
		t.Errorf("the Deployment = %s %q, want failed: %s", status, failure, reason)
	}
	if n := len(s.builder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
}

func TestADeploymentFailsWhenItsAppNodesNodeAgentCouldntReplaceItself(t *testing.T) {
	s := newSeam(t)
	s.ownBinary.changesOnceOpened(binaryOf("v1.2.1")) // replaced on disk as it is sent
	node, secret := s.addAppNode()
	agent := s.startNodeAgent(secret, "node-b", withDocker(newFakeNodeDocker(t).socket), running("v1.1.0"))
	agent.waitConnectedAs("v1.1.0") // and it stays so
	s.onNode(node)
	app := s.createApp("shop")

	_, status, failure := s.deployed(app)

	const reason = "the App Node node-b can't be reached: its Node agent runs v1.1.0, not Pantalan's v1.2.0, and couldn't replace itself: "
	if status != "failed" || !strings.HasPrefix(failure, reason) || !strings.HasSuffix(failure, "Set it up again") {
		t.Errorf("the Deployment = %s %q, want failed: %s... Set it up again", status, failure, reason)
	}
	if n := len(s.builder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
}
