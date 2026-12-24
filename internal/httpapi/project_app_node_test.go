package httpapi_test

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Apps run on their assigned App Node through its Node agent's link. Builds
// stay where they are: an image built on Pantalan's Node is sent to the App
// Node, and one built on the Build Node is pulled there (app_node_pull_test.go).

// readyAppNode adds a ready App Node named hostname whose Node agent is
// connected, and returns its ID, its Docker's socket and its agent.
func (s *seam) readyAppNode(hostname string, opts ...agentOption) (id string, docker *fakeNodeDocker, agent *fakeNodeAgent) {
	s.t.Helper()
	id, secret := s.addAppNode()
	docker = newFakeNodeDocker(s.t)
	agent = s.startNodeAgent(secret, hostname, append([]agentOption{withDocker(docker.socket)}, opts...)...)
	s.nodeInList(id, `{"id":"`+id+`","role":"app","name":"`+hostname+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	return id, docker, agent
}

// onNode creates a new Project and sets the default assignment used by
// the seam's workload helpers.
func (s *seam) onNode(node string) {
	s.t.Helper()
	s.projectID = s.createProject("on " + node)
	s.appNodeID = node
}

func TestAppsChooseTheirAppNodesWithinOneProject(t *testing.T) {
	s := newSeam(t)
	project := s.project()
	build, _ := s.addBuildNode()
	offline, _ := s.addAppNode()
	added, _, _ := s.readyAppNode("node-b")
	s.appNode(added).nodeHas(2, 4<<30)
	create := func(name, node string) response {
		nodeField := ""
		if node != "" {
			nodeField = fmt.Sprintf(`,"node_id":%q`, node)
		}
		return s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(`{"project_id":%q,"name":%q,"image":"busybox:1","build_type":"image","port":8080%s}`, project, name, nodeField), withToken(adminToken))
	}
	for name, target := range map[string]string{"missing": "", "unknown": "unknown", "build": build, "offline": offline} {
		got := create(name, target)
		if got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" {
			t.Errorf("create on %s = %d %q, want 400 about node_id", name, got.status, got.body)
		}
	}

	left := create("Web", domain.FirstNodeID)
	right := create("API", added)
	if left.status != http.StatusCreated || right.status != http.StatusCreated ||
		field(t, left, "node_id") != domain.FirstNodeID || field(t, right, "node_id") != added {
		t.Fatalf("create Apps in one Project = %s; %s, want distinct assignments", left.body, right.body)
	}
	if got := create("api", domain.FirstNodeID); got.status != http.StatusConflict || field(t, got, "field") != "name" {
		t.Errorf("create duplicate Internal name on another Node = %d %q, want 409 about name", got.status, got.body)
	}
	if got := s.removeNode(added); got.status != http.StatusConflict || !strings.Contains(got.body, "API") {
		t.Errorf("remove App's assigned Node = %d %q, want 409 naming API", got.status, got.body)
	}

	webID, apiID := field(t, left, "id").(string), field(t, right, "id").(string)
	s.setEnv(webID, "API_URL=http://api:8080\n")
	for appID, wantNode := range map[string]string{webID: domain.FirstNodeID, apiID: added} {
		depID := s.deployNow(appID, "")
		got := s.get("/api/v1/apps/"+appID+"/deployments/"+depID, withToken(adminToken))
		if field(t, got, "status") != "live" || field(t, got, "node_id") != wantNode {
			t.Errorf("Deployment = %s, want live on %s", got.body, wantNode)
		}
	}
	if got := s.linksOf(webID); !slices.Equal(got, []string{apiID}) {
		t.Errorf("Web's Links = %v, want %s", got, apiID)
	}
	if got := s.setLimits(apiID, "API", `"memory_limit_mb":256`); got.status != http.StatusOK {
		t.Fatalf("PUT the remote App's Limits = %d %q", got.status, got.body)
	}
	for node, memory := range map[string]int{domain.FirstNodeID: 0, added: 256 << 20} {
		got := s.get("/api/v1/nodes/"+node+"/capacity", withToken(adminToken))
		if got.status != http.StatusOK || field(t, got, "committed_memory") != float64(memory) {
			t.Errorf("capacity on %s = %s, want %d bytes committed", node, got.body, memory)
		}
	}
}

func TestAGitAppInAProjectOnAnAddedAppNodeIsBuiltOnTheFirstNodeAndGoesLiveOnTheAppNode(t *testing.T) {
	s := newSeam(t)
	s.renameNode("node", "primary-builder")
	node, docker, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("shop")

	id := s.deploy(app, "")
	s.deploymentReads.failFirstNodeGet.Store(true)
	s.runQueued()
	s.deploymentReads.failFirstNodeGet.Store(false)

	if status := s.deploymentStatus(app, id); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live without a separate lookup of the first Node", status, s.deploymentError(app, id))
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
	inOrder(t, log, "==> deploying on the App Node node-b", "==> building on the App Node primary-builder", "cached build layers: allowed", "==> sending the image to the App Node node-b", "==> live on the App Node node-b", "==> live at shop.example.test")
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

func TestADeploymentToAnAppNodeThatCantBeReachedFailsAfter30SecondsAndItsRunningAppsKeepRunning(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the first Deployment = %s %q, want live", status, failure)
	}
	agent.stop()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)

	const reason = "the App Node node-b can't be reached: its Node agent isn't connected"
	id := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, id, waitingForNodeB)
	// Only a Deployment waits: a Stop is refused at once, meanwhile too.
	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/stop", "", withToken(adminToken)); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, reason) {
		t.Errorf("stop the App = %d %q, want 503 saying node-b can't be reached", got.status, got.body)
	}

	s.clock.advance(30 * time.Second)
	<-done

	if status, failure := s.deploymentStatus(app, id), s.deploymentError(app, id); status != "failed" || failure != reason {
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
}

func TestProjectCreationDoesNotNeedAnEligibleAppNode(t *testing.T) {
	s := newSeam(t)
	s.addAppNode() // not connected
	if err := s.store.SetNodeState(t.Context(), domain.FirstNodeID, domain.NodeSettingUp); err != nil {
		t.Fatal(err)
	}
	s.runtime.failNetworks(fmt.Errorf("Docker cannot create networks"))
	id := s.createProject("Shop")

	if got := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(`{"project_id":%q,"name":"web","repo_url":"https://example.test/web.git"}`, id), withToken(adminToken)); got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" {
		t.Errorf("POST an App with no eligible Node = %d %q, want 400 about node_id", got.status, got.body)
	}
	for _, req := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/projects", `{"name":"Blog","node_id":"node"}`},
		{http.MethodPut, "/api/v1/projects/" + id, `{"name":"Shop","upload_limit_mb":512,"node_id":"node"}`},
	} {
		if got := s.do(req.method, req.path, req.body, withToken(adminToken)); got.status != http.StatusBadRequest || !strings.Contains(got.body, "node_id") {
			t.Errorf("%s a Project with node_id = %d %q, want 400 about the removed field", req.method, got.status, got.body)
		}
	}
}

func TestAnEmptyAppNodeCanBeRemovedWhileItsFormerProjectStillServesElsewhere(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("temporary")
	s.deployNow(app, "")
	s.appNodeID = domain.FirstNodeID
	remaining := s.createApp("remaining")
	live := s.deployNow(remaining, "")

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE App = %d %q, want 204", got.status, got.body)
	}
	if got := s.removeNode(node); got.status != http.StatusNoContent {
		t.Fatalf("DELETE empty App Node = %d %q, want 204", got.status, got.body)
	}
	agent.wantRemoved()
	if got := s.get("/api/v1/nodes/"+node, withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET removed Node = %d %q, want 404", got.status, got.body)
	}
	if got := s.get("/api/v1/apps/"+remaining+"/deployments/"+live, withToken(adminToken)); field(t, got, "status") != "live" || field(t, got, "node_id") != domain.FirstNodeID {
		t.Errorf("remaining App's Deployment = %d %q, want unchanged and live", got.status, got.body)
	}
}

func TestChangingProjectsKeepsTheAppNodeAndLiveDeployment(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set("203.0.113.20")
	s.onNode(node)
	home := s.project()
	app := s.createApp("web")
	live := s.deployNow(app, "")
	target := s.createProject("Elsewhere")

	got := s.editApp(app, "web", target, "web")
	if got.status != http.StatusOK || field(t, got, "project_id") != target ||
		field(t, got, "node_id") != node || field(t, got, "public_ip") != "203.0.113.20" {
		t.Fatalf("PUT a Project change = %d %q, want the new Project and the same App Node", got.status, got.body)
	}
	read := s.get("/api/v1/apps/"+app, withToken(adminToken))
	summary := field(t, read, "deployment_summary").(map[string]any)
	if summary["total"] != float64(1) || summary["live"].(map[string]any)["id"] != live ||
		field(t, read, "serving_public_ip") != "203.0.113.20" {
		t.Errorf("GET the moved App = %s, want its existing Deployment still serving on node-b", read.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+home, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the former Project = %d %q, want 204", got.status, got.body)
	}
	if got := s.removeNode(node); got.status != http.StatusConflict || !strings.Contains(got.body, "web") {
		t.Errorf("DELETE the moved App's Node = %d %q, want 409 naming web", got.status, got.body)
	}
}

func TestChangingProjectsWithNothingLiveKeepsTheAppNode(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	app := s.createApp("web")
	target := s.createProject("Elsewhere")

	if got := s.editApp(app, "web", target, "web"); got.status != http.StatusOK ||
		field(t, got, "project_id") != target || field(t, got, "node_id") != domain.FirstNodeID {
		t.Fatalf("PUT a Project change = %d %q, want the new Project and the same App Node", got.status, got.body)
	}
	if queued := s.scheduler.take(); len(queued) != 0 {
		t.Errorf("the move queued %v, want nothing", queued)
	}
	s.deployNow(app, "")
	if len(s.runtime.containersOf(app)) != 1 || len(s.appNode(node).containersOf(app)) != 0 {
		t.Error("the first Deployment after the membership change did not go live on the assigned Node")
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
