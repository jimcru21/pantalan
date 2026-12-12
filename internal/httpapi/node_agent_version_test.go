package httpapi_test

import (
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

func TestABinaryThatFailsVerificationIsNotSwappedInAndTheOldNodeAgentKeepsRunning(t *testing.T) {
	s := newSeam(t)
	s.ownBinary.changesOnceOpened(binaryOf("v1.2.1")) // replaced on disk as it is sent
	id, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	agent := s.startNodeAgent(secret, "build-1", withDocker(docker.socket), running("v1.1.0"))
	s.nodeInList(id, readyNode(id, "build-1"))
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
	s.nodeInList(id, readyNode(id, "build-1"))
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

// waitForDeploymentLog waits until Deployment dep's Log says want.
func (s *seam) waitForDeploymentLog(app, dep, want string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(s.plainLog(app, dep), want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("the Deployment Log never said %q:\n%s", want, s.plainLog(app, dep))
		}
	}
}
