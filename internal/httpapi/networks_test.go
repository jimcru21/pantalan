package httpapi_test

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// Apps in a Project reach each other by Internal name over the Project's
// Docker network (ADR 0004). These tests read the network calls off the
// runtime fake.

func TestAnAppsInternalNameComesFromItsNameAndIsReadOnly(t *testing.T) {
	s := newSeam(t)
	body := fmt.Sprintf(`{"project_id":%q,"name":"  My  API! v2 ","repo_url":"https://example.test/acme/api.git","port":8080}`, s.project())
	created := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if created.status != http.StatusCreated || field(t, created, "internal_name") != "my-api-v2" {
		t.Fatalf("POST an App named \"  My  API! v2 \" = %d %q, want 201 with internal_name my-api-v2", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	if apps := s.listApps(withToken(adminToken)); len(apps) != 1 || apps[0].InternalName != "my-api-v2" {
		t.Errorf("GET /api/v1/apps = %+v, want the App with internal_name my-api-v2", apps)
	}

	settable := fmt.Sprintf(`{"project_id":%q,"name":"api","internal_name":"other","repo_url":"https://example.test/acme/api.git","port":8080}`, s.project())
	if got := s.do(http.MethodPut, "/api/v1/apps/"+id, settable, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("PUT with an internal_name = %d %q, want 400", got.status, got.body)
	}
}

func TestANameThatGivesNoUsableInternalNameIsRefused(t *testing.T) {
	s := newSeam(t)
	id := s.createApp("web")
	longest := strings.Repeat("a", 63)
	for _, tc := range []struct{ desc, name string }{
		{"no letter or digit", "!!! ---"},
		{"64 characters", strings.Repeat("a", 64)},
		{"64 characters once lowercased and joined", strings.Repeat("ab ", 21) + "a"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			settings := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/x.git","port":8080}`, s.project(), tc.name)
			for _, req := range []struct{ method, path string }{{http.MethodPost, "/api/v1/apps"}, {http.MethodPut, "/api/v1/apps/" + id}} {
				if got := s.do(req.method, req.path, settings, withToken(adminToken)); got.status != http.StatusBadRequest || field(t, got, "field") != "name" {
					t.Errorf("%s %s named %q = %d %q, want 400 about name", req.method, req.path, tc.name, got.status, got.body)
				}
			}
		})
	}
	if got := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/x.git","port":8080}`, s.project(), longest), withToken(adminToken)); got.status != http.StatusCreated {
		t.Errorf("POST an App whose Internal name has 63 characters = %d %q, want 201", got.status, got.body)
	}
}

func TestAnInternalNameClashWithinAProjectIsAConflict(t *testing.T) {
	s := newSeam(t)
	s.createApp("my-api")
	other := s.createApp("web")
	elsewhere := s.createProject("Elsewhere")
	appBody := func(project, name string) string {
		return fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/x.git","port":8080}`, project, name)
	}

	for _, tc := range []struct{ desc, method, path, body string }{
		{"create", http.MethodPost, "/api/v1/apps", appBody(s.project(), "My API")},
		{"rename", http.MethodPut, "/api/v1/apps/" + other, appBody(s.project(), "MY_API")},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			got := s.do(tc.method, tc.path, tc.body, withToken(adminToken))
			if got.status != http.StatusConflict || field(t, got, "field") != "name" || !strings.Contains(got.body, "my-api") {
				t.Errorf("%s %s = %d %q, want 409 about name naming my-api", tc.method, tc.path, got.status, got.body)
			}
		})
	}
	moved := s.do(http.MethodPost, "/api/v1/apps", appBody(elsewhere, "My API"), withToken(adminToken))
	if moved.status != http.StatusCreated {
		t.Fatalf("POST the same Internal name in another Project = %d %q, want 201", moved.status, moved.body)
	}
	got := s.do(http.MethodPut, "/api/v1/apps/"+field(t, moved, "id").(string), appBody(s.project(), "My API"), withToken(adminToken))
	if got.status != http.StatusConflict || field(t, got, "field") != "name" || !strings.Contains(got.body, "my-api") {
		t.Errorf("PUT a move into a Project with the same Internal name = %d %q, want 409 about name naming my-api", got.status, got.body)
	}
}

func TestAContainerStartsOnItsProjectsNetworkUnderItsInternalName(t *testing.T) {
	s := newSeam(t)
	project := s.project()
	app := s.createApp("Web_App")
	if got := s.runtime.networkList(); len(got) != 0 {
		t.Fatalf("networks before any Deployment = %v, want none: they're made when first needed", got)
	}

	dep := s.deploy(app, "")
	s.runQueued()

	network := "pantalan-" + project
	if got, want := s.runtime.networkList(), map[string]map[string]string{network: {"pantalan.project": project}}; !maps.EqualFunc(got, want, maps.Equal) {
		t.Errorf("networks after the Deployment = %v, want %v", got, want)
	}
	ctrs := s.runtime.containersOf(app)
	if len(ctrs) != 1 {
		t.Fatalf("App's containers = %v, want one", ctrs)
	}
	if net, alias := s.runtime.networkOf(ctrs[0]); net != network || alias != "web-app" {
		t.Errorf("container joined %q as %q, want %s as web-app", net, alias, network)
	}
	d := decodeDeployment(t, "GET the Deployment", s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken)), http.StatusOK)
	if routes := s.router.table(); d.Status != string(domain.DeploymentLive) || !strings.HasPrefix(routes["web_app.example.test"], "127.0.0.1:") {
		t.Errorf("Deployment %s with routes %v, want live and routed through its published loopback port", d.Status, routes)
	}

	// A second Deployment finds the network already there.
	s.deploy(app, "")
	s.runQueued()
	if got := s.runtime.networkList(); len(got) != 1 {
		t.Errorf("networks after a second Deployment = %v, want still the one", got)
	}
}

func TestADeploymentFailsWithDockersErrorWhenItCantCreateTheNetwork(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.runtime.failNetworks(errors.New("Docker has no room for another network on this Node. Error response from daemon: no pool"))

	dep := s.deploy(app, "")
	s.runQueued()

	d := decodeDeployment(t, "GET the Deployment", s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken)), http.StatusOK)
	if d.Status != string(domain.DeploymentFailed) || d.Error != "Docker has no room for another network on this Node. Error response from daemon: no pool" {
		t.Errorf("Deployment = %s %q, want failed with the runtime's error as it is", d.Status, d.Error)
	}
	if got := s.runtime.containersOf(app); len(got) != 0 {
		t.Errorf("containers = %v, want none started", got)
	}
}

func TestDeletingAProjectRemovesItsNetworkFirst(t *testing.T) {
	s := newSeam(t)
	project := s.project()
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()
	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q", got.status, got.body)
	}

	t.Run("Docker refusing fails the deletion with its error", func(t *testing.T) {
		s.runtime.refuseNetworkRemoval(errors.New("network pantalan-x has active endpoints"))
		got := s.do(http.MethodDelete, "/api/v1/projects/"+project, "", withToken(adminToken))
		if got.status != http.StatusConflict || !strings.Contains(field(t, got, "error").(string), "network pantalan-x has active endpoints") {
			t.Errorf("DELETE the Project = %d %q, want 409 with Docker's error", got.status, got.body)
		}
		if got := s.get("/api/v1/projects/"+project, withToken(adminToken)); got.status != http.StatusOK {
			t.Errorf("Project after the refused deletion = %d %q, want it kept", got.status, got.body)
		}
		s.runtime.refuseNetworkRemoval(nil)
	})
	t.Run("the network goes with the Project", func(t *testing.T) {
		if got := s.do(http.MethodDelete, "/api/v1/projects/"+project, "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Fatalf("DELETE the Project = %d %q, want 204", got.status, got.body)
		}
		if got := s.runtime.networkList(); len(got) != 0 {
			t.Errorf("networks after the deletion = %v, want none", got)
		}
	})
	t.Run("a Project that never had a network is deleted", func(t *testing.T) {
		empty := s.createProject("Empty")
		if got := s.do(http.MethodDelete, "/api/v1/projects/"+empty, "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Errorf("DELETE a Project with no network = %d %q, want 204", got.status, got.body)
		}
	})
}

func TestDeletingAnEmptyProjectCleansOnlyItsNetworksAcrossAppNodes(t *testing.T) {
	s := newSeam(t)
	remote, _, _ := s.readyAppNode("node-b")
	obsolete := s.project()
	other := s.createProject("Active")
	for _, node := range []string{domain.FirstNodeID, remote} {
		s.appNodeID = node
		s.projectID = obsolete
		disposable := s.createApp("unused-" + node)
		s.deployNow(disposable, "")
		s.projectID = other
		s.deployNow(s.createApp("live-"+node), "")
		if got := s.do(http.MethodDelete, "/api/v1/apps/"+disposable, "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Fatalf("DELETE App on %s = %d %q, want 204", node, got.status, got.body)
		}
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+obsolete, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE empty Project = %d %q, want 204", got.status, got.body)
	}
	for node, rt := range map[string]*fakeRuntime{domain.FirstNodeID: s.runtime, remote: s.appNode(remote)} {
		networks := rt.networkList()
		_, removed := networks["pantalan-"+obsolete]
		_, kept := networks["pantalan-"+other]
		if removed || !kept {
			t.Errorf("networks on %s after deletion = %v, want only the active Project's network", node, networks)
		}
	}
}

func TestAProjectWithAppsKeepsItsNetwork(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deploy(app, "")
	s.runQueued()

	if got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("DELETE a Project with an App = %d %q, want 409", got.status, got.body)
	}
	if got := s.runtime.networkList(); len(got) != 1 {
		t.Errorf("networks after the refused deletion = %v, want the Project's kept", got)
	}
}
