package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A Project runs on the App Node it was created on: its Apps' containers
// run in that Node's Docker, reached through its Node agent's link. Builds
// stay where they are, and a built image is sent to the App Node through
// Pantalan.

// readyAppNode adds a ready App Node named hostname whose Node agent is
// connected, and returns its ID, its Docker's socket and its agent.
func (s *seam) readyAppNode(hostname string) (id string, docker *fakeNodeDocker, agent *fakeNodeAgent) {
	s.t.Helper()
	id, secret := s.addAppNode()
	docker = newFakeNodeDocker(s.t)
	agent = s.startNodeAgent(secret, hostname, withDocker(docker.socket))
	s.nodeInList(id, `{"id":"`+id+`","role":"app","name":"`+hostname+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	return id, docker, agent
}

// createProjectOn creates a Project named name on the App Node with ID
// node through the API and returns its ID.
func (s *seam) createProjectOn(name, node string) string {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/projects", fmt.Sprintf(`{"name":%q,"node_id":%q}`, name, node), withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create Project %s on %s = %d %q, want 201", name, node, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

// onNode has the Apps the seam creates from now on go in a new Project
// on the App Node with ID node.
func (s *seam) onNode(node string) {
	s.t.Helper()
	s.projectID = s.createProjectOn("on "+node, node)
}

func TestAGitAppInAProjectOnAnAddedAppNodeIsBuiltOnTheFirstNodeAndGoesLiveOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	node, docker, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")

	id, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if reqs := s.builder.requests(); len(reqs) != 1 {
		t.Errorf("builds on the first Node = %d, want 1", len(reqs))
	}
	image := "pantalan/" + app + ":" + id
	b := s.appNode(node)
	if ctrs := b.containersOf(app); len(ctrs) != 1 {
		t.Fatalf("containers on node-b = %v, want the App's one", ctrs)
	}
	if ctrs := s.runtime.containersOf(app); len(ctrs) != 0 {
		t.Errorf("containers on the first Node = %v, want none", ctrs)
	}
	if !strings.Contains(strings.Join(b.images(), " "), image) {
		t.Errorf("images on node-b = %v, want %s sent there", b.images(), image)
	}
	if slices.Contains(s.runtime.images(), image) {
		t.Errorf("images on the first Node = %v, want %s removed once node-b has it", s.runtime.images(), image)
	}
	if !strings.Contains(docker.received(), "run "+image+"\n") {
		t.Errorf("node-b's Docker got %q, want the container run through its link", docker.received())
	}
	log := s.plainLog(app, id)
	inOrder(t, log, "==> deploying on the App Node node-b", "==> building", "==> sending the image to the App Node node-b", "==> live on the App Node node-b", "==> live at shop.example.test")
	if took := regexp.MustCompile(`(?m)^==> sending the image to the App Node node-b took [0-9.hms]+: [0-9]+ B$`); !took.MatchString(log) {
		t.Errorf("the Deployment Log doesn't say how long sending the image took:\n%s", log)
	}
}

func TestAnImageAppInAProjectOnAnAddedAppNodePullsThereWithItsOwnLogin(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.privateImageApp("api", "ghcr.io/acme/api:2", "acme", "s3cret")

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	b := s.appNode(node)
	if pulls := b.pullsWithLogins(); len(pulls) != 1 || pulls[0].ref != "ghcr.io/acme/api:2" || pulls[0].login.Username != "acme" || pulls[0].login.Password != "s3cret" {
		t.Errorf("pulls on node-b = %+v, want the Image with the App's login", pulls)
	}
	if pulls := s.runtime.pulls(); len(pulls) != 0 {
		t.Errorf("pulls on the first Node = %v, want none", pulls)
	}
	if len(b.containersOf(app)) != 1 || len(s.runtime.containersOf(app)) != 0 {
		t.Errorf("containers: %v on node-b, %v on the first Node; want the App's on node-b only", b.containersOf(app), s.runtime.containersOf(app))
	}
}

func TestWithABuildNodeAnAppOnAnAddedAppNodeIsBuiltThereAndItsImageSentToTheAppNode(t *testing.T) {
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
	if images := s.appNode(node).images(); !slices.Contains(images, "pantalan/"+app+":"+id) {
		t.Errorf("images on node-b = %v, want the built one", images)
	}
	inOrder(t, s.plainLog(app, id), "==> building on the Build Node build-1", pullingFromTheRegistry, "==> sending the image to the App Node node-b")
	if images := s.runtime.images(); len(images) != 0 {
		t.Errorf("images on the first Node = %v, want none once sent", images)
	}
}

func TestAppsInAProjectOnAnAddedAppNodeJoinItsNetworkThereUnderTheirInternalNames(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	web, api := s.createApp("web"), s.createApp("api")
	s.setEnv(web, "API_URL=http://${{ api.INTERNAL_URL }}\n")

	for _, app := range []string{api, web} {
		if _, status, failure := s.deployed(app); status != "live" {
			t.Fatalf("the Deployment = %s %q, want live", status, failure)
		}
	}

	b := s.appNode(node)
	network := "pantalan-" + s.project()
	for app, name := range map[string]string{web: "web", api: "api"} {
		if net, alias := b.networkOf(b.containersOf(app)[0]); net != network || alias != name {
			t.Errorf("%s's container on node-b is on %q as %q, want %s as %s", name, net, alias, network, name)
		}
	}
	if _, ok := s.runtime.networkList()[network]; ok {
		t.Errorf("the first Node has the Project's network, want it on node-b only")
	}
}

func TestStopStartRestartAndRollbackWorkOnAnAddedAppNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	first := s.deploy(app, "v1")
	s.runQueued()
	s.deploy(app, "v2")
	s.runQueued()
	b := s.appNode(node)

	for action, exited := range map[string]bool{"stop": true, "start": false, "restart": false} {
		s.appAction(app, action)
		ctrs := b.containersOf(app)
		b.mu.Lock()
		got := b.containers[ctrs[0]].exited
		b.mu.Unlock()
		if len(ctrs) != 1 || got != exited {
			t.Errorf("after %s the App's containers on node-b = %v, exited %v; want one, exited %v", action, ctrs, got, exited)
		}
	}
	got := s.redeploy(app, first, withToken(adminToken))
	if got.status != http.StatusAccepted {
		t.Fatalf("redeploy = %d %q, want 202", got.status, got.body)
	}
	s.runQueued()
	rollback := s.get("/api/v1/apps/"+app+"/deployments/"+field(t, got, "id").(string), withToken(adminToken))
	if field(t, rollback, "status") != "live" || field(t, rollback, "commit") != "commit-of-v1" {
		t.Errorf("the rollback = %q, want commit-of-v1 live", rollback.body)
	}
	if ctrs := b.containersOf(app); len(ctrs) != 1 || len(s.runtime.containersOf(app)) != 0 {
		t.Errorf("after the rollback, containers on node-b = %v, on the first Node = %v; want one on node-b", ctrs, s.runtime.containersOf(app))
	}
}

func TestLimitsAndVolumesWorkOnAnAddedAppNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	b := s.appNode(node)
	b.nodeHas(2, 4<<30)
	app := s.createApp("web")

	if got := s.setLimits(app, "web", `"cpu_limit":3`); got.status != http.StatusBadRequest || field(t, got, "field") != "cpu_limit" {
		t.Errorf("PUT a CPU Limit over node-b's 2 CPUs = %d %q, want 400 about cpu_limit", got.status, got.body)
	}
	if got := s.setLimits(app, "web", `"cpu_limit":1.5,"memory_limit_mb":256`); got.status != http.StatusOK {
		t.Fatalf("PUT Limits = %d %q, want 200", got.status, got.body)
	}
	s.mustAddVolume(app, "/data")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	ctr := b.containersOf(app)[0]
	b.mu.Lock()
	c := b.containers[ctr]
	b.mu.Unlock()
	if c.cpus != 1.5 || c.memory != 256<<20 {
		t.Errorf("the container on node-b has %v CPUs and %d bytes, want 1.5 and 256 MiB", c.cpus, c.memory)
	}
	if path, ok := b.mountAt(ctr, "/data"); !ok || !b.hasVolume(path) {
		t.Errorf("the container on node-b mounts %q at /data (%v), want a volume there", path, ok)
	}
	if got := s.get("/api/v1/apps/"+app+"/volumes", withToken(adminToken)); got.status != http.StatusOK {
		t.Errorf("GET the Volumes = %d %q, want 200 read on node-b", got.status, got.body)
	}
}

func TestADeploymentToAnAppNodeThatCantBeReachedFailsAtOnceAndItsRunningAppsKeepRunning(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the first Deployment = %s %q, want live", status, failure)
	}
	agent.stop()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)

	done := make(chan struct{})
	var id, status, failure string
	go func() {
		defer close(done)
		id, status, failure = s.deployed(app)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the Deployment still runs 5s after it started, want it failed at once")
	}

	const reason = "the App Node node-b can't be reached: its Node agent isn't connected"
	if status != "failed" || failure != reason {
		t.Errorf("the Deployment = %s %q, want failed: %s", status, failure, reason)
	}
	if log := s.plainLog(app, id); !strings.Contains(log, "==> deployment failed: "+reason) {
		t.Errorf("the Deployment Log doesn't say why:\n%s", log)
	}
	if n := len(s.builder.requests()); n != 1 {
		t.Errorf("%d builds, want only the first Deployment's", n)
	}
	b := s.appNode(node)
	ctrs := b.containersOf(app)
	if len(ctrs) != 1 {
		t.Fatalf("the App's containers on node-b = %v, want the live one", ctrs)
	}
	if running, _ := b.Running(t.Context(), ctrs[0]); !running {
		t.Error("the live container on node-b stopped, want it running")
	}
	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/stop", "", withToken(adminToken)); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, reason) {
		t.Errorf("stop the App = %d %q, want 503 saying node-b can't be reached", got.status, got.body)
	}
}

func TestAProjectIsCreatedOnlyOnAReadyAppNode(t *testing.T) {
	s := newSeam(t)
	build, _ := s.addBuildNode()
	app, _ := s.addAppNode()
	for name, node := range map[string]string{"no Node": "nope", "the Build Node": build} {
		got := s.do(http.MethodPost, "/api/v1/projects", `{"name":"Shop","node_id":"`+node+`"}`, withToken(adminToken))
		if got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" {
			t.Errorf("POST a Project on %s = %d %q, want 400 about node_id", name, got.status, got.body)
		}
	}
	if got := s.createProjectOn("Shop", app); got == "" {
		t.Error("no Project on the ready App Node")
	}
	if got := s.do(http.MethodPost, "/api/v1/projects", `{"name":"Blog"}`, withToken(adminToken)); field(t, got, "node_id") != "node" {
		t.Errorf("POST a Project with no node_id = %d %q, want it on the Node Pantalan is installed on", got.status, got.body)
	}
	// Its App Node is never changed.
	id := s.createProjectOn("Docs", app)
	if got := s.do(http.MethodPut, "/api/v1/projects/"+id, `{"name":"Manuals","upload_limit_mb":512,"node_id":"node"}`, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("PUT a rename with another node_id = %d %q, want 400", got.status, got.body)
	}
	if got := s.get("/api/v1/projects/"+id, withToken(adminToken)); field(t, got, "node_id") != app {
		t.Errorf("GET the Project = %q, want it still on %s", got.body, app)
	}
}

func TestAnAppNodeWithProjectsOnItCantBeRemoved(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.createProjectOn("Shop", node)
	s.createProjectOn("Blog", node)
	s.createProject("Docs")

	got := s.removeNode(node)

	if got.status != http.StatusConflict || !strings.Contains(got.body, "Blog, Shop") || strings.Contains(got.body, "Docs") {
		t.Errorf("DELETE an App Node with Projects = %d %q, want 409 naming Blog and Shop", got.status, got.body)
	}
	s.nodeInList(node, `{"id":"`+node+`","name":"node-b"}`)
}

func TestMovingAnAppWithVolumesToAnotherAppNodeIsRefused(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	app := s.createApp("web")
	s.mustAddVolume(app, "/data")
	s.deployed(app)
	target := s.createProjectOn("Elsewhere", node)

	got := s.editApp(app, "web", target, "web")

	if got.status != http.StatusConflict || field(t, got, "field") != "project_id" || !strings.Contains(field(t, got, "error").(string), "Volumes") {
		t.Fatalf("PUT a move of an App with Volumes to node-b = %d %q, want 409 about project_id saying why", got.status, got.body)
	}
	if read := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, read, "project_id") != s.project() {
		t.Errorf("the App after the refusal = %s, want it in its Project still", read.body)
	}
	if len(s.scheduler.take()) != 0 || len(s.runtime.containersOf(app)) != 1 {
		t.Errorf("the refused move queued a Deployment or touched the container")
	}
}

func TestMovingAnAppToAnotherAppNodeRedeploysItsLiveRevisionThereAndAnswersWithThatNodesPublicIP(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set("203.0.113.20")
	app := s.createApp("web")
	live := s.deploy(app, "v1")
	s.runQueued()
	s.deploy(app, "v2")
	s.runQueued()
	if got := s.redeploy(app, live, withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("redeploy = %d %q", got.status, got.body)
	}
	s.runQueued() // v1 is live again
	target := s.createProjectOn("Elsewhere", node)

	got := s.editApp(app, "web", target, "web")

	if got.status != http.StatusOK || field(t, got, "project_id") != target || field(t, got, "moved_to_public_ip") != "203.0.113.20" {
		t.Fatalf("PUT a move to node-b = %d %q, want 200 with node-b's Public IP", got.status, got.body)
	}
	if ctrs := s.runtime.containersOf(app); len(ctrs) != 1 {
		t.Errorf("containers on the first Node right after the move = %v, want the live one serving still", ctrs)
	}
	s.runQueued()
	deps := s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken))
	var list []map[string]any
	if err := json.Unmarshal([]byte(deps.body), &list); err != nil || len(list) == 0 {
		t.Fatalf("GET the Deployments = %q: %v", deps.body, err)
	}
	newest := list[0]
	if newest["status"] != "live" || newest["commit"] != "commit-of-v1" || newest["node_id"] != node {
		t.Errorf("the newest Deployment = %v, want the live revision commit-of-v1 live on node-b", newest)
	}
	if len(s.appNode(node).containersOf(app)) != 1 || len(s.runtime.containersOf(app)) != 0 {
		t.Errorf("containers: %v on node-b, %v on the first Node; want the App's on node-b only", s.appNode(node).containersOf(app), s.runtime.containersOf(app))
	}
	if _, routed := s.router.table()["web.example.test"]; routed {
		t.Errorf("the first Node still routes web.example.test: %v", s.router.table())
	}

	if got := s.editApp(app, "web", s.project(), "web"); got.status != http.StatusOK || field(t, got, "moved_to_public_ip") != nil {
		t.Errorf("PUT a move back with nothing in flight = %d %q, want 200 with no Public IP (the first Node's is unknown)", got.status, got.body)
	}
}

func TestMovingAnAppWithNothingLiveToAnotherAppNodeStartsNoDeployment(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	app := s.createApp("web")
	target := s.createProjectOn("Elsewhere", node)

	if got := s.editApp(app, "web", target, "web"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-b = %d %q, want 200", got.status, got.body)
	}
	if queued := s.scheduler.take(); len(queued) != 0 {
		t.Errorf("the move queued %v, want nothing", queued)
	}
}

func TestDeletingAnAppOnAnAddedAppNodeRemovesItsContainerThere(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	s.deployed(app)

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q, want 204", got.status, got.body)
	}
	if b := s.appNode(node); len(b.containersOf(app)) != 0 || len(b.images()) != 0 {
		t.Errorf("node-b still has the App's containers %v or images %v", b.containersOf(app), b.images())
	}
}
