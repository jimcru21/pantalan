package httpapi_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// A Node agent always runs Pantalan's version: one of another version is
// sent Pantalan's binary over its link, checks it, swaps it in and
// restarts into it. No build goes to it until it has.

func TestANodeAgentOfAnotherVersionReplacesItselfWithPantalansBinaryAndReconnects(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	agent := s.startNodeAgent(secret, "build-1", withDocker(docker.socket), running("v1.1.0"))

	agent.waitConnectedAs(pantalanVersion)

	if got := agent.binary(); got != fakeBinary {
		t.Errorf("the Node agent's binary = %q, want Pantalan's, %q", got, fakeBinary)
	}
	s.nodeInList(id, readyNode(id, "build-1"))
	app := s.createApp("shop")
	if _, status, failure := s.deployed(app); status != "live" || len(s.nodeBuilder.requests()) != 1 {
		t.Errorf("the Deployment = %s %q, built %d times on the Build Node; want live, built there", status, failure, len(s.nodeBuilder.requests()))
	}
}

func TestADeploymentWaitsForTheBuildNodesNodeAgentToReplaceItself(t *testing.T) {
	s := newSeam(t)
	_, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	gate := make(chan struct{})
	agent := s.startNodeAgent(secret, "build-1", withDocker(docker.socket), running("v1.1.0"), restartHeld(gate))
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)           // before the agent stops
	agent.waitBinary(fakeBinary) // swapped in; its restart held
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Build Node build-1's Node agent to replace itself with Pantalan's version")

	release()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" || len(s.nodeBuilder.requests()) != 1 {
		t.Errorf("the Deployment = %s, built %d times on the Build Node; want live, built there", status, len(s.nodeBuilder.requests()))
	}
	inOrder(t, s.plainLog(app, dep), "==> waiting for the Build Node build-1's Node agent", "==> building on the Build Node build-1")
}

func TestADeploymentFailsAsForAnUnreachableBuildNodeWhenTheReplacementDoesntFinish(t *testing.T) {
	s := newSeam(t)
	_, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	gate := make(chan struct{})
	agent := s.startNodeAgent(secret, "build-1", withDocker(docker.socket), running("v1.1.0"), restartHeld(gate))
	t.Cleanup(func() { close(gate) }) // before the agent stops
	agent.waitBinary(fakeBinary)
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Build Node build-1's Node agent")

	s.clock.advance(2 * time.Minute)
	<-done

	const reason = "the Build Node build-1 can't be reached: its Node agent runs v1.1.0, not Pantalan's v1.2.0, and didn't connect again running it within 2m0s. Set it up again"
	if status := s.deploymentStatus(app, dep); status != "failed" || !strings.Contains(s.plainLog(app, dep), "==> deployment failed: build: "+reason) {
		t.Errorf("the Deployment = %s, want failed, its Log saying why:\n%s", status, s.plainLog(app, dep))
	}
	if n := len(s.builder.requests()) + len(s.nodeBuilder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
}

func TestABuildNodeWhoseNodeAgentIsReplacingItselfSaysSoThenWhyItFailedInItsStatus(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	gate := make(chan struct{})
	agent := s.startNodeAgent(secret, "build-1", running("v1.1.0"), restartHeld(gate))
	t.Cleanup(func() { close(gate) }) // before the agent stops
	agent.waitBinary(fakeBinary)

	s.nodeInList(id, `{"id": "`+id+`", "status": {"level": "off", "reasons": ["Its Node agent is replacing itself with Pantalan's version"]}}`)
	tick(s.nodeTicks)
	s.wantNoNotification("while the Node agent replaces itself")

	s.clock.advance(2 * time.Minute)
	const why = "Its Node agent runs v1.1.0, not Pantalan's v1.2.0, and didn't connect again running it within 2m0s. Set it up again"
	s.nodeInList(id, `{"id": "`+id+`", "status": {"level": "unreachable", "reasons": ["`+why+`"]}}`)
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	if n := s.onlyNotification("once the replacement failed"); n.Message != "build-1 can't be reached: "+why {
		t.Errorf("Notification = %q, want that build-1 can't be reached, and why", n.Message)
	}
}

func TestABinaryThatFailsVerificationIsNotSwappedInAndTheOldNodeAgentKeepsRunning(t *testing.T) {
	s := newSeam(t)
	s.ownBinary.changesOnceOpened(binaryOf("v1.2.1")) // replaced on disk as it is sent
	id, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	agent := s.startNodeAgent(secret, "build-1", withDocker(docker.socket), running("v1.1.0"))
	agent.waitConnectedAs("v1.1.0")
	app := s.createApp("shop")

	dep, status, _ := s.deployed(app)

	const reason = "the Build Node build-1 can't be reached: its Node agent runs v1.1.0, not Pantalan's v1.2.0, and couldn't replace itself: 422 Unprocessable Entity: the binary didn't arrive whole"
	if log := s.plainLog(app, dep); status != "failed" || !strings.Contains(log, "==> deployment failed: build: "+reason) {
		t.Errorf("the Deployment = %s, want failed, its Log saying why:\n%s", status, log)
	}
	if got := agent.binary(); got != binaryOf("v1.1.0") {
		t.Errorf("the Node agent's binary = %q, want its own, %q", got, binaryOf("v1.1.0"))
	}
	if n := agent.dialled(); n != 1 {
		t.Errorf("the Node agent connected %d times, want once: it keeps running", n)
	}
	if st := fmt.Sprint(field(t, s.get("/api/v1/nodes/"+id, withToken(adminToken)), "status")); !strings.Contains(st, "unreachable") || !strings.Contains(st, "Its Node agent runs v1.1.0, not Pantalan's v1.2.0, and couldn't replace itself") || !strings.HasSuffix(st, "Set it up again]]") {
		t.Errorf("the Node's status = %s, want can't be reached, saying why and to set it up again", st)
	}
	if n := len(s.builder.requests()) + len(s.nodeBuilder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
}

func TestANodeAgentOfPantalansVersionIsLeftAlone(t *testing.T) {
	s := newSeam(t)
	_, _, agent := s.readyBuildNode("build-1")
	app := s.createApp("shop")

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if n := agent.dialled(); n != 1 || agent.binary() != fakeBinary || strings.Contains(agent.log.String(), "restarting") {
		t.Errorf("the Node agent connected %d times, its binary is %q; want it connected once, left alone:\n%s", n, agent.binary(), agent.log.String())
	}
}
