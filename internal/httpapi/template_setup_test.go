package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestTemplateSetupConfirmsReviewedAppAndVolumeOnce(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	body := setupConfirmation(t, review, "My Workbench", domain.FirstNodeID)
	if got := s.do(http.MethodPut, path, body); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated confirmation = %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPut, path, body, session, s.adminToolOrigin()); got.status != http.StatusForbidden {
		t.Fatalf("cross-origin confirmation = %d %s", got.status, got.body)
	}
	for range 2 {
		if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
			t.Fatalf("confirmation = %d %s", got.status, got.body)
		}
	}
	complete := s.waitForSetup(path, session, "complete")
	created := setupAppProgress(t, complete, 1)[0]
	appID, volumeID, deploymentID := created.ID, created.Volumes[0].ID, created.DeploymentID
	app := "/api/v1/apps/" + appID
	if got := s.get(app, session); got.status != http.StatusOK || field(t, got, "name") != "My Workbench" || field(t, got, "project_id") != project || field(t, got, "image") != "example/workbench:1.0.0" {
		t.Fatalf("created App = %d %s", got.status, got.body)
	}
	assertSetupList(t, s.get("/api/v1/apps", session), appID)
	assertSetupList(t, s.get(app+"/volumes", session), volumeID, "/data")
	assertSetupList(t, s.get(app+"/deployments", session), deploymentID, "queued")
	assertSetupList(t, s.get("/api/v1/projects/"+project+"/template-setups", session), "My Workbench", "complete")
	s.runtime.failPulls("registry unavailable")
	s.runQueued()
	assertSetupList(t, s.get(app+"/deployments", session), deploymentID, "failed")
	s.runtime.failPulls("")
	if got := s.do(http.MethodPost, app+"/deployments", `{}`, session); got.status != http.StatusAccepted {
		t.Fatalf("ordinary Deployment retry = %d %s", got.status, got.body)
	}
	s.runQueued()
	assertSetupList(t, s.get(app+"/volumes", session), volumeID, "/data")
	if mount := s.volumeAt(appID, "/data"); mount != "pantalan-"+appID+"-volume-"+volumeID {
		t.Fatalf("retry mounted %q, want the Setup's Volume %s", mount, volumeID)
	}
	if got := s.get(path, session); got.body != complete.body {
		t.Fatalf("Deployment failure/retry changed Setup: %s → %s", complete.body, got.body)
	}
}

func TestTemplateSetupReportsSavedProgressWithAnEmptyAppBesideAProvisionedApp(t *testing.T) {
	entry := strings.NewReplacer(
		`"apps":[`, `"apps":[{"name":"worker","image":"example/worker:1.0.0","node":"app-node"},`,
		`"mountPath":"/data"}]`, `"mountPath":"/data"},{"name":"cache","mountPath":"/cache"}]`,
	).Replace(domainCatalogEntry)
	s := setupSeam(t, entry)
	project, session := s.project(), withSession(s.signedIn())
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	const hostname = "workbench.example.test"
	body := confirmSetupDomain(t, review, "", hostname, nil)

	exec := s.execStoreSQL()
	// The second Volume is written, but its saved checkpoint is interrupted.
	exec(`CREATE TRIGGER interrupt_second_volume BEFORE UPDATE ON template_setups
		WHEN NEW.step = 3 BEGIN SELECT RAISE(ABORT, 'interrupted second Volume checkpoint'); END`)
	confirmed := s.do(http.MethodPut, path, body, session)
	if confirmed.status != http.StatusAccepted {
		t.Fatalf("confirmation = %d %s", confirmed.status, confirmed.body)
	}
	accepted := setupAppProgress(t, confirmed, 2)
	if worker, web := accepted[0], accepted[1]; worker.Key != "worker" || web.Key != "workbench" ||
		worker.ID != "" || web.ID != "" || worker.DeploymentID != "" || web.DeploymentID != "" ||
		len(worker.Volumes) != 0 || len(worker.DomainHostnames) != 0 ||
		!slices.Equal(web.Volumes, []domain.TemplateSetupVolume{{Path: "/data"}, {Path: "/cache"}}) ||
		!slices.Equal(web.DomainHostnames, []string{hostname}) {
		t.Fatalf("confirmation exposed unearned resources or lost the plan: %s", confirmed.body)
	}

	s.waitForLog("interrupted second Volume checkpoint")
	pending := s.get(path, session)
	progress := setupAppProgress(t, pending, 2)
	worker, web := progress[0], progress[1]
	if field(t, pending, "status") != "pending" || worker.ID == "" || web.ID == "" ||
		worker.DeploymentID != "" || web.DeploymentID != "" || len(web.Volumes) != 2 ||
		web.Volumes[0].ID == "" || web.Volumes[1] != (domain.TemplateSetupVolume{Path: "/cache"}) ||
		!slices.Equal(web.DomainHostnames, []string{hostname}) {
		t.Fatalf("progress did not reflect the saved checkpoint: %s", pending.body)
	}
	webPath := "/api/v1/apps/" + web.ID
	volumes := decode[[]domain.Volume](t, s.get(webPath+"/volumes", session))
	cache := slices.IndexFunc(volumes, func(v domain.Volume) bool { return v.Path == "/cache" })
	if len(volumes) != 2 || cache < 0 || volumes[cache].ID == "" {
		t.Fatalf("the second Volume was not written: %+v", volumes)
	}
	if got := hostnamesIn(t, s.get(webPath, session)); len(got) != 0 {
		t.Fatalf("Domain attached before the Volume checkpoint committed: %v", got)
	}
	if got := s.setDashboardDomain(hostname); got.status != http.StatusConflict {
		t.Fatalf("planned hostname was not reserved: %d %s", got.status, got.body)
	}
	s.setupReview(project, session) // Refresh changes the reviewed Image and first Volume path.
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || got.body != pending.body {
		t.Fatalf("repeated confirmation did not preserve the accepted progress: %d %s", got.status, got.body)
	}
	s.stop()
	exec(`DROP TRIGGER interrupt_second_volume`)
	s.restartWithReopenedStore()

	complete := s.waitForSetup(path, session, "complete")
	after := setupAppProgress(t, complete, 2)
	if after[0].ID != worker.ID || after[1].ID != web.ID ||
		after[0].NodeID != worker.NodeID || after[1].NodeID != web.NodeID ||
		!slices.Equal(after[1].Volumes, []domain.TemplateSetupVolume{web.Volumes[0], {Path: "/cache", ID: volumes[cache].ID}}) {
		t.Fatalf("reopen changed the reviewed workload or Volume identities: %s", complete.body)
	}
	if got := hostnamesIn(t, s.get(webPath, session)); !slices.Equal(got, []string{hostname}) {
		t.Fatalf("reopen attached Domains %v, want only %s", got, hostname)
	}
	for i, image := range []string{"example/worker:1.0.0", "example/workbench:1.0.0"} {
		app := after[i]
		if app.DeploymentID == "" {
			t.Fatalf("complete Setup hid the Deployment for %s: %s", app.Key, complete.body)
		}
		assertSetupList(t, s.get("/api/v1/apps/"+app.ID+"/deployments", session), app.DeploymentID, image)
	}
}

func TestTemplateSetupReplayChecksEmptyAppsInDeclarationOrder(t *testing.T) {
	const emptyApp = `{"name":"worker","image":"example/worker:1.0.0","node":"app-node"}`
	const hostname = "workbench.example.test"
	for _, tc := range []struct {
		name, old, replacement string
		emptyIndex             int
		wantDomains            []string
	}{
		{"deleted before resources", `"apps":[`, `"apps":[` + emptyApp + `,`, 0, nil},
		{"moved after resources", `"mountPath":"/data"}]}]`, `"mountPath":"/data"}]},` + emptyApp + `]`, 1, []string{hostname}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := setupSeam(t, strings.Replace(domainCatalogEntry, tc.old, tc.replacement, 1))
			project, session := s.project(), withSession(s.signedIn())
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			body := confirmSetupDomain(t, s.setupReview(project, session), "", hostname, nil)
			exec := s.execStoreSQL()
			exec(`CREATE TRIGGER interrupt_volume BEFORE UPDATE ON template_setups
				WHEN NEW.step = 2 AND NEW.step > OLD.step
				BEGIN SELECT RAISE(ABORT, 'interrupted Volume checkpoint'); END`)
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Fatalf("confirmation = %d %s", got.status, got.body)
			}
			s.waitForLog("interrupted Volume checkpoint")
			apps := setupAppProgress(t, s.get(path, session), 2)
			empty, web := apps[tc.emptyIndex], apps[1-tc.emptyIndex]
			emptyPath, webPath := "/api/v1/apps/"+empty.ID, "/api/v1/apps/"+web.ID
			var wantBlocker string
			if tc.emptyIndex == 0 {
				if got := s.do(http.MethodDelete, emptyPath, "", session); got.status != http.StatusNoContent {
					t.Fatalf("deleting empty App = %d %s", got.status, got.body)
				}
				wantBlocker = empty.Name + " was deleted. Abandon this Setup and start a fresh review."
			} else {
				other := s.createProject("Other Project")
				move := fmt.Sprintf(`{"project_id":%q,"name":%q,"image":"example/worker:1.0.0","build_type":"image"}`, other, empty.Name)
				if got := s.do(http.MethodPut, emptyPath, move, session); got.status != http.StatusOK || field(t, got, "project_id") != other {
					t.Fatalf("moving empty App = %d %s", got.status, got.body)
				}
				wantBlocker = empty.Name + " was moved. Return it to the accepted Project and App Node before resuming."
			}
			s.stop()
			exec(`DROP TRIGGER interrupt_volume`)
			s.restartWithReopenedStore()

			blocked := s.waitForSetup(path, session, "blocked")
			if got := hostnamesIn(t, s.get(webPath, session)); !slices.Equal(got, tc.wantDomains) {
				t.Errorf("Domains after restart = %v, want %v", got, tc.wantDomains)
			}
			if got := field(t, blocked, "blocker"); got != wantBlocker {
				t.Errorf("restart blocker = %q, want %q", got, wantBlocker)
			}
			if got := s.get(webPath+"/deployments", session); got.status != http.StatusOK || got.body != "[]\n" {
				t.Errorf("restart admitted a Deployment: %d %s", got.status, got.body)
			}
		})
	}
}

func TestTemplateSetupRejectsStaleUnsupportedAndInvalidReviewsWithoutWrites(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	conflictID := s.createApp("Workbench")
	apps := s.get("/api/v1/apps", session)
	body := setupConfirmation(t, review, "workbench", domain.FirstNodeID)
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusConflict || field(t, got, "field") != "name" {
		t.Fatalf("known name conflict = %d %s", got.status, got.body)
	}
	for _, tc := range []struct{ name, node, field string }{
		{"!!!", domain.FirstNodeID, "name"},
		{"Work area", "", "node_id"},
		{"Work area", "missing-node", "node_id"},
	} {
		if got := s.do(http.MethodPut, path, setupConfirmation(t, review, tc.name, tc.node), session); got.status != http.StatusBadRequest || field(t, got, "field") != tc.field {
			t.Errorf("invalid %s = %d %s", tc.field, got.status, got.body)
		}
	}
	fresh := s.setupReview(project, session)
	if got := s.do(http.MethodPut, path, setupConfirmation(t, review, "Work area", domain.FirstNodeID), session); got.status != http.StatusConflict || field(t, got, "field") != "identity" {
		t.Fatalf("stale confirmation = %d %s", got.status, got.body)
	}
	if got := s.get(path, session); got.status != http.StatusNotFound {
		t.Fatalf("rejected Setup was saved: %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps", session); got.body != apps.body {
		t.Fatalf("rejection changed Apps: %s → %s", apps.body, got.body)
	}
	if got := s.get("/api/v1/apps/"+conflictID+"/volumes", session); got.body != "[]\n" {
		t.Fatalf("rival App acquired a Volume: %s", got.body)
	}
	if got := s.do(http.MethodPut, path, setupConfirmation(t, fresh, "Work area", domain.FirstNodeID), session); got.status != http.StatusAccepted {
		t.Fatalf("corrected name = %d %s", got.status, got.body)
	}
	s.waitForSetup(path, session, "complete")

	t.Run("unsupported declarations never get an offer", func(t *testing.T) {
		for _, replacement := range [][2]string{
			{`"/data"`, `"/proc/data"`},
			{`"type":"app-node","required":true}]`, `"type":"app-node","required":true},{"name":"unused","type":"string","required":true}]`},
			{`"volumes":[{"name":"data","mountPath":"/data"}]`, `"volumes":[{"name":"data","mountPath":"/data"},{"name":"nested","mountPath":"/data/nested"}]`},
		} {
			s := setupSeam(t, strings.Replace(catalogEntry, replacement[0], replacement[1], 1))
			project := s.project()
			session := withSession(s.signedIn())
			review := s.setupReview(project, session)
			if !strings.Contains(review.body, `"setup_blocker":`) {
				t.Fatalf("unsupported declaration offered Setup: %s", review.body)
			}
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			if got := s.do(http.MethodPut, path, setupConfirmation(t, review, "", domain.FirstNodeID), session); got.status != http.StatusBadRequest {
				t.Fatalf("unsupported confirmation = %d %s", got.status, got.body)
			}
			if got := s.get("/api/v1/apps", session); got.body != "[]\n" {
				t.Fatalf("unsupported Setup wrote an App: %s", got.body)
			}
		}
	})
}

func TestTemplateSetupLosingAConcurrentNameClaimDoesNotAdoptTheApp(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	base := "/api/v1/projects/" + project + "/template-setups/"
	admitted, unblock := s.holdSetupAdmission()
	held := base + "6b920ad4-01de-4c52-90f2-2858a1b50c81"
	if got := s.do(http.MethodPut, held, setupConfirmation(t, review, "Hold the worker", domain.FirstNodeID), session); got.status != http.StatusAccepted {
		t.Fatalf("first confirmation = %d %s", got.status, got.body)
	}
	select {
	case <-admitted:
	case <-time.After(3 * time.Second):
		t.Fatal("the Setup did not try to queue its Deployment")
	}
	path := base + "6b920ad4-01de-4c52-90f2-2858a1b50c82"
	const secret = "uncommitted-setup-credential"
	body := setupWithEnv(setupConfirmation(t, review, "Same Name", domain.FirstNodeID), secret)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Errorf("concurrent confirmation = %d %s", got.status, got.body)
			}
		})
	}
	wg.Wait()
	rival := "/api/v1/apps/" + s.createPrivateApp("same-name")
	before := s.get(rival, session)
	unblock()
	got := s.waitForSetup(path, session, "blocked")
	if setupAppProgress(t, got, 1)[0].ID != "" || !strings.Contains(got.body, "Internal name") {
		t.Fatalf("losing attempt adopted another App: %s", got.body)
	}
	if after := s.get(rival, session); after.body != before.body {
		t.Fatalf("race changed the other App: %s → %s", before.body, after.body)
	}
	for _, sub := range []string{"/volumes", "/deployments"} {
		if got := s.get(rival+sub, session); got.body != "[]\n" {
			t.Fatalf("race added resources to the other App: %s", got.body)
		}
	}
	s.waitForSetup(held, session, "complete")
	assertSetupPlanCredential(t, s, path, secret, true)
	if got := s.do(http.MethodPost, path+"/abandon", "", session); got.status != http.StatusOK {
		t.Fatalf("abandon blocked Setup: %d %s", got.status, got.body)
	}
	assertSetupPlanCredential(t, s, path, secret, false)
	if got := s.get(rival, session); got.body != before.body {
		t.Fatal("abandon changed the rival App")
	}
}

func TestTemplateSetupRecoversInterruptedCheckpointsWithOriginalResources(t *testing.T) {
	for step, resource := range []string{"App", "Volume", "Deployment"} {
		t.Run(resource, func(t *testing.T) {
			s := setupSeam(t, catalogEntry)
			project := s.project()
			session := withSession(s.signedIn())
			review := s.setupReview(project, session)
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			const secret = "interrupted-setup-credential"
			body := setupWithEnv(setupConfirmation(t, review, "Old Workbench", domain.FirstNodeID), secret)

			// Abort the checkpoint write to exercise recovery across the SQLite transaction.
			exec := s.execStoreSQL()
			exec(fmt.Sprintf(`CREATE TRIGGER interrupt_setup BEFORE UPDATE ON template_setups
				WHEN NEW.step = %d BEGIN SELECT RAISE(ABORT, 'interrupted checkpoint'); END`, step+1))
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Fatalf("confirmation = %d %s", got.status, got.body)
			}
			var appID, volumeID, deploymentID string
			if step == 0 {
				s.waitForLog("interrupted checkpoint")
				if got := s.get("/api/v1/apps", session); got.body != "[]\n" {
					t.Fatal("App committed without its checkpoint")
				}
			} else {
				appID = setupResourceID(t, s.waitForSetupResource("/api/v1/apps", session))
			}
			assertSetupPlanCredential(t, s, path, secret, step == 0)
			appPath := "/api/v1/apps/" + appID
			if step >= 1 {
				volumeID = setupResourceID(t, s.waitForSetupResource(appPath+"/volumes", session))
			}
			if step >= 2 {
				deploymentID = setupResourceID(t, s.waitForSetupResource(appPath+"/deployments", session))
			}
			if got := s.get(path, session); field(t, got, "status") != "pending" {
				t.Fatalf("interrupted status = %s", got.body)
			}
			s.setupReview(project, session) // changes the accepted Image and mount path
			s.stop()
			queued := s.scheduler.take() // the old process's queue does not survive
			if step == 2 && (len(queued) != 1 || queued[0] != deploymentID) {
				t.Fatalf("before restart, scheduler got %v, want %s once", queued, deploymentID)
			}
			exec(`DROP TRIGGER interrupt_setup`)
			s.restartWithReopenedStore()

			complete := s.waitForSetup(path, session, "complete")
			created := setupAppProgress(t, complete, 1)[0]
			if appID != "" && created.ID != appID {
				t.Fatalf("restart replaced App %s: %s", appID, complete.body)
			}
			appPath = "/api/v1/apps/" + created.ID
			assertSetupPlanCredential(t, s, path, secret, false)
			if env := s.get(appPath+"/env", session); env.status != http.StatusOK || !strings.Contains(env.body, secret) {
				t.Fatal("recovered App lost its Env credential")
			}
			if volumeID != "" && created.Volumes[0].ID != volumeID {
				t.Fatalf("restart replaced Volume %s: %s", volumeID, complete.body)
			}
			if deploymentID != "" && created.DeploymentID != deploymentID {
				t.Fatalf("restart replaced Deployment %s: %s", deploymentID, complete.body)
			}
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || got.body != complete.body {
				t.Fatalf("replay after refresh and restart = %d %s", got.status, got.body)
			}
			assertSetupList(t, s.get(appPath+"/volumes", session), "/data")
			assertSetupList(t, s.get(appPath+"/deployments", session), "example/workbench:1.0.0", "queued")
			if got := s.scheduler.take(); len(got) != 1 || got[0] != created.DeploymentID {
				t.Fatalf("after restart, scheduler got %v, want the initial Deployment once", got)
			}
		})
	}
}

// Both historical checkpoints predate migrations 0069 and later.
const dropPostCheckpointSchema = `
		DROP TABLE imported_admin_token_rotations;
		DROP TABLE admin_notification_outbox;
		ALTER TABLE admin DROP COLUMN auth_state;
		DROP TABLE installation_backup_verification;
		DROP TABLE removed_local_images;
		DROP TABLE git_retained_images;
		DROP VIEW git_rollback_images;
		DROP INDEX successful_git_images_by_app;
		DROP INDEX managed_local_images_by_tag;
		ALTER TABLE deployments DROP COLUMN rollback_of;
		ALTER TABLE deployments DROP COLUMN registry_image;
		ALTER TABLE deployments DROP COLUMN image_id;
		ALTER TABLE deployments DROP COLUMN http_health_grace_seconds;
		ALTER TABLE deployments DROP COLUMN http_health_timeout_seconds;
		ALTER TABLE deployments DROP COLUMN http_health_path;
		ALTER TABLE apps DROP COLUMN http_health_grace_seconds;
		ALTER TABLE apps DROP COLUMN http_health_timeout_seconds;
		ALTER TABLE databases DROP COLUMN restore_before;
		ALTER TABLE databases DROP COLUMN restore_generation;
		ALTER TABLE databases DROP COLUMN restore_container;
		ALTER TABLE databases DROP COLUMN restore_operation;
		DROP TRIGGER volume_backup_receipt_update;
		DROP TRIGGER volume_backup_receipt_insert;
		DROP TRIGGER volume_backup_slot_outcome;
		DROP TABLE volume_backup_slots;
		DROP TABLE volume_backup_schedules;
		DROP TABLE volume_set;
		DROP TABLE volume_backups;
		DROP TABLE volume_capture;
		ALTER TABLE volumes DROP COLUMN restored;
		ALTER TABLE apps DROP COLUMN fenced_volume_nodes;
		DROP TABLE installation_backups;
		DROP TABLE installation_backup_schedule;
		DROP TABLE installation_backup_keys;
		DROP TABLE installation_recovery;`

func TestTemplateSetupUpgradeAfterQueueAdmissionButBeforeDeploymentWrite(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project, password := s.project(), s.adminPassword()
	session := withSession(s.signInAs(password))
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	body := setupConfirmation(t, review, "", domain.FirstNodeID)
	admitted, unblock := s.holdSetupAdmission()
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
		t.Fatalf("confirmation = %d %s", got.status, got.body)
	}
	select {
	case <-admitted:
	case <-time.After(3 * time.Second):
		t.Fatal("the Setup did not try to queue its Deployment")
	}
	pending := setupAppProgress(t, s.waitForSetup(path, session, "pending"), 1)[0]
	appID, volumeID := pending.ID, pending.Volumes[0].ID
	app := "/api/v1/apps/" + appID
	s.cancel()
	unblock()
	s.stop()
	reserved := s.scheduler.take()
	if len(reserved) != 1 {
		t.Fatalf("old service reserved %v, want one queue entry", reserved)
	}
	if got := s.get(app+"/deployments", session); got.body != "[]\n" {
		t.Fatalf("service stopped but wrote a Deployment: %s", got.body)
	}
	// Reopen a #595 checkpoint as an upgrade. Only the persisted plan shape
	// changes; the interrupted resources and reserved Deployment ID stay put.
	db, err := sql.Open("sqlite", filepath.Join(s.storeDir, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `DROP TRIGGER release_template_domain_reservations;
		DROP TRIGGER dashboard_domain_change_is_not_reserved;
		DROP TRIGGER dashboard_domain_is_not_reserved;
		DROP TRIGGER domain_is_not_reserved;
		DROP TABLE template_domain_reservations;
		ALTER TABLE apps DROP COLUMN http_health_path;
		UPDATE template_setups SET plan = CAST(json_remove(json_set(plan,
		'$.App', json_extract(plan, '$.Apps[0].App'),
		'$.Volume', json_extract(plan, '$.Apps[0].Volumes[0]'),
		'$.DeploymentID', json_extract(plan, '$.Apps[0].DeploymentID')), '$.Apps') AS BLOB);
		ALTER TABLE databases DROP COLUMN first_start_pending;
		ALTER TABLE template_setups DROP COLUMN database_blocker;`+dropPostCheckpointSchema+`
		PRAGMA user_version = 64`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write #595 checkpoint: %v; close: %v", err, closeErr)
	}
	s.restartWithReopenedStore()
	s.mfaSecret = ""
	session = withSession(s.signInAs(password))
	complete := s.waitForSetup(path, session, "complete")
	if setupAppProgress(t, complete, 1)[0].DeploymentID != reserved[0] {
		t.Fatalf("restart did not reuse reserved Deployment identity: %s", complete.body)
	}
	assertSetupList(t, s.get(app+"/volumes", session), volumeID, "/data")
	assertSetupList(t, s.get(app+"/deployments", session), reserved[0], "queued")
	if got := s.scheduler.take(); len(got) != 1 || got[0] != reserved[0] {
		t.Fatalf("restarted service queued %v, want %s once", got, reserved[0])
	}
}

func TestTemplateSetupUpgradeScrubsTheOldAppCheckpointWithoutRecreatingIt(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project, password := s.project(), s.adminPassword()
	session := withSession(s.signInAs(password))
	review := s.setupReview(project, session)
	const setupID = "6b920ad4-01de-4c52-90f2-2858a1b50c81"
	const secret = "legacy-workload-credential"
	path := "/api/v1/projects/" + project + "/template-setups/" + setupID
	body := setupWithEnv(setupConfirmation(t, review, "", domain.FirstNodeID), secret)
	admitted, unblock := s.holdSetupAdmission()
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
		t.Fatalf("confirmation = %d %s", got.status, got.body)
	}
	awaitSetupAdmission(t, admitted)
	before := setupAppProgress(t, s.get(path, session), 1)[0]
	s.cancel()
	unblock()
	s.stop()
	reserved := s.scheduler.take()
	if len(reserved) != 1 {
		t.Fatalf("interrupted admission reserved %v, want one Deployment", reserved)
	}
	// Reproduce a 0067 App-only insert whose separate checkpoint did not commit.
	db, err := sql.Open("sqlite", filepath.Join(s.storeDir, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `UPDATE template_setups SET step = 0,
		plan = CAST(json_set(CAST(plan AS TEXT), '$.Apps[0].DomainEnv', json_object('CREDENTIAL', ?)) AS BLOB)
		WHERE id = ?;`+dropPostCheckpointSchema+`
		PRAGMA user_version = 67`, secret, setupID)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write the old App checkpoint: %v; close: %v", err, closeErr)
	}
	s.restartWithReopenedStore()
	s.mfaSecret = ""
	session = withSession(s.signInAs(password))
	after := setupAppProgress(t, s.waitForSetup(path, session, "complete"), 1)[0]
	if after.ID != before.ID || after.Volumes[0].ID != before.Volumes[0].ID || after.DeploymentID != reserved[0] {
		t.Fatal("upgrade didn't recover the original resources")
	}
	assertSetupPlanCredential(t, s, path, secret, false)
	if got := s.get("/api/v1/apps/"+after.ID+"/env", session); !strings.Contains(got.body, secret) {
		t.Fatal("upgrade removed the ordinary App's credential")
	}
}

func TestTemplateSetupQueueRefusalCanResumeOrAbandon(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		t.Run(fmt.Sprint("abandon=", abandon), func(t *testing.T) {
			s := setupSeam(t, catalogEntry)
			project := s.project()
			session := withSession(s.signedIn())
			review := s.setupReview(project, session)
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			body := setupConfirmation(t, review, "", domain.FirstNodeID)
			s.scheduler.setFull(true)
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Fatalf("confirmation = %d %s", got.status, got.body)
			}
			blocked := s.waitForSetup(path, session, "blocked")
			if !strings.Contains(blocked.body, "queue") || strings.Contains(blocked.body, `"deployment_id"`) {
				t.Fatalf("Setup didn't report its queue blocker: %s", blocked.body)
			}
			created := setupAppProgress(t, blocked, 1)[0]
			appID, volumeID := created.ID, created.Volumes[0].ID
			app := "/api/v1/apps/" + appID
			if got := s.get(app+"/deployments", session); got.body != "[]\n" {
				t.Fatalf("queue refusal stranded a Deployment: %s", got.body)
			}
			s.scheduler.setFull(false)
			s.restartWithReopenedStore()
			if got := s.get(path, session); got.body != blocked.body {
				t.Fatalf("blocked Setup changed on restart: %s", got.body)
			}
			if abandon {
				if got := s.do(http.MethodPost, path+"/abandon", "", session); got.status != http.StatusOK || field(t, got, "status") != "abandoned" {
					t.Fatalf("abandon = %d %s", got.status, got.body)
				}
				s.restartWithReopenedStore()
				if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusConflict {
					t.Fatalf("abandoned Setup could resume: %d %s", got.status, got.body)
				}
				if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || field(t, got, "status") != "abandoned" {
					t.Fatalf("confirmation revived abandoned Setup: %d %s", got.status, got.body)
				}
				if got := s.get(app+"/deployments", session); got.body != "[]\n" {
					t.Fatalf("abandon queued a Deployment: %s", got.body)
				}
			} else {
				if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
					t.Fatalf("resume = %d %s", got.status, got.body)
				}
				complete := s.waitForSetup(path, session, "complete")
				assertSetupList(t, s.get(app+"/deployments", session), setupAppProgress(t, complete, 1)[0].DeploymentID, "queued")
			}
			assertSetupList(t, s.get("/api/v1/apps", session), appID)
			assertSetupList(t, s.get(app+"/volumes", session), volumeID, "/data")
		})
	}
}

func (s *seam) holdSetupAdmission() (<-chan struct{}, func()) {
	admitted, release := make(chan struct{}), make(chan struct{})
	var released sync.Once
	unblock := func() { released.Do(func() { close(release) }) }
	s.t.Cleanup(unblock)
	s.scheduler.onNextAdmission(func() {
		close(admitted)
		<-release
	})
	return admitted, unblock
}

func setupResourceID(t *testing.T, got response) string {
	t.Helper()
	var rows []struct{ ID string }
	if err := json.Unmarshal([]byte(got.body), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("want one created resource: %s", got.body)
	}
	return rows[0].ID
}

func (s *seam) waitForSetupResource(path string, session option) response {
	s.t.Helper()
	return s.waitForSetupResponse(path, session, func(got response) bool { return got.body != "[]\n" })
}

func setupSeam(t *testing.T, entry string, options ...seamOption) *seam {
	t.Helper()
	return newSeam(t, append(options, func(c *seamConfig) {
		c.catalogReleases = catalogReleaseFunc(func(_ context.Context, tag string) (domain.CatalogSnapshot, error) {
			if tag != "" {
				return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.4", SHA256: strings.Repeat("b", 64), Bytes: []byte(wrapCatalogEntries(strings.NewReplacer(`"revision":1`, `"revision":2`, `/data`, `/fresh`, `workbench:1.0.0`, `workbench:2.0.0`).Replace(entry)))}, nil
			}
			return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.3", SHA256: strings.Repeat("a", 64), Bytes: []byte(wrapCatalogEntries(entry))}, nil
		})
	})...)
}

func (s *seam) setupReview(project string, session option) response {
	s.t.Helper()
	if got := s.do(http.MethodPost, catalogURL+"/refresh", "", session); got.status != http.StatusOK {
		s.t.Fatalf("refresh = %d %s", got.status, got.body)
	}
	got := s.do(http.MethodPost, "/api/v1/projects/"+project+"/templates/workbench/review", "", session)
	if got.status != http.StatusOK {
		s.t.Fatalf("review = %d %s", got.status, got.body)
	}
	return got
}

func setupWithEnv(body, secret string) string {
	return fmt.Sprintf(`%s,"extra_env":{"workbench":[{"name":"CREDENTIAL","value":%q}]}}`, strings.TrimSuffix(body, "}"), secret)
}

// Inspect the persisted plan: public HTTP responses already hide it even when it retains a credential.
func assertSetupPlanCredential(t *testing.T, s *seam, path, secret string, want bool) {
	t.Helper()
	_, id, _ := strings.Cut(path, "/template-setups/")
	db, err := sql.Open("sqlite", filepath.Join(s.storeDir, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var found bool
	if err := db.QueryRowContext(t.Context(), `SELECT instr(CAST(plan AS TEXT), ?) > 0 FROM template_setups WHERE id = ?`, secret, id).Scan(&found); err != nil {
		t.Fatal(err)
	}
	if found != want {
		t.Fatalf("credential present in Setup plan = %t, want %t", found, want)
	}
}

func setupConfirmation(t *testing.T, review response, name, node string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"identity": field(t, review, "identity"), "name": name, "inputs": map[string]string{"app-node": node}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func (s *seam) waitForSetup(path string, session option, status string) response {
	s.t.Helper()
	return s.waitForSetupResponse(path, session, func(got response) bool { return field(s.t, got, "status") == status })
}

func (s *seam) waitForSetupResponse(path string, session option, ready func(response) bool) response {
	s.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := s.get(path, session)
		if got.status == http.StatusOK && ready(got) {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("unexpected Setup response at %s: %d %s", path, got.status, got.body)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func setupAppProgress(t *testing.T, got response, count int) []domain.TemplateSetupApp {
	t.Helper()
	var setup domain.TemplateSetup
	if err := json.Unmarshal([]byte(got.body), &setup); err != nil || len(setup.Apps) != count {
		t.Fatalf("want %d Setup App(s): %d %s", count, got.status, got.body)
	}
	return setup.Apps
}

func assertSetupList(t *testing.T, got response, wants ...string) {
	t.Helper()
	var rows []json.RawMessage
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &rows) != nil || len(rows) != 1 {
		t.Fatalf("want exactly one resource, got %d %s", got.status, got.body)
	}
	for _, want := range wants {
		if !strings.Contains(string(rows[0]), `"`+want+`"`) {
			t.Errorf("resource missing %q: %s", want, rows[0])
		}
	}
}
