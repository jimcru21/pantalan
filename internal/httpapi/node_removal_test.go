package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The Admin removes an added Node: builds go back to the App Node from
// the next Deployment, its Node agent takes itself off the server, and
// its secret opens nothing from then on.

// removeNode removes Node id through the API.
func (s *seam) removeNode(id string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/nodes/"+id, "", withToken(adminToken))
}

func TestRemovingTheBuildNodeTakesItsNodeAgentOffAndTheNextDeploymentBuildsOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	app := s.createApp("shop")

	if got := s.removeNode(id); got.status != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/nodes/%s = %d %q, want 204", id, got.status, got.body)
	}

	agent.wantRemoved()
	s.wantNoAddedNode()
	if got := s.get("/api/v1/nodes/"+id, withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET the removed Node = %d %q, want 404", got.status, got.body)
	}
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the next Deployment = %s %q, want live", status, failure)
	}
	if n, local := len(s.nodeBuilder.requests()), len(s.builder.requests()); n != 0 || local != 1 {
		t.Errorf("builds: %d on the Build Node, %d on the App Node; want the one on the App Node", n, local)
	}
}

func TestANodeThatCantBeReachedIsRemovedAndItsSecretIsRefusedFromThenOn(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	s.nodeInList(id, unreachableNode(id, ""))

	if got := s.removeNode(id); got.status != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/nodes/%s = %d %q, want 204", id, got.status, got.body)
	}

	s.wantNoAddedNode()
	leftover := s.startNodeAgent(secret, "build-1")
	leftover.reconnect() // it was refused once, and tries again
	if !strings.Contains(leftover.log.String(), "401 Unauthorized") {
		t.Errorf("the leftover Node agent's log = %q, want it to say Pantalan refused it", leftover.log.String())
	}
	got := s.get("/node-agent", withToken(secret), withHeader("Upgrade", "pantalan-node-agent"), withHeader("Connection", "Upgrade"))
	if got.status != http.StatusUnauthorized {
		t.Errorf("GET /node-agent with the removed Node's secret = %d %q, want 401", got.status, got.body)
	}
}

// The build ends there, but the removed Build Node's Node agent takes no
// new connection, so its image can't be pulled from its registry.
func TestABuildRunningOnTheBuildNodeWhenItIsRemovedEndsOnItsOwnAndItsImageIsNotPulled(t *testing.T) {
	s := newSeam(t)
	id, docker, agent := s.readyBuildNode("build-1")
	held := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	docker.waitBuilds(t, 1)

	if got := s.removeNode(id); got.status != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/nodes/%s = %d %q, want 204", id, got.status, got.body)
	}
	select {
	case <-agent.removed:
		t.Fatal("the Node agent took itself off while a build was running on its Node")
	case <-time.After(50 * time.Millisecond):
	}
	held.finish()
	<-done

	if got, log := s.deploymentStatus(app, dep), s.plainLog(app, dep); got != "failed" || !strings.Contains(log, "==> deployment failed: build: pull the image from the Build Node build-1's registry") {
		t.Errorf("the Deployment that was building on the removed Build Node is %s, want failed as its pull failed:\n%s", got, log)
	}
	agent.wantRemoved()
}

func TestANewBuildNodeCanBeAddedOnceTheBuildNodeIsRemoved(t *testing.T) {
	s := newSeam(t)
	id, _, _ := s.readyBuildNode("build-1")
	if got := s.removeNode(id); got.status != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/nodes/%s = %d %q, want 204", id, got.status, got.body)
	}

	s.ssh.server("10.0.0.6:22", "build-2", s.publicKey())
	_, log, done := s.setUp("10.0.0.6", "root")

	if done != "ready" {
		t.Fatalf("the new Build Node's setup ended %q, want ready:\n%s", done, log)
	}
}

func TestANodeBeingSetUpCantBeRemoved(t *testing.T) {
	s := newSeam(t)
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	held := s.nodeBuilder.hold() // the setup's test build
	got := s.addNode("10.0.0.5", "root")
	id, _ := field(t, got, "id").(string)
	held.started(t)

	if got := s.removeNode(id); got.status != http.StatusConflict {
		t.Errorf("DELETE a Node being set up = %d %q, want 409", got.status, got.body)
	}
	held.finish()
}
