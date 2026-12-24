package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
)

func TestTemplateSetupUsesReviewedAppNodes(t *testing.T) {
	for _, tc := range []struct {
		name, slug, appInput, databaseInput string
		catalog                             []byte
	}{
		{"shared", "shared-workbench", "shared-node", "shared-node", sharedPlacementCatalog},
		{"independent", "workbench", "app-node", "db-node", []byte(wrapCatalogEntries(databaseTemplate()))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeam(t, func(c *seamConfig) {
				c.catalogReleases = catalogReleaseFunc(func(context.Context, string) (domain.CatalogSnapshot, error) {
					return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.3", SHA256: strings.Repeat("a", 64), Bytes: tc.catalog}, nil
				})
			})
			project, session := s.project(), withSession(s.signedIn())
			projectPath := "/api/v1/projects/" + project
			setups := projectPath + "/template-setups"
			attempt := setups + "/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			apps, databases := "/api/v1/apps?project_id="+project, "/api/v1/databases?project_id="+project
			projectBefore := s.get(projectPath, session)
			build, _ := s.addBuildNode()
			if got := s.do(http.MethodPost, catalogURL+"/refresh", "", session); got.status != http.StatusOK {
				t.Fatalf("accept Catalog = %d %s", got.status, got.body)
			}
			review := func(want ...string) httpapi.TemplateReview {
				t.Helper()
				got := s.do(http.MethodPost, projectPath+"/templates/"+tc.slug+"/review", "", session, s.dashboardOrigin())
				r := decode[httpapi.TemplateReview](t, got)
				ids := make([]string, 0, len(r.AppNodes))
				for _, node := range r.AppNodes {
					ids = append(ids, node.ID)
				}
				if got.status != http.StatusOK || r.SetupBlocker != "" || !slices.Equal(ids, want) {
					t.Fatalf("review with eligible App Nodes %v = %d %s", want, got.status, got.body)
				}
				return r
			}
			r := review(domain.FirstNodeID)
			confirm := func(appNode, dbNode string) response {
				t.Helper()
				inputs := map[string]string{tc.appInput: appNode, tc.databaseInput: dbNode}
				if tc.name == "shared" {
					inputs["queue-password"] = templateDBPassword
				} else {
					inputs["db-password"] = templateDBPassword
					inputs["sql-url"] = "postgresql://workbench:" + templateDBPassword + "@workbench-db:5432/workbench"
				}
				body, err := json.Marshal(httpapi.ConfirmTemplateSetupRequest{Identity: r.Identity, Inputs: inputs})
				if err != nil {
					t.Fatal(err)
				}
				return s.do(http.MethodPut, attempt, string(body), session, s.dashboardOrigin())
			}
			rejected := func(got response, input string) {
				t.Helper()
				if got.status != http.StatusBadRequest || field(t, got, "field") != "inputs."+input {
					t.Fatalf("invalid placement for %s = %d %s", input, got.status, got.body)
				}
				for _, path := range []string{setups, apps, databases} {
					if got := s.get(path, session); got.status != http.StatusOK || got.body != "[]\n" {
						t.Fatalf("rejected placement wrote %s: %d %s", path, got.status, got.body)
					}
				}
			}
			forged := confirm(domain.FirstNodeID, build)
			rejected(forged, tc.databaseInput)
			if !strings.Contains(forged.body, "Build Node") {
				t.Fatalf("forged Database placement was not rejected by Node role: %s", forged.body)
			}
			if tc.appInput != tc.databaseInput {
				forged = confirm(build, domain.FirstNodeID)
				rejected(forged, tc.appInput)
				if !strings.Contains(forged.body, "Build Node") {
					t.Fatalf("forged App placement was not rejected by Node role: %s", forged.body)
				}
			}
			if err := s.store.SetNodeState(t.Context(), domain.FirstNodeID, domain.NodeSettingUp); err != nil {
				t.Fatal(err)
			}
			r = review()
			rejected(confirm("", ""), tc.databaseInput)
			rejected(confirm(domain.FirstNodeID, domain.FirstNodeID), tc.databaseInput)
			if err := s.store.SetNodeState(t.Context(), domain.FirstNodeID, domain.NodeReady); err != nil {
				t.Fatal(err)
			}
			remote, _, agent := s.readyAppNode("Remote App Node")
			r = review(domain.FirstNodeID, remote)
			appNode := domain.FirstNodeID
			if tc.name == "shared" {
				appNode = remote
			}
			admitted, release := s.holdSetupAdmission()
			if got := confirm(appNode, remote); got.status != http.StatusAccepted {
				t.Fatalf("confirm reviewed placements = %d %s", got.status, got.body)
			}
			awaitSetupAdmission(t, admitted)
			before := decode[domain.TemplateSetup](t, s.get(attempt, session))
			s.cancel()
			release()
			s.stop()
			s.scheduler.take()
			s.restartWithReopenedStore()
			agent.reconnect()
			s.nodeInList(remote, `{"can_place_app":true}`)
			complete := s.waitForSetup(attempt, session, "complete")
			after := decode[domain.TemplateSetup](t, complete)
			if len(before.Apps) != 2 || len(after.Apps) != 2 || len(before.Databases) != 1 || len(after.Databases) != 1 {
				t.Fatalf("wrong workloads before or after recovery: %+v → %+v", before, after)
			}
			if got := confirm(domain.FirstNodeID, domain.FirstNodeID); got.status != http.StatusAccepted || got.body != complete.body {
				t.Fatalf("repeated confirm changed placements: %d %s", got.status, got.body)
			}
			s.runQueued()
			localRuntime, remoteRuntime := s.runtime, s.appNode(remote)
			appRuntime, otherRuntime := localRuntime, remoteRuntime
			if appNode == remote {
				appRuntime, otherRuntime = remoteRuntime, localRuntime
			}
			for i, app := range after.Apps {
				path := "/api/v1/apps/" + app.ID
				stored := decode[httpapi.App](t, s.get(path, session))
				if app.ID == "" || app.ID != before.Apps[i].ID || app.NodeID != appNode || stored.NodeID != appNode || stored.ProjectID != project {
					t.Fatalf("App placement changed during recovery: %+v → %+v; stored on %s", before.Apps[i], app, stored.NodeID)
				}
				assertSetupList(t, s.get(path+"/deployments", session), app.DeploymentID, "live", appNode)
				if there, elsewhere := appRuntime.containersOf(app.ID), otherRuntime.containersOf(app.ID); len(there) != 1 || len(elsewhere) != 0 {
					t.Fatalf("App %s containers on selected Node %v, on other Node %v", app.Name, there, elsewhere)
				}
			}
			db := after.Databases[0]
			stored := decode[domain.Database](t, s.get("/api/v1/databases/"+db.ID, session))
			if db.ID == "" || db != before.Databases[0] || db.NodeID != remote || stored.NodeID != remote || stored.ProjectID != project || stored.State != domain.DatabaseRunning {
				t.Fatalf("Database placement changed during recovery: %+v → %+v; stored on %s (%s)", before.Databases[0], db, stored.NodeID, stored.State)
			}
			_, remoteDB := remoteRuntime.databaseContainer(db.ID)
			_, localDB := localRuntime.databaseContainer(db.ID)
			if !remoteDB || localDB {
				t.Fatalf("Database container on selected Node: %v; on first Node: %v", remoteDB, localDB)
			}
			if got := s.get(projectPath, session); got.status != http.StatusOK || got.body != projectBefore.body || strings.Contains(got.body, `"node_id"`) {
				t.Fatalf("Setup assigned a Project placement default: %s → %s", projectBefore.body, got.body)
			}
		})
	}
}
