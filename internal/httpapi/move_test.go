package httpapi_test

import (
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

// queueLegacyNodeMove sets up the assignment left by the former Project-based
// move, so existing Serving regressions can exercise the next go-live.
func (s *seam) queueLegacyNodeMove(appID, node string) {
	s.t.Helper()
	app, err := s.store.GetApp(s.t.Context(), appID)
	if err != nil {
		s.t.Fatal(err)
	}
	app.NodeID = node
	if err := s.store.UpdateApp(s.t.Context(), app); err != nil {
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
			node, _, _ := s.readyAppNode("node-b")
			target := s.createProjectOn("Elsewhere", node)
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
