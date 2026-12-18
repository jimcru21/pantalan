package httpapi_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// With a Build Node, an added App Node's Docker pulls the image itself
// from the Build Node's registry (ADR 0019): for each pull its Node agent
// listens on a port of its loopback and passes each request on to
// Pantalan, which passes it to the registry.

// pullingOnNodeB is the line a Deployment logs as the App Node node-b
// pulls what a build on the Build Node build-1 pushed.
const pullingOnNodeB = "==> pulling the image from the Build Node build-1's registry on the App Node node-b"

func TestWithABuildNodeAnAddedAppNodePullsTheImageItselfAndPantalansNodeNeverHasIt(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")

	id, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if len(s.nodeBuilder.requests()) != 1 || len(s.builder.requests()) != 0 {
		t.Errorf("builds: %d on the Build Node, %d on the first Node; want the one on the Build Node", len(s.nodeBuilder.requests()), len(s.builder.requests()))
	}
	image := "pantalan/" + app + ":" + id
	b := s.appNode(node)
	if pulls := b.pulls(); len(pulls) != 1 || !strings.HasPrefix(pulls[0], "127.0.0.1:") || !strings.HasSuffix(pulls[0], "/"+image) {
		t.Errorf("pulls on node-b = %v, want %s from a port on its loopback", pulls, image)
	}
	if images := b.images(); !slices.Equal(images, []string{image}) {
		t.Errorf("images on node-b = %v, want only %s", images, image)
	}
	if pulls, images := s.runtime.pulls(), s.runtime.images(); len(pulls) != 0 || len(images) != 0 {
		t.Errorf("Pantalan's Node pulled %v and has images %v, want neither", pulls, images)
	}
	log := s.plainLog(app, id)
	inOrder(t, log, "==> building on the Build Node build-1", pullingOnNodeB, "==> using port", "==> live on the App Node node-b")
	if strings.Contains(log, "==> sending the image") {
		t.Errorf("the Deployment Log says the image was sent, want it pulled:\n%s", log)
	}
	if took := regexp.MustCompile("(?m)^" + regexp.QuoteMeta(pullingOnNodeB) + ` took \S+: [1-9]\d* B$`); !took.MatchString(log) {
		t.Errorf("the Deployment Log doesn't match %s, how long the pull took and what it moved:\n%s", took, log)
	}
}

// registryRequest is one request the Build Node's registry got.
type registryRequest struct{ method, path, authorization string }

// recordingRegistry is fakeRegistry, with what it was asked.
func recordingRegistry(t *testing.T) (addr string, asked func() []registryRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []registryRequest
	zot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, registryRequest{r.Method, r.URL.Path, r.Header.Get("Authorization")})
		mu.Unlock()
		io.WriteString(w, "{}")
	}))
	t.Cleanup(zot.Close)
	return zot.Listener.Addr().String(), func() []registryRequest {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// nodeBAndItsSecret is readyAppNode for node-b, with its Node's secret.
func (s *seam) nodeBAndItsSecret() (id, secret string) {
	s.t.Helper()
	id, secret = s.addAppNode()
	s.startNodeAgent(secret, "node-b", withDocker(newFakeNodeDocker(s.t).socket))
	s.nodeInList(id, `{"id":"`+id+`","name":"node-b"}`)
	return id, secret
}

// askRegistry sends method path to Pantalan's registry route with a Node's
// secret, as its Node agent passes its Docker's requests on.
func (s *seam) askRegistry(method, path, secret string) response {
	s.t.Helper()
	return s.do(method, "/node-agent/registry"+path, "", withToken(secret))
}

func TestPantalanPassesOnOnlyReadsOfTheAppBeingPulledFromItsAppNodeWhileThePullRuns(t *testing.T) {
	registry, asked := recordingRegistry(t)
	s := newSeam(t, withBuildNodeRegistry(registry, freeLoopbackAddr(t)))
	buildID, buildSecret := s.addBuildNode()
	s.startNodeAgent(buildSecret, "build-1", withDocker(newFakeNodeDocker(t).socket))
	s.nodeInList(buildID, readyNode(buildID, "build-1"))
	node, secret := s.nodeBAndItsSecret()
	_, otherSecret := s.addAppNode()
	s.onNode(node)
	app, other := s.createApp("shop"), s.createApp("blog")
	held := s.appNode(node).holdPulls()
	dep := s.deploy(app, "")
	repo := "/v2/pantalan/" + app
	manifest := repo + "/manifests/" + dep

	if got := s.askRegistry(http.MethodGet, manifest, secret); got.status != http.StatusForbidden {
		t.Errorf("GET the manifest before the pull = %d %q, want 403", got.status, got.body)
	}
	done := s.runQueuedInBackground()
	held.started(t)

	for _, c := range []struct {
		name, method, path, secret string
		want                       int
	}{
		{"the version check", http.MethodGet, "/v2/", secret, http.StatusOK},
		{"the App's manifest", http.MethodGet, manifest, secret, http.StatusOK},
		{"the App's manifest, HEAD", http.MethodHead, manifest, secret, http.StatusOK},
		{"a blob of the App's", http.MethodGet, repo + "/blobs/sha256:abc", secret, http.StatusOK},
		{"a push to the App's repository", http.MethodPut, manifest, secret, http.StatusForbidden},
		{"an upload", http.MethodPost, repo + "/blobs/uploads/", secret, http.StatusForbidden},
		{"a delete", http.MethodDelete, manifest, secret, http.StatusForbidden},
		{"another App's repository", http.MethodGet, "/v2/pantalan/" + other + "/manifests/" + dep, secret, http.StatusForbidden},
		{"a repository that starts as the App's does", http.MethodGet, repo + "x/manifests/" + dep, secret, http.StatusForbidden},
		{"another App's, through the App's", http.MethodGet, repo + "/..%2F" + other + "/manifests/" + dep, secret, http.StatusForbidden},
		{"the catalog", http.MethodGet, "/v2/_catalog", secret, http.StatusForbidden},
		{"another App Node's secret", http.MethodGet, manifest, otherSecret, http.StatusForbidden},
		{"the Build Node's secret", http.MethodGet, manifest, buildSecret, http.StatusForbidden},
		{"no Node's secret", http.MethodGet, manifest, "not-a-secret", http.StatusUnauthorized},
		{"the Admin Token", http.MethodGet, manifest, adminToken, http.StatusUnauthorized},
	} {
		before := len(asked())
		got := s.askRegistry(c.method, c.path, c.secret)
		if got.status != c.want {
			t.Errorf("%s: %s %s = %d %q, want %d", c.name, c.method, c.path, got.status, got.body, c.want)
		}
		if reached := len(asked()) > before; reached != (c.want == http.StatusOK) {
			t.Errorf("%s: %s %s reached the registry: %v", c.name, c.method, c.path, reached)
		}
	}
	held.finish()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	if got := s.askRegistry(http.MethodGet, manifest, secret); got.status != http.StatusForbidden {
		t.Errorf("GET the manifest after the pull = %d %q, want 403", got.status, got.body)
	}
	for _, r := range asked() {
		if r.authorization != "" {
			t.Errorf("the registry got %+v, want no Node's secret", r)
		}
	}
}

// waitingForNodeB is the line a Deployment logs while its pull waits for
// node-b's Node agent to connect.
const waitingForNodeB = "==> waiting for the App Node node-b's Node agent to connect"

// cutWhileBuilding starts a Deployment of a new App on node-b, whose Node
// agent's link drops while the build runs on the Build Node, and lets the
// build end.
func (s *seam) cutWhileBuilding() (app, dep string, agent *fakeNodeAgent, done <-chan struct{}) {
	s.t.Helper()
	s.readyBuildNode("build-1")
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	held := s.nodeBuilder.hold()
	app = s.createApp("shop")
	dep = s.deploy(app, "")
	done = s.runQueuedInBackground()
	held.started(s.t)
	agent.cut()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	held.finish()
	return app, dep, agent, done
}

func TestAPullWaitsForItsAppNodesNodeAgentToConnectAgain(t *testing.T) {
	s := newSeam(t)
	app, dep, agent, done := s.cutWhileBuilding()
	s.waitForDeploymentLog(app, dep, waitingForNodeB)

	agent.reconnect()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), waitingForNodeB, pullingOnNodeB, "==> live on the App Node node-b")
}

func TestAPullWhoseAppNodesNodeAgentDoesntConnectWithin30SecondsFailsTheDeployment(t *testing.T) {
	s := newSeam(t)
	app, dep, _, done := s.cutWhileBuilding()
	s.waitForDeploymentLog(app, dep, waitingForNodeB)

	s.clock.advance(30 * time.Second)
	<-done

	const reason = "pull the image from the Build Node build-1's registry on the App Node node-b: its Node agent isn't connected"
	if status, failure := s.deploymentStatus(app, dep), s.deploymentError(app, dep); status != "failed" || !strings.Contains(failure, reason) {
		t.Errorf("the Deployment = %s %q, want failed: %s", status, failure, reason)
	}
}

func TestAPullWaitsForItsAppNodesNodeAgentToReplaceItself(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	node, secret := s.addAppNode()
	docker := withDocker(newFakeNodeDocker(t).socket)
	before := s.startNodeAgent(secret, "node-b", docker)
	s.nodeInList(node, `{"id":"`+node+`","name":"node-b"}`)
	s.onNode(node)
	held := s.nodeBuilder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	before.stop() // it connects again as another version, while the build runs
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	agent := s.startNodeAgent(secret, "node-b", docker, running("v1.1.0"), restartHeld(gate))
	t.Cleanup(release)           // before the agent stops
	agent.waitBinary(fakeBinary) // swapped in; its restart held

	held.finish()
	const waiting = "==> waiting for the App Node node-b's Node agent to replace itself with Pantalan's version"
	s.waitForDeploymentLog(app, dep, waiting)
	release()
	<-done

	if status := s.deploymentStatus(app, dep); status != "live" {
		t.Errorf("the Deployment = %s %q, want live", status, s.deploymentError(app, dep))
	}
	inOrder(t, s.plainLog(app, dep), waiting, pullingOnNodeB, "==> live on the App Node node-b")
}

func TestAFailedPullOnAnAddedAppNodeFailsTheDeploymentAndTheLiveOneKeepsServing(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")
	live, _, _ := s.deployed(app)
	b := s.appNode(node)
	ctrs, images := b.containersOf(app), b.images()
	b.failPulls("manifest unknown")

	id, status, failure := s.deployed(app)

	const reason = "pull the image from the Build Node build-1's registry on the App Node node-b: manifest unknown"
	if status != "failed" || !strings.Contains(failure, reason) {
		t.Errorf("the Deployment = %s %q, want failed saying %q", status, failure, reason)
	}
	if log := s.plainLog(app, id); !strings.Contains(log, "==> deployment failed: build: "+reason) || strings.Contains(log, "==> sending the image") {
		t.Errorf("the Deployment Log doesn't say the pull failed, or falls back:\n%s", log)
	}
	if got := s.deploymentStatus(app, live); got != "live" || !slices.Equal(b.containersOf(app), ctrs) {
		t.Errorf("the Deployment before is %s in containers %v, want live in %v", got, b.containersOf(app), ctrs)
	}
	if !slices.Equal(b.images(), images) || len(s.runtime.images()) != 0 {
		t.Errorf("images: %v on node-b, %v on Pantalan's Node; want only %v, on node-b", b.images(), s.runtime.images(), images)
	}
}

// pullHeldOnNodeB starts a Deployment of a new App on node-b and holds it
// mid-pull; port is where node-b's Docker pulls from.
func (s *seam) pullHeldOnNodeB() (app, dep, port string, done <-chan struct{}) {
	s.t.Helper()
	s.readyBuildNode("build-1")
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	held := s.appNode(node).holdPulls()
	app = s.createApp("shop")
	dep = s.deploy(app, "")
	done = s.runQueuedInBackground()
	held.started(s.t)
	port, _, _ = strings.Cut(s.appNode(node).pulls()[0], "/")
	return app, dep, port, done
}

// wantClosed waits until no one listens at addr.
func wantClosed(t *testing.T, addr string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatalf("%s still listens, want the pull's port closed", addr)
		}
	}
}

func TestCancellingADeploymentStopsItsPullOnAnAddedAppNodeAndClosesItsPort(t *testing.T) {
	s := newSeam(t)
	app, dep, port, done := s.pullHeldOnNodeB()
	c, err := net.Dial("tcp", port)
	if err != nil {
		t.Fatalf("nothing listens at %s while the pull runs: %v", port, err)
	}
	c.Close()

	got := s.cancelDeployment(app, dep)

	decodeDeployment(t, "cancel", got, http.StatusOK)
	<-done
	if status := s.deploymentStatus(app, dep); status != "cancelled" {
		t.Errorf("the Deployment = %s, want cancelled", status)
	}
	wantClosed(t, port)
}

func TestAPullOnAnAddedAppNodePastTheTimeLimitStopsAndItsPortCloses(t *testing.T) {
	s := newSeam(t, withBuildLimit(500*time.Millisecond))
	app, dep, port, done := s.pullHeldOnNodeB()

	<-done

	const want = "the build took longer than 500ms, its time limit"
	if status, failure := s.deploymentStatus(app, dep), s.deploymentError(app, dep); status != "failed" || failure != want {
		t.Errorf("the Deployment = %s %q, want failed %q", status, failure, want)
	}
	wantClosed(t, port)
}

func TestAPullsPortClosesOnceItHasEnded(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	if _, status, failure := s.deployed(s.createApp("shop")); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	port, _, _ := strings.Cut(s.appNode(node).pulls()[0], "/")
	wantClosed(t, port)
}

// pullMoved is what the Deployment Log log says the pull moved.
func pullMoved(t *testing.T, log string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^==> pulling the image from the Build Node build-1's registry.* took \S+: (.+)$`).FindStringSubmatch(log)
	if m == nil {
		t.Fatalf("the Deployment Log doesn't say what the pull moved:\n%s", log)
	}
	return m[1]
}

func TestPullsOnSeveralNodesAtOnceEachLogTheirOwnBytes(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	b, _, _ := s.readyAppNode("node-b")
	c, _, _ := s.readyAppNode("node-c")
	apps := []string{s.createApp("home")} // on Pantalan's Node
	runtimes := []*fakeRuntime{s.runtime, s.appNode(b), s.appNode(c)}
	s.onNode(b)
	apps = append(apps, s.createApp("shop"))
	s.onNode(c)
	apps = append(apps, s.createApp("blog"))
	alone := map[string]string{} // what each App's pull moves with no other running
	for _, app := range apps {
		id, status, failure := s.deployed(app)
		if status != "live" {
			t.Fatalf("a Deployment = %s %q, want live", status, failure)
		}
		alone[app] = pullMoved(t, s.plainLog(app, id))
	}

	var held []*heldBuilds
	for _, r := range runtimes {
		held = append(held, r.holdPulls())
	}
	deps := map[string]string{}
	var done []<-chan struct{}
	for i, app := range apps {
		deps[app] = s.deploy(app, "")
		done = append(done, s.runQueuedInBackground())
		held[i].started(t)
	}
	for i := range held { // each ends while the ones after it still run
		held[i].finish()
		<-done[i]
	}

	for app, dep := range deps {
		if got := pullMoved(t, s.plainLog(app, dep)); got != alone[app] {
			t.Errorf("a pull overlapping others moved %s, want its own %s", got, alone[app])
		}
	}
}

func TestAReadOfTheRegistryStillRunningWhenItsPullEndsIsCutOff(t *testing.T) {
	began := make(chan struct{})
	zot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		http.NewResponseController(w).Flush()
		close(began)
		<-r.Context().Done() // a blob that never ends
	}))
	t.Cleanup(zot.Close)
	s := newSeam(t, withBuildNodeRegistry(zot.Listener.Addr().String(), freeLoopbackAddr(t)))
	s.readyBuildNode("build-1")
	node, secret := s.nodeBAndItsSecret()
	s.onNode(node)
	held := s.appNode(node).holdPulls()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	// Straight to Pantalan, as a Node agent that never lets go would.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.srv.URL+"/node-agent/registry/v2/pantalan/"+app+"/blobs/sha256:abc", nil)
	if err != nil {
		t.Fatal(err)
	}
	withToken(secret)(req)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if resp, err := s.client.Do(req); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	<-began

	decodeDeployment(t, "cancel", s.cancelDeployment(app, dep), http.StatusOK)
	<-done

	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the read still runs 5s after its pull was cancelled")
	}
}
