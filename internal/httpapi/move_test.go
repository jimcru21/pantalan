package httpapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// Moving an App to another Project, or renaming it so its Internal name
// changes, takes effect on its live container at once: it leaves the old
// network and joins the new one under its new Internal name, with no
// restart.

// editApp PUTs the App's settings as createApp made them, with project
// and name instead.
func (s *seam) editApp(appID, from, project, name string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/%s.git","port":8080}`,
		project, name, from)
	return s.do(http.MethodPut, "/api/v1/apps/"+appID, body, withToken(adminToken))
}

func (s *seam) moveNode(app, node string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+app+"/move", fmt.Sprintf(`{"node_id":%q}`, node), withToken(adminToken))
}

func TestAnAppWithoutALiveDeploymentMovesWithoutDeploying(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	node, _, _ := s.readyAppNode("node-b")

	got := s.moveNode(app, node)
	if got.status != http.StatusOK || field(t, got, "node_id") != node || field(t, got, "project_id") != s.project() {
		t.Fatalf("move the undeployed App = %d %s, want 200 on the new Node in the same Project", got.status, got.body)
	}
	assertJSON(t, "GET Deployments after move", s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken)), http.StatusOK, `[]`)
}

func TestAnUndeployedAppKeepsItsAssignmentWhenTheDestinationCannotJoinItsProject(t *testing.T) {
	s := newSeam(t)
	from, _, _ := s.readyAppNode("old")
	s.appNodeID = from
	app := s.createPrivateApp("web")
	s.runtime.failNetworks(errors.New("the Docker bridge cannot be created"))
	got := s.moveNode(app, domain.FirstNodeID)
	if got.status != http.StatusConflict || !strings.Contains(got.body, "private connectivity") {
		t.Fatalf("move without private connectivity = %d %q, want 409 explaining it", got.status, got.body)
	}
	got = s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "node_id") != from || field(t, got, "pending_node_id") != nil {
		t.Errorf("GET App after refusal = %q, want the original assignment and no pending move", got.body)
	}
	assertJSON(t, "GET Deployments after refusal", s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken)), http.StatusOK, `[]`)
}

func TestALiveAppMovesItsLiveRevisionAndKeepsBothNodesUntilCutover(t *testing.T) {
	s := newSeam(t)
	s.project()
	from, _, old := s.readyAppNode("old")
	s.appNodeID = from
	s.backendOn(from)
	app := s.createApp("web")
	live := s.deployNow(app, "v1")
	to, _, next := s.readyAppNode("new")
	s.backendOn(to)

	wantApp := func(assigned string, pending any) {
		t.Helper()
		got := s.get("/api/v1/apps/"+app, withToken(adminToken))
		if field(t, got, "node_id") != assigned || field(t, got, "pending_node_id") != pending || field(t, got, "serving_node_id") != nil {
			t.Fatalf("GET App = %d %q, want assigned and serving on %s and pending %v", got.status, got.body, assigned, pending)
		}
	}
	got := s.moveNode(app, to)
	if got.status != http.StatusAccepted {
		t.Fatalf("move the live App = %d %q, want 202", got.status, got.body)
	}
	wantApp(from, to)
	list := s.get("/api/v1/apps", withToken(adminToken))
	var entries []map[string]any
	if err := json.Unmarshal([]byte(list.body), &entries); err != nil || len(entries) != 1 ||
		entries[0]["node_id"] != from || entries[0]["pending_node_id"] != to {
		t.Errorf("Apps list while moving = %q, want assigned %s and pending %s", list.body, from, to)
	}
	if got := s.removeNode(from); got.status != http.StatusConflict || !strings.Contains(got.body, "web") {
		t.Errorf("remove serving and assigned Node = %d %q, want 409 naming web", got.status, got.body)
	}
	if got := s.removeNode(to); got.status != http.StatusConflict || !strings.Contains(got.body, "pending destination") {
		t.Errorf("remove pending destination = %d %q, want 409 about the pending move", got.status, got.body)
	}
	old.waitServes("web.example.test", http.StatusOK)
	if got := next.request("web.example.test"); got.status != http.StatusNotFound {
		t.Errorf("target before go-live = %d, want 404", got.status)
	}
	s.runQueued()
	wantApp(to, nil)
	next.waitServes("web.example.test", http.StatusOK)
	history := s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken))
	var deployments []domain.Deployment
	if err := json.Unmarshal([]byte(history.body), &deployments); err != nil || len(deployments) != 2 {
		t.Fatalf("Deployments after move = %q, want original and moved revision", history.body)
	}
	if new, old := deployments[0], deployments[1]; old.ID != live || new.Status != domain.DeploymentLive || new.NodeID != to || new.Ref != old.Commit {
		t.Errorf("Deployments after move = %+v, want the live revision on %s", deployments, to)
	}
	if got := s.removeNode(from); got.status != http.StatusNoContent {
		t.Errorf("remove the old Node after cutover = %d %q, want 204", got.status, got.body)
	}
}

func TestAStoppedAppMoveKeepsItStoppedAndStartResumesTheMovedRevision(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	old := s.deployNow(app, "v1")
	s.appAction(app, "stop")
	to, _, _ := s.readyAppNode("new")
	if got := s.moveNode(app, to); got.status != http.StatusAccepted {
		t.Fatalf("move a stopped App = %d %q, want 202", got.status, got.body)
	}
	s.runQueued()
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "state") != "stopped" || field(t, got, "node_id") != to {
		t.Fatalf("App after move = %q, want stopped on the destination", got.body)
	}
	current, err := s.store.LiveDeployment(t.Context(), app)
	if err != nil {
		t.Fatal(err)
	}
	original, err := s.store.GetDeployment(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	if current.Ref != original.Commit || current.NodeID != to {
		t.Fatalf("live Deployment after move = %+v, want the original revision on %s", current, to)
	}
	runtime := s.appNode(to)
	if running, err := runtime.Running(t.Context(), current.ContainerID); err != nil || running {
		t.Fatalf("destination running = %v (%v), want a stopped container ready for Start", running, err)
	}
	if got := s.appAction(app, "start"); field(t, got, "state") != "running" {
		t.Fatalf("Start = %q, want running", got.body)
	}
	if running, err := runtime.Running(t.Context(), current.ContainerID); err != nil || !running || s.deploymentCount(app) != 2 {
		t.Fatalf("destination running = %v (%v), want Start to resume the same Deployment", running, err)
	}
}

func TestALegacyAssignmentDoesNotRestartOrStrandItsServingDeployment(t *testing.T) {
	s := newSeam(t)
	from, _, old := s.readyAppNode("old")
	s.appNodeID = from
	s.backendOn(from)
	app := s.createApp("web")
	live := s.deployNow(app, "")
	to, _, next := s.readyAppNode("new")

	// An Upgrade can inherit an assignment that already differs from the live Node.
	if err := s.store.SetAppNode(t.Context(), app, to); err != nil {
		t.Fatal(err)
	}
	s.restart()
	old.reconnect()
	next.reconnect()
	old.waitServes("web.example.test", http.StatusOK)
	if got := next.request("web.example.test"); got.status != http.StatusNotFound {
		t.Errorf("assigned Node's proxy = %d, want 404: it isn't Serving", got.status)
	}
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "node_id") != to || field(t, got, "serving_node_id") != from {
		t.Errorf("GET App after restart = %q, want assigned to %s and Serving on %s", got.body, to, from)
	}
	got = s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken))
	var history []domain.Deployment
	if err := json.Unmarshal([]byte(got.body), &history); err != nil || len(history) != 1 ||
		history[0].ID != live || history[0].Status != domain.DeploymentLive {
		t.Errorf("Deployments after restart = %q, want only the original live Deployment", got.body)
	}
	if got := s.removeNode(from); got.status != http.StatusConflict || !strings.Contains(got.body, "web") {
		t.Errorf("remove live-only Node = %d %q, want 409 naming web", got.status, got.body)
	}
}

func TestAnUnsuccessfulAppNodeMoveClearsItsTargetAndKeepsLiveOperationsAtHome(t *testing.T) {
	for _, outcome := range []string{"failed", "cancelled-queued", "cancelled-building"} {
		t.Run(outcome, func(t *testing.T) {
			s := newSeam(t)
			app := s.createApp("web")
			live := s.deployNow(app, "v1")
			target, _, next := s.readyAppNode("target")
			s.backendOn(target)
			if got := s.moveNode(app, target); got.status != http.StatusAccepted {
				t.Fatalf("move = %d %q, want 202", got.status, got.body)
			}
			read := func() response { return s.get("/api/v1/apps/"+app, withToken(adminToken)) }
			active := field(t, read(), "deployment_summary").(map[string]any)["active"].([]any)
			move := active[0].(map[string]any)["id"].(string)
			var done <-chan struct{}
			var hold *heldBuilds
			switch outcome {
			case "failed":
				s.builder.fail("cannot build")
				s.runQueued()
			case "cancelled-building":
				hold = s.builder.hold()
				defer hold.finish()
				done = s.runQueuedInBackground()
				hold.started(t)
				fallthrough
			case "cancelled-queued":
				if got := s.cancelDeployment(app, move); got.status != http.StatusOK || field(t, got, "status") != "cancelled" {
					t.Fatalf("cancel = %d %q, want 200 cancelled", got.status, got.body)
				}
			}
			if done != nil {
				<-done
				hold.finish()
			}
			got := read()
			summary := field(t, got, "deployment_summary").(map[string]any)
			if field(t, got, "node_id") != domain.FirstNodeID || field(t, got, "pending_node_id") != nil ||
				summary["live"].(map[string]any)["id"] != live || len(summary["active"].([]any)) != 0 {
				t.Fatalf("GET App after %s move = %q, want original assignment and live revision with no pending move", outcome, got.body)
			}
			if got := next.request("web.example.test"); got.status != http.StatusNotFound {
				t.Errorf("destination after %s move = %d, want 404", outcome, got.status)
			}
			if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/restart", "", withToken(adminToken)); got.status != http.StatusOK {
				t.Errorf("restart after %s move = %d %q, want 200", outcome, got.status, got.body)
			}
			if got := s.removeNode(target); got.status != http.StatusNoContent {
				t.Errorf("remove the former destination = %d %q, want 204", got.status, got.body)
			}
			s.builder.fail("")
			newDep := s.deployNow(app, "v2")
			if got := s.get("/api/v1/apps/"+app+"/deployments/"+newDep, withToken(adminToken)); field(t, got, "node_id") != domain.FirstNodeID ||
				field(t, got, "status") != "live" {
				t.Errorf("deploy after %s move = %q, want live on the original Node", outcome, got.body)
			}
		})
	}
}

func TestAppNodeMovesRejectVolumesAndConflictingChanges(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	withVolume := s.createApp("volume")
	s.mustAddVolume(withVolume, "/data")
	live := s.deployNow(app, "v1")
	target, _, _ := s.readyAppNode("destination")
	build, _ := s.addBuildNode()
	offline, _ := s.addAppNode()
	for _, node := range []string{"", "unknown", build, offline, domain.FirstNodeID} {
		if got := s.moveNode(app, node); got.status != http.StatusBadRequest || field(t, got, "field") != "node_id" {
			t.Errorf("move to %q = %d %q, want 400 about node_id", node, got.status, got.body)
		}
	}
	if got := s.moveNode(withVolume, target); got.status != http.StatusConflict || !strings.Contains(got.body, "Volumes") {
		t.Errorf("move with a Volume = %d %q, want a 409 about Volumes", got.status, got.body)
	}
	inFlight := s.deploy(app, "v2")
	if got := s.moveNode(app, target); got.status != http.StatusConflict {
		t.Errorf("move while an ordinary Deployment is queued = %d %q, want 409", got.status, got.body)
	}
	if got := s.cancelDeployment(app, inFlight); got.status != http.StatusOK {
		t.Fatalf("cancel ordinary Deployment = %d %q", got.status, got.body)
	}
	project := s.createProject("Other")
	if got := s.moveNode(app, target); got.status != http.StatusAccepted {
		t.Fatalf("queue move = %d %q, want 202", got.status, got.body)
	}
	base := "/api/v1/apps/" + app
	for _, action := range []struct{ path, body string }{
		{"/move", fmt.Sprintf(`{"node_id":%q}`, target)},
		{"/deployments", ""},
		{"/deployments/" + live + "/redeploy", ""},
		{"/volumes", `{"path":"/data"}`},
	} {
		if got := s.do(http.MethodPost, base+action.path, action.body, withToken(adminToken)); got.status != http.StatusConflict {
			t.Errorf("POST %s while moving = %d %q, want 409", action.path, got.status, got.body)
		}
	}
	if got := s.editApp(app, "web", project, "web"); got.status != http.StatusConflict {
		t.Errorf("change Project while moving = %d %q, want 409", got.status, got.body)
	}
	if got := s.do(http.MethodPost, base+"/restart", "", withToken(adminToken)); got.status != http.StatusOK {
		t.Errorf("restart while moving = %d %q, want 200 on the live Node", got.status, got.body)
	}
}

// queueLegacyNodeMove sets up the assignment left by the former Project-based
// move, so existing Serving regressions can exercise the next go-live.
func (s *seam) queueLegacyNodeMove(appID, node string) {
	s.t.Helper()
	if err := s.store.SetAppNode(s.t.Context(), appID, node); err != nil {
		s.t.Fatal(err)
	}
	s.deploy(appID, "")
}

func TestMovingAnAppReconnectsItsLiveContainerToTheTargetProjectsNetwork(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	ctrs := s.runtime.containersOf(app)
	target := s.createProject("Elsewhere")

	got := s.editApp(app, "web", target, "web")
	if got.status != http.StatusOK || field(t, got, "project_id") != target {
		t.Fatalf("PUT the App with another project_id = %d %q, want 200 in %s", got.status, got.body, target)
	}

	network := "pantalan-" + target
	if labels := s.runtime.networkList()[network]; !maps.Equal(labels, map[string]string{"pantalan.project": target}) {
		t.Errorf("networks after the move = %v, want %s made, labelled with the Project", s.runtime.networkList(), network)
	}
	if after := s.runtime.containersOf(app); !slices.Equal(after, ctrs) {
		t.Fatalf("containers after the move = %v, want the same %v: no restart", after, ctrs)
	}
	if net, alias := s.runtime.networkOf(ctrs[0]); net != network || alias != "web" {
		t.Errorf("the live container is on %q as %q, want %s as web", net, alias, network)
	}
}

func TestRenamingAnAppReconnectsItsLiveContainerUnderItsNewInternalName(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	ctrs := s.runtime.containersOf(app)

	if got := s.editApp(app, "web", s.project(), "Web Two"); got.status != http.StatusOK || field(t, got, "internal_name") != "web-two" {
		t.Fatalf("PUT the App named Web Two = %d %q, want 200 with internal_name web-two", got.status, got.body)
	}
	if after := s.runtime.containersOf(app); !slices.Equal(after, ctrs) {
		t.Fatalf("containers after the rename = %v, want the same %v: no restart", after, ctrs)
	}
	if net, alias := s.runtime.networkOf(ctrs[0]); net != "pantalan-"+s.project() || alias != "web-two" {
		t.Errorf("the live container is on %q as %q, want its Project's network as web-two", net, alias)
	}
}

func TestMovingAnAppToAProjectThatDoesNotExistIsRefusedBeforeDockerIsTouched(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()

	if got := s.editApp(app, "web", "nope", "web"); got.status != http.StatusBadRequest || !strings.Contains(got.body, "no Project has ID nope") {
		t.Fatalf("PUT the App with an unknown project_id = %d %q, want 400 naming it", got.status, got.body)
	}
	if _, made := s.runtime.networkList()["pantalan-nope"]; made {
		t.Errorf("networks after the refused move = %v, want no network for the unknown Project", s.runtime.networkList())
	}
}

func TestMovingAnAppWithNothingLiveCreatesTheTargetProjectsNetwork(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	target := s.createProject("Elsewhere")

	if got := s.editApp(app, "web", target, "web"); got.status != http.StatusOK {
		t.Fatalf("PUT the App with another project_id = %d %q, want 200", got.status, got.body)
	}
	if got := s.runtime.networkList(); len(got) != 1 || got["pantalan-"+target] == nil {
		t.Errorf("networks after the move = %v, want the target Project's", got)
	}
}

func TestAMoveDockerRefusesSavesNothing(t *testing.T) {
	for _, tc := range []struct {
		desc   string
		refuse func(s *seam, target string)
	}{
		{"connecting the container", func(s *seam, target string) {
			s.runtime.refuseConnect("pantalan-"+target, errors.New("endpoint with name web already exists"))
		}},
		{"creating the network", func(s *seam, _ string) {
			s.runtime.failNetworks(errors.New("Docker has no room for another network on this Node."))
		}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			s := newSeam(t)
			app := s.createApp("web")
			s.deploy(app, "")
			s.runQueued()
			ctr := s.runtime.containersOf(app)[0]
			target := s.createProject("Elsewhere")
			tc.refuse(s, target)

			got := s.editApp(app, "web", target, "Web Two")
			if got.status != http.StatusConflict || field(t, got, "field") != "project_id" {
				t.Fatalf("PUT a move Docker refuses = %d %q, want 409 about project_id", got.status, got.body)
			}
			if read := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, read, "project_id") != s.project() || field(t, read, "name") != "web" {
				t.Errorf("the App after the refusal = %s, want its Project and name as before", read.body)
			}
			if net, alias := s.runtime.networkOf(ctr); net != "pantalan-"+s.project() || alias != "web" {
				t.Errorf("the live container after the refusal is on %q as %q, want its old network as web", net, alias)
			}
		})
	}
}

func TestAProjectMoveWithAnInternalNameClashKeepsOriginalMembershipAndAccess(t *testing.T) {
	for _, kind := range []string{"App", "Database"} {
		t.Run(kind, func(t *testing.T) {
			s := newSeam(t)
			home := s.project()
			app := s.createApp("web")
			s.deployNow(app, "")
			ctr := s.runtime.containersOf(app)[0]
			node, _, _ := s.readyAppNode("node-b")
			s.onNode(node)
			target := s.project()
			if kind == "App" {
				s.createPrivateApp("Web")
			} else {
				s.createDatabase("web")
			}

			got := s.editApp(app, "web", target, "web")
			if got.status != http.StatusConflict || field(t, got, "field") != "name" ||
				!strings.Contains(got.body, "Internal name web") {
				t.Fatalf("PUT a move with a %s name clash = %d %q, want 409 naming the clash", kind, got.status, got.body)
			}
			read := s.get("/api/v1/apps/"+app, withToken(adminToken))
			if field(t, read, "project_id") != home || field(t, read, "node_id") != domain.FirstNodeID {
				t.Errorf("the App after refusal = %s, want its original Project and Node", read.body)
			}
			if net, alias := s.runtime.networkOf(ctr); net != "pantalan-"+home || alias != "web" {
				t.Errorf("the live container is on %q as %q, want its original private network as web", net, alias)
			}
		})
	}
}

func TestAMoveOrRenameWhileADeploymentIsInFlightIsAConflictThatChangesNothing(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("busy")
	s.deploy(app, "v1")
	s.runQueued()
	ctr := s.runtime.containersOf(app)[0]
	target := s.createProject("Elsewhere")
	s.deploy(app, "v2")
	held := s.builder.hold()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runQueued()
	}()
	held.started(t)

	for _, tc := range []struct{ desc, project, name string }{
		{"move", target, "busy"},
		{"rename", s.project(), "idle"},
	} {
		got := s.editApp(app, "busy", tc.project, tc.name)
		if got.status != http.StatusConflict || !strings.Contains(field(t, got, "error").(string), "wait for the Deployment to finish") {
			t.Errorf("PUT a %s while a Deployment is building = %d %q, want 409 saying to wait for the Deployment to finish", tc.desc, got.status, got.body)
		}
	}
	if net, alias := s.runtime.networkOf(ctr); net != "pantalan-"+s.project() || alias != "busy" {
		t.Errorf("the live container after the refusals is on %q as %q, want where it was", net, alias)
	}
	// A rename that keeps the Internal name moves nothing, so it may go on.
	if got := s.editApp(app, "busy", s.project(), "Busy"); got.status != http.StatusOK {
		t.Errorf("PUT a rename keeping the Internal name = %d %q, want 200", got.status, got.body)
	}

	held.finish()
	<-done
	if got := s.editApp(app, "busy", target, "busy"); got.status != http.StatusOK {
		t.Errorf("PUT the move once the Deployment finished = %d %q, want 200", got.status, got.body)
	}
}
