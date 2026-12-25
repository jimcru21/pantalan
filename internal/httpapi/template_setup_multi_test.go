package httpapi_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func multiAppTemplate(secondNode string) string {
	entry := strings.Replace(catalogEntry, `"mountPath":"/data"}]}]`, `"mountPath":"/data"}]},{"name":"worker","image":"example/worker:1.0.0","node":"`+secondNode+`","volumes":[{"name":"jobs","mountPath":"/jobs"}]}]`, 1)
	if secondNode != "app-node" {
		entry = strings.Replace(entry, `"type":"app-node","required":true}]`, `"type":"app-node","required":true},{"name":"`+secondNode+`","type":"app-node","required":true}]`, 1)
	}
	return entry
}

func TestMultiAppTemplateSetupQueuesIndependentlyAndRecoversPartialAdmission(t *testing.T) {
	t.Run("before saving the second Deployment", func(t *testing.T) { testPartialSetupAdmission(t, false) })
	t.Run("after saving the second Deployment", func(t *testing.T) { testPartialSetupAdmission(t, true) })
}

func testPartialSetupAdmission(t *testing.T, saveSecond bool) {
	s := setupSeam(t, multiAppTemplate("app-node"))
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	body := setupConfirmation(t, review, "", domain.FirstNodeID)
	db, err := sql.Open("sqlite", filepath.Join(s.storeDir, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The second Deployment's checkpoint also completes this Setup.
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER interrupt_admission_checkpoint BEFORE UPDATE ON template_setups
		WHEN NEW.status = 'complete' BEGIN SELECT RAISE(ABORT, 'interrupted admission checkpoint'); END`); err != nil {
		t.Fatal(err)
	}
	firstAdmitted, releaseFirst := s.holdSetupAdmission()
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
		t.Fatalf("confirm multi-App Setup = %d %s", got.status, got.body)
	}
	awaitSetupAdmission(t, firstAdmitted)
	before := setupAppProgress(t, s.get(path, session), 2)
	for _, app := range before {
		if app.ID == "" || len(app.Volumes) != 1 || app.Volumes[0].ID == "" || app.NodeID != domain.FirstNodeID || app.DeploymentID != "" {
			t.Fatalf("resource missing at first admission: %+v", app)
		}
		assertSetupList(t, s.get("/api/v1/apps/"+app.ID+"/volumes", session), app.Volumes[0].ID)
	}
	secondAdmitted, releaseSecond := s.holdSetupAdmission()
	releaseFirst()
	awaitSetupAdmission(t, secondAdmitted)
	pending := s.get(path, session)
	partial := setupAppProgress(t, pending, 2)
	if partial[0].DeploymentID == "" || partial[1].DeploymentID != "" {
		t.Fatalf("want only the first App's Deployment in Setup progress: %+v", partial)
	}
	queued := s.scheduler.take()
	if len(queued) != 2 || queued[0] != partial[0].DeploymentID {
		t.Fatalf("scheduler admissions = %v; first Deployment %s", queued, partial[0].DeploymentID)
	}
	if err := s.deployer.Run(t.Context(), queued[0]); err != nil {
		t.Fatal(err)
	}
	workerDeployments := "/api/v1/apps/" + partial[1].ID + "/deployments"
	if saveSecond {
		releaseSecond()
		s.waitForLog("interrupted admission checkpoint")
		assertSetupList(t, s.get(workerDeployments, session), queued[1], "queued")
	} else {
		s.cancel()
		releaseSecond()
	}
	s.stop()
	if !saveSecond {
		if got := s.get(workerDeployments, session); got.status != http.StatusOK || got.body != "[]\n" {
			t.Fatalf("interrupted admission saved a Deployment: %d %s", got.status, got.body)
		}
	}
	if got := s.get(path, session); got.body != pending.body {
		t.Fatalf("unsaved checkpoint changed Setup progress: %s → %s", pending.body, got.body)
	}
	if got := s.scheduler.take(); len(got) != 0 {
		t.Fatalf("checkpoint failure queued extra Deployments: %v", got)
	}
	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER interrupt_admission_checkpoint`); err != nil {
		t.Fatal(err)
	}
	s.setupReview(project, session) // Catalog refresh changes the Workbench Image and Volume path.
	s.restartWithReopenedStore()
	complete := s.waitForSetup(path, session, "complete")
	after := setupAppProgress(t, complete, 2)
	for i, app := range after {
		if app.ID != before[i].ID || !slices.Equal(app.Volumes, before[i].Volumes) || app.DeploymentID != queued[i] {
			t.Fatalf("restart changed resource identities: before %+v, after %+v", before[i], app)
		}
	}
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || got.body != complete.body {
		t.Fatalf("repeated confirmation = %d %s", got.status, got.body)
	}
	if got := s.scheduler.take(); !slices.Equal(got, queued[1:]) {
		t.Fatalf("restart queued %v, want %v exactly once (already saved: %t)", got, queued[1:], saveSecond)
	}
	good, bad := after[0], after[1]
	s.runtime.failPulls("worker registry unavailable")
	_ = s.deployer.Run(t.Context(), bad.DeploymentID)
	goodPath, badPath := "/api/v1/apps/"+good.ID, "/api/v1/apps/"+bad.ID
	assertSetupList(t, s.get(goodPath+"/deployments", session), good.DeploymentID, "live", "example/workbench:1.0.0")
	assertSetupList(t, s.get(badPath+"/deployments", session), bad.DeploymentID, "failed")
	for _, tc := range []struct{ id, want, other string }{
		{good.DeploymentID, "example/workbench:1.0.0", "worker registry unavailable"},
		{bad.DeploymentID, "worker registry unavailable", "example/workbench:1.0.0"},
	} {
		got := s.get("/api/v1/deployments/"+tc.id+"/logs", session)
		if got.status != http.StatusOK || !strings.Contains(got.body, tc.want) || strings.Contains(got.body, tc.other) {
			t.Fatalf("Deployment %s log = %d %s", tc.id, got.status, got.body)
		}
	}
	s.runtime.failPulls("")
	retry := s.do(http.MethodPost, badPath+"/deployments", `{}`, session)
	if retry.status != http.StatusAccepted || field(t, retry, "id") == bad.DeploymentID {
		t.Fatalf("ordinary Deployment retry = %d %s", retry.status, retry.body)
	}
	s.runQueued()
	if got := s.get(badPath+"/deployments/"+field(t, retry, "id").(string), session); got.status != http.StatusOK || field(t, got, "status") != "live" {
		t.Fatalf("retry Deployment = %d %s", got.status, got.body)
	}
	for _, app := range after {
		vol := app.Volumes[0]
		if mount := s.volumeAt(app.ID, vol.Path); mount != "pantalan-"+app.ID+"-volume-"+vol.ID {
			t.Fatalf("%s mounts %q at %s, want Setup Volume %s", app.Name, mount, vol.Path, vol.ID)
		}
	}
	if got := s.get(path, session); got.body != complete.body {
		t.Fatalf("ordinary Deployment outcomes changed Setup: %s → %s", complete.body, got.body)
	}
}

func TestMultiAppTemplateSetupRejectsLaterAppRaceBeforeWritingResources(t *testing.T) {
	s := setupSeam(t, multiAppTemplate("app-node"))
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	base := "/api/v1/projects/" + project + "/template-setups/"
	admitted, release := s.holdSetupAdmission()
	confirm := func(id string, names map[string]string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"identity": field(t, review, "identity"), "names": names, "inputs": map[string]string{"app-node": domain.FirstNodeID}})
		if err != nil {
			t.Fatal(err)
		}
		path := base + id
		if got := s.do(http.MethodPut, path, string(body), session); got.status != http.StatusAccepted {
			t.Fatalf("confirm = %d %s", got.status, got.body)
		}
		return path
	}
	confirm("6b920ad4-01de-4c52-90f2-2858a1b50c81", map[string]string{"workbench": "Hold the worker", "worker": "Another worker"})
	awaitSetupAdmission(t, admitted)
	path := confirm("6b920ad4-01de-4c52-90f2-2858a1b50c82", nil)
	rival := "/api/v1/apps/" + s.createPrivateApp("worker")
	before := s.get(rival, session)
	release()
	blocked := s.waitForSetup(path, session, "blocked")
	if !strings.Contains(blocked.body, "Internal name worker") {
		t.Fatalf("missing later-App conflict: %s", blocked.body)
	}
	for _, app := range setupAppProgress(t, blocked, 2) {
		if app.ID != "" {
			t.Fatalf("name conflict created an App: %s", blocked.body)
		}
	}
	var apps []struct{ Name string }
	got := s.get("/api/v1/apps", session)
	if err := json.Unmarshal([]byte(got.body), &apps); err != nil || len(apps) != 3 || slices.ContainsFunc(apps, func(a struct{ Name string }) bool { return a.Name == "workbench" }) {
		t.Fatalf("name conflict did not leave exactly the existing Apps: %s", got.body)
	}
	if after := s.get(rival, session); after.body != before.body {
		t.Fatalf("name conflict changed rival App: %s → %s", before.body, after.body)
	}
}

func TestMultiAppTemplateSetupUsesEachIndependentPlacement(t *testing.T) {
	entry := strings.NewReplacer(
		`"mountPath":"/data"}]`, `"mountPath":"/data"},{"name":"config","mountPath":"/config"}]`,
		`"worker-node","type":"app-node","required":true}]`, `"worker-node","type":"app-node","required":true},{"name":"workers","type":"integer","required":true,"default":3e0},{"name":"feature","type":"boolean","required":true,"default":false}]`,
		`"node":"app-node","volumes"`, `"node":"app-node","settings":[{"name":"MODE","source":"fixed","value":"primary"}],"volumes"`,
		`,"volumes":[{"name":"jobs","mountPath":"/jobs"}]`, `,"settings":[{"name":"MODE","source":"fixed","value":"worker"},{"name":"WORKERS","source":"input","input":"workers"},{"name":"FEATURE","source":"input","input":"feature"}]`,
	).Replace(multiAppTemplate("worker-node"))
	s := setupSeam(t, entry)
	remote, _, _ := s.readyAppNode("worker-node")
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	if strings.Contains(review.body, `"setup_blocker"`) || !strings.Contains(review.body, `"node":"worker-node"`) {
		t.Fatalf("review did not expose separate App placement: %s", review.body)
	}
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	inputs := map[string]string{"app-node": domain.FirstNodeID}
	confirm := func() response {
		body, err := json.Marshal(map[string]any{
			"identity": field(t, review, "identity"), "inputs": inputs,
			"extra_env": map[string][]domain.TemplateEnvEntry{
				"workbench": {{Name: "LOCAL_TAG", Value: "one"}},
				"worker":    {{Name: "LOCAL_TAG", Value: "two"}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodPut, path, string(body), session)
	}
	if got := confirm(); got.status != http.StatusBadRequest {
		t.Fatalf("missing placement = %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps", session); got.body != "[]\n" {
		t.Fatalf("invalid placement wrote Apps: %s", got.body)
	}
	inputs["worker-node"] = remote
	for name, invalid := range map[string]string{"workers": "1.5", "feature": "yes"} {
		inputs[name] = invalid
		if got := confirm(); got.status != http.StatusBadRequest || field(t, got, "field") != "inputs."+name {
			t.Fatalf("invalid %s = %d %s", name, got.status, got.body)
		}
		delete(inputs, name)
	}
	if got := confirm(); got.status != http.StatusAccepted {
		t.Fatalf("confirm distinct placement = %d %s", got.status, got.body)
	}
	apps := setupAppProgress(t, s.waitForSetup(path, session, "complete"), 2)
	if vols := apps[0].Volumes; len(vols) != 2 || vols[0].Path != "/data" || vols[1].Path != "/config" || vols[0].ID == "" || vols[1].ID == "" || len(apps[1].Volumes) != 0 {
		t.Fatalf("wrong Volume plan for stateful and stateless Apps: %+v", apps)
	}
	for i, tc := range []struct{ node, env string }{
		{domain.FirstNodeID, "LOCAL_TAG=one\nMODE=primary\n"},
		{remote, "FEATURE=false\nLOCAL_TAG=two\nMODE=worker\nWORKERS=3\n"},
	} {
		path := "/api/v1/apps/" + apps[i].ID
		if got := s.get(path, session); got.status != http.StatusOK || field(t, got, "node_id") != tc.node {
			t.Fatalf("App on incorrect Node, want %s: %d %s", tc.node, got.status, got.body)
		}
		if got := s.get(path+"/env", session); got.status != http.StatusOK || field(t, got, "env") != tc.env {
			t.Fatalf("App did not receive only its own settings: %d %s", got.status, got.body)
		}
	}
}

func TestMultiAppTemplateSetupDoesNotCrossBarrierWithMissingSiblingVolume(t *testing.T) {
	s := setupSeam(t, multiAppTemplate("app-node"))
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	s.scheduler.setFull(true)
	if got := s.do(http.MethodPut, path, setupConfirmation(t, review, "", domain.FirstNodeID), session); got.status != http.StatusAccepted {
		t.Fatalf("confirm = %d %s", got.status, got.body)
	}
	blocked := s.waitForSetup(path, session, "blocked")
	worker := setupAppProgress(t, blocked, 2)[1]
	volume := "/api/v1/apps/" + worker.ID + "/volumes/" + worker.Volumes[0].ID
	if got := s.do(http.MethodPatch, volume, `{"removed":true}`, session); got.status != http.StatusOK {
		t.Fatalf("remove sibling Volume = %d %s", got.status, got.body)
	}
	s.scheduler.setFull(false)
	if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	blocked = s.waitForSetup(path, session, "blocked")
	if !strings.Contains(blocked.body, "Volume at /jobs on worker is missing or changed") || len(s.scheduler.take()) != 0 {
		t.Fatalf("Setup did not stop at the missing sibling Volume: %s", blocked.body)
	}
	if got := s.do(http.MethodPatch, volume, `{"removed":false}`, session); got.status != http.StatusOK {
		t.Fatalf("restore sibling Volume = %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
		t.Fatalf("resume after restoring Volume = %d %s", got.status, got.body)
	}
	s.waitForSetup(path, session, "complete")
}

func awaitSetupAdmission(t *testing.T, admitted <-chan struct{}) {
	t.Helper()
	select {
	case <-admitted:
	case <-time.After(3 * time.Second):
		t.Fatal("the Setup did not try to queue its Deployment")
	}
}
