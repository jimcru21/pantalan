package httpapi_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Once a Build Node is ready, every build runs on it: Pantalan runs the
// build on the App Node as before, pointed at the Build Node's Docker
// through its Node agent's link, and the image comes back to the App
// Node under the tag used today.

// readyBuildNode adds a ready Build Node named hostname whose Node agent
// is connected, and returns its ID and its Docker.
func (s *seam) readyBuildNode(hostname string) (id string, docker *fakeNodeDocker, agent *fakeNodeAgent) {
	s.t.Helper()
	id, secret := s.addBuildNode()
	docker = newFakeNodeDocker(s.t)
	agent = s.startNodeAgent(secret, hostname, withDocker(docker.socket))
	s.nodeInList(id, readyNode(id, hostname))
	return id, docker, agent
}

func TestWithAReadyBuildNodeADockerfileBuildRunsOnItAndItsImageGoesLiveOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	app := s.createApp("shop")
	s.nodeBuilder.writes("#5 [2/3] RUN make\n")

	path := "/api/v1/apps/" + app + "/deployments"
	d := decodeDeployment(t, "deploy without cache", s.do(http.MethodPost, path, `{"no_cache":true}`, withToken(adminToken)), http.StatusAccepted)
	s.runQueued()
	id := d.ID
	if status := s.deploymentStatus(app, id); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, s.deploymentError(app, id))
	}
	if reqs := s.builder.requests(); len(reqs) != 0 {
		t.Errorf("the App Node built %d times, want none", len(reqs))
	}
	reqs := s.nodeBuilder.requests()
	if len(reqs) != 1 || !reqs[0].NoCache {
		t.Fatalf("builds on the Build Node = %+v, want one bypassing cache", reqs)
	}
	if want := "build " + reqs[0].Image + "\n"; docker.received() != want {
		t.Errorf("the Build Node's Docker got %q, want %q", docker.received(), want)
	}
	if !strings.HasSuffix(reqs[0].Image, "/pantalan/"+app+":"+id) {
		t.Errorf("the build's image = %q, want pantalan/%s:%s in the Build Node's registry", reqs[0].Image, app, id)
	}
	inOrder(t, s.plainLog(app, id), "==> building on the Build Node build-1", "cached build layers: bypassed", "#5 [2/3] RUN make", "==> using port")
}

// measured matches the line a build on the Build Node build-1 logs as it
// ends, with what it sent and received over the link, and whether that
// was shared with builds that overlapped it.
func measured(sent, received int, shared bool) *regexp.Regexp {
	also := ""
	if shared {
		also = regexp.QuoteMeta(" (shared with other builds on the Build Node at the time)")
	}
	return regexp.MustCompile(fmt.Sprintf(`(?m)^==> the build on the Build Node build-1 moved %d B to it and %d B from it%s$`, sent, received, also))
}

func TestABuildOnTheBuildNodeLogsHowLongItTookAndWhatItMovedOverTheLink(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	app := s.createApp("shop")

	dep, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	sent := len("build " + s.nodeBuilder.requests()[0].Image + "\n") // what the fake build writes
	want := measured(sent, sent+len("bye\n"), false)                 // the fake Docker echoes it, then says bye
	if log := s.plainLog(app, dep); len(want.FindAllString(log, -1)) != 1 {
		t.Errorf("the Deployment Log doesn't match %s once:\n%s", want, log)
	}
}

func TestARailpackBuildOnTheBuildNodeGetsTheAppsEnvVarsAndTheGitHubTokenStaysOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	s.github.install(aliceApp.ID, 7, "https://github.com/settings/installations/7")
	s.connect(withToken(adminToken), aliceApp)
	s.source.private("https://github.com/alice/web")
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://github.com/alice/web.git","build_type":"railpack"}`,
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/apps = %d %q, want 201", created.status, created.body)
	}
	app := field(t, created, "id").(string)
	if got := s.do(http.MethodPut, "/api/v1/apps/"+app+"/env", envBody(t, "API_KEY=s3cret\n"), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("PUT env = %d %q", got.status, got.body)
	}

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	reqs := s.nodeBuilder.requests()
	if len(reqs) != 1 || !maps.Equal(reqs[0].Env, map[string]string{"API_KEY": "s3cret"}) {
		t.Fatalf("builds on the Build Node = %+v, want one with the App's env vars as its build secrets", reqs)
	}
	token := s.source.lastToken()
	if !strings.HasPrefix(token, "installation-7-") {
		t.Errorf("the App Node fetched with token %q, want one of installation 7", token)
	}
	if strings.Contains(docker.received(), token) {
		t.Errorf("the Build Node's Docker got the GitHub Connection's token: %q", docker.received())
	}
}

func TestADockerfileBuildOnTheBuildNodeGetsTheAppsEnvVarsAndID(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	app := s.createApp("shop")
	if got := s.do(http.MethodPut, "/api/v1/apps/"+app+"/env", envBody(t, "API_KEY=s3cret\n"), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("PUT env = %d %q", got.status, got.body)
	}

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	reqs := s.nodeBuilder.requests()
	if len(reqs) != 1 || !maps.Equal(reqs[0].Env, map[string]string{"API_KEY": "s3cret"}) || reqs[0].AppID != app {
		t.Fatalf("builds on the Build Node = %+v, want one with App %s's ID and env vars", reqs, app)
	}
}

func TestAnImageAppDeploysAsBeforeWithABuildNode(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	app := s.imageApp("db-ui", "ghcr.io/acme/db-ui:1.4")

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if pulls := s.runtime.pulls(); len(pulls) != 1 {
		t.Errorf("pulls on the App Node = %+v, want the Image", pulls)
	}
	if n := len(s.nodeBuilder.requests()) + len(s.builder.requests()); n != 0 || docker.received() != "" {
		t.Errorf("an Image App was built %d times, and the Build Node's Docker got %q; want neither", n, docker.received())
	}
}

func TestARedeployOfAnEarlierCommitBuildsOnTheBuildNode(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	app := s.createApp("web")
	earlier := s.deploy(app, "v1")
	s.runQueued()
	s.deploy(app, "v2")
	s.runQueued()

	if got := s.redeploy(app, earlier, withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("redeploy = %d %q, want 202", got.status, got.body)
	}
	s.runQueued()

	if reqs := s.nodeBuilder.requests(); len(reqs) != 3 || len(s.builder.requests()) != 0 {
		t.Fatalf("builds: %d on the Build Node and %d on the App Node, want all 3 on the Build Node", len(reqs), len(s.builder.requests()))
	}
	if n := strings.Count(docker.received(), "build "); n != 3 {
		t.Errorf("the Build Node's Docker got %d builds, want 3", n)
	}
}

// waitingForTheAgent is the line a build logs while it waits for the
// Build Node's Node agent to connect.
const waitingForTheAgent = "==> waiting for the Build Node build-1's Node agent to connect"

func TestABuildNodeWhoseNodeAgentIsntConnectedFailsTheDeploymentAndNothingIsBuiltOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.stop()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, waitingForTheAgent)

	s.clock.advance(30 * time.Second)
	<-done

	got := s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken))
	status, failure := field(t, got, "status").(string), field(t, got, "error").(string)
	const reason = "the Build Node build-1 can't be reached: its Node agent isn't connected"
	if status != "failed" || !strings.Contains(failure, reason) {
		t.Errorf("the Deployment = %s %q, want failed naming the Build Node", status, failure)
	}
	if log := s.plainLog(app, dep); !strings.Contains(log, "==> deployment failed: build: "+reason) {
		t.Errorf("the Deployment Log doesn't say why:\n%s", log)
	}
	if log := s.plainLog(app, dep); strings.Contains(log, "cached build layers") {
		t.Errorf("the Deployment Log claims a build ran on an unreachable Build Node:\n%s", log)
	}
	if n := len(s.builder.requests()) + len(s.nodeBuilder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
	// The watcher's first check can see the Build Node before its Node
	// agent connects, so only the Deployment's Notifications are counted.
	var failed []notification
	for _, n := range s.listNotifications() {
		if n.Kind == "deployment_failed" {
			failed = append(failed, n)
		}
	}
	if len(failed) != 1 || failed[0].Subject.ID != app {
		t.Errorf("deployment_failed Notifications = %+v, want the failed Deployment's", failed)
	}
}

func TestABuildWaitsForTheBuildNodesNodeAgentToConnectAgainAndRunsThere(t *testing.T) {
	s := newSeam(t)
	id, docker, agent := s.readyBuildNode("build-1")
	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, waitingForTheAgent)

	agent.reconnect()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" || len(s.nodeBuilder.requests()) != 1 || len(s.builder.requests()) != 0 {
		t.Errorf("the Deployment = %s, built %d times on the Build Node and %d on the App Node; want live, built there", status, len(s.nodeBuilder.requests()), len(s.builder.requests()))
	}
	if docker.received() == "" {
		t.Error("the Build Node's Docker got nothing")
	}
	inOrder(t, s.plainLog(app, dep), waitingForTheAgent, "==> building on the Build Node build-1")
}

func TestABuildWaitingForTheBuildNodesNodeAgentStopsAtOnceWhenItsContextEnds(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.stop()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	ids := s.scheduler.take()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, id := range ids {
			_ = s.deployer.Run(ctx, id)
		}
	}()
	s.waitForDeploymentLog(app, dep, waitingForTheAgent)

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the build still waits for the Node agent after its context ended")
	}
	if n := len(s.builder.requests()) + len(s.nodeBuilder.requests()); n != 0 {
		t.Errorf("%d builds ran, want none", n)
	}
}

func TestBuildsRunOnTheAppNodeUntilTheBuildNodeIsReady(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	if _, status, failure := s.deployed(app); status != "live" || len(s.builder.requests()) != 1 {
		t.Fatalf("with no Build Node: %s %q, %d builds on the App Node; want live, built there", status, failure, len(s.builder.requests()))
	}

	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	held := s.nodeBuilder.hold() // the setup's test build
	got := s.addNode("10.0.0.5", "root")
	if got.status != http.StatusAccepted {
		t.Fatalf("POST /api/v1/nodes = %d %q", got.status, got.body)
	}
	held.started(t)

	if _, status, failure := s.deployed(app); status != "live" || len(s.builder.requests()) != 2 {
		t.Errorf("with a Build Node setting up: %s %q, %d builds on the App Node; want live, built there", status, failure, len(s.builder.requests()))
	}
	held.finish()
}

func TestBuildsOnTheBuildNodeRunAtOnce(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	held := s.nodeBuilder.hold()
	var done []<-chan struct{}
	deps := map[string]string{} // by App
	for _, name := range []string{"shop", "blog"} {
		app := s.createApp(name)
		deps[app] = s.deploy(app, "")
		done = append(done, s.runQueuedInBackground())
	}
	held.started(t)
	held.started(t)
	docker.waitBuilds(t, 2) // both are building on the Build Node at once
	held.finish()
	for _, d := range done {
		<-d
	}
	for app, dep := range deps {
		if got := s.deploymentStatus(app, dep); got != "live" {
			t.Errorf("a Deployment is %s, want live", got)
		}
		// Each one's bytes are counted with the other's.
		if log := s.plainLog(app, dep); !regexp.MustCompile(`(?m)^==> the build on the Build Node build-1 moved .* from it \(shared with other builds on the Build Node at the time\)$`).MatchString(log) {
			t.Errorf("the Deployment Log doesn't say its link bytes were shared:\n%s", log)
		}
	}
}

func TestABuildIsStoppedOnTheBuildNodeWhenPantalanRestarts(t *testing.T) {
	s := newSeam(t)
	_, docker, _ := s.readyBuildNode("build-1")
	held := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	s.runQueuedInBackground()
	held.started(t)
	docker.waitBuilds(t, 1)

	s.killAndRestart()

	docker.waitEnded(t, 1)
	if got := s.deploymentStatus(app, dep); got != "failed" {
		t.Errorf("after the restart the Deployment is %s, want failed", got)
	}
}
