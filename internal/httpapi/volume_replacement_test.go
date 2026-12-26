package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func TestRecoveredAppServesOnlyAfterExplicitDeployment(t *testing.T) {
	for _, mode := range []string{"standalone", "installation-recovery"} {
		t.Run(mode, func(t *testing.T) {
			s := newSeam(t, withProxy())
			ctx := t.Context()
			const host = "web.example.com"
			const oldIP = "203.0.113.31"
			oldRevision := revisionBackend(t, "source revision")
			newRevision := revisionBackend(t, "recovered revision")
			s.edges.VolumeSets = replacementSetNode{runtime: s.runtime}
			s.edges.RecoveryInventory = s.runtime.observedRecovery
			s.edges.VolumeRestoreSpace = func(context.Context) (service.VolumeRestoreSpace, error) {
				return service.VolumeRestoreSpace{FreeBytes: 1 << 20, BlockBytes: 4096}, nil
			}
			s.edges.VolumeRestoreDownload = func(_ context.Context, _ domain.BackupObject, _ service.VolumeRestoreCredentials, w io.Writer) error {
				_, err := io.WriteString(w, "artifact")
				return err
			}
			var app, volume string
			s.edges.VolumeRestoreVerify = func(context.Context, io.ReaderAt, int64, domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
				return service.VolumeRestoreArtifact{AppID: app, Fingerprint: "newer-backup", Revision: "newer-than-snapshot", Volumes: []service.VolumeRestoreVolume{{ID: volume, Path: "/data"}}}, nil
			}
			s.restart()
			source, _, agent := s.readyAppNode("lost-source")
			s.appNode(source).listenAt(oldRevision)
			s.publicIP.set("203.0.113.32")
			agent.publicIP.set(oldIP)
			s.cloudflareToken("cf-token")
			if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
				t.Fatalf("save Cloudflare: %d %s", got.status, got.body)
			}
			s.onNode(source)
			app = s.createPrivateApp("web")
			s.mustAddDomain(app, host)
			volume = s.mustAddVolume(app, "/data")
			old := s.deployNow(app, "source")
			oldContainer := s.liveContainer(app)
			volumeName := "pantalan-" + app + "-volume-" + volume
			s.appNode(source).writeVolume(volumeName, "stale source writes")
			other := s.createApp("survivor")
			s.deployNow(other, "survivor")
			if got := agent.request(host); got.status != http.StatusOK || got.body != "source revision" {
				t.Fatalf("source before loss = %+v", got)
			}
			appPath := "/api/v1/apps/" + app
			appBefore := s.get(appPath, withToken(adminToken))
			if mode == "installation-recovery" {
				s.enterRecovery("restored-installation")
				s.recoveryAction(http.StatusNoContent, service.RecoveryReviewAccess, "", "")
				s.recoveryAction(http.StatusNoContent, service.RecoveryFenceOriginal, "", "")
				s.recoveryAction(http.StatusNoContent, service.RecoveryActivate, "", "")
			} else {
				s.restart() // controller started with the added Node still disconnected
			}
			restorePath := appPath + "/volume-restore"
			post := func(suffix string, body any) response {
				t.Helper()
				raw, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				return s.do(http.MethodPost, restorePath+suffix, string(raw), withToken(adminToken))
			}
			object := domain.BackupObject{Endpoint: "https://s3.example.test", Bucket: "backups", Region: "region-1", Key: "no-history/newer"}
			request := httpapi.VolumeRestorePreviewRequest{
				Object: &object, InstallationID: "installation", SigningFingerprint: "fingerprint", RecoveryKey: "one-use-recovery-key",
				ReadCredentials:   &httpapi.VolumeRestoreReadCredentials{AccessKey: "one-use-access", SecretKey: "one-use-secret", SessionToken: "one-use-session"},
				ReplacementNodeID: domain.FirstNodeID,
			}
			if got := post("/preview", request); got.status != http.StatusBadRequest {
				t.Fatalf("preview without source fencing = %+v", got)
			}
			request.FencedSourceNodeID = source
			prepare := func() httpapi.VolumeRestoreConfirmation {
				t.Helper()
				got := post("/preview", request)
				if got.status != http.StatusOK || strings.Contains(got.body, "one-use-") {
					t.Fatalf("preview exposed secrets or failed: %+v", got)
				}
				p := decode[service.VolumeRestorePreview](t, got)
				if p.SourceNodeID != source || p.Target.NodeID != domain.FirstNodeID || p.KeepsExistingData || !p.LeavesAppStopped {
					t.Fatalf("replacement preview = %+v", p)
				}
				return httpapi.VolumeRestoreConfirmation{Confirmation: p.Confirmation, AppName: p.Target.AppName}
			}
			cancelled := prepare()
			if got := post("/preview/cancel", cancelled); got.status != http.StatusNoContent {
				t.Fatalf("cancel preview = %+v", got)
			}
			if got := post("", cancelled); got.status != http.StatusConflict {
				t.Fatalf("cancelled preview could be confirmed: %+v", got)
			}
			confirmed := prepare()
			if got := post("", httpapi.VolumeRestoreConfirmation{Confirmation: confirmed.Confirmation, AppName: "another app"}); got.status != http.StatusBadRequest {
				t.Fatalf("restore accepted the wrong App name: %+v", got)
			}
			if got := post("", confirmed); got.status != http.StatusNoContent {
				t.Fatalf("confirm restore: %+v", got)
			}
			s.restartWithReopenedStore()
			if got := s.get(restorePath, withToken(adminToken)); got.status != http.StatusOK || !decode[httpapi.VolumeRestoreStatus](t, got).Set.ActivationRequired {
				t.Fatalf("restore authorization hold did not survive restart: %+v", got)
			}
			if got := s.throughProxy(host); got != http.StatusNotFound {
				t.Fatalf("restore or restart published a route without consent: %d", got)
			}
			appAfter := s.get(appPath, withToken(adminToken))
			for _, key := range []string{"id", "project_id", "name", "repo_url"} {
				if field(t, appAfter, key) != field(t, appBefore, key) {
					t.Fatalf("restore changed %s: %s", key, appAfter.body)
				}
			}
			if field(t, appAfter, "node_id") != domain.FirstNodeID || field(t, appAfter, "state") != "stopped" {
				t.Fatalf("recovered App = %d %s", appAfter.status, appAfter.body)
			}
			if got := s.get(appPath+"/deployments/"+old, withToken(adminToken)); got.status != http.StatusOK || field(t, got, "status") != "superseded" {
				t.Fatalf("source history = %d %s", got.status, got.body)
			}
			push := delivery{event: "push", body: `{"ref":"refs/heads/main","after":"abc123","repository":{"clone_url":"https://example.test/acme/web.git"}}`, secret: nodeWebhookSecret}
			if mode == "standalone" {
				got := s.deliver(push)
				if got.status != http.StatusAccepted || deployments(t, got) != 0 {
					t.Fatalf("push authorized the recovered App: %d %s", got.status, got.body)
				}
			} else {
				s.reconnected(source, agent)
				agent.waitServes(host, http.StatusNotFound)
				s.recoveryAction(http.StatusConflict, service.RecoveryAdoptApp, app, oldContainer)
				if got := s.do(http.MethodPost, appPath+"/deployments", "", withToken(adminToken)); got.status != http.StatusConflict {
					t.Fatalf("Deployment without Recovery Mode storage approval: %d %s", got.status, got.body)
				}
				s.recoveryAction(http.StatusConflict, service.RecoveryAcceptEmptyVolumes, app, volume)
				s.recoveryAction(http.StatusNoContent, service.RecoveryRestoreAppData, app, "")
			}
			s.runtime.listenAt(newRevision)
			s.deployNow(app, "recovered")
			assertReplacement := func() {
				t.Helper()
				w := httptest.NewRecorder()
				s.proxy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+host, nil))
				if w.Code != http.StatusOK || w.Body.String() != "recovered revision" {
					t.Fatalf("replacement response = %d %q", w.Code, w.Body.String())
				}
			}
			assertReplacement()
			if mode == "standalone" {
				s.reconnected(source, agent)
				agent.waitServes(host, http.StatusNotFound)
				assertReplacement()
			}
			if got := agent.request("survivor.example.test"); got.status != http.StatusOK || got.body != "source revision" {
				t.Fatalf("reconnect changed unrelated Serving: %+v", got)
			}
			if running, err := s.appNode(source).Running(ctx, oldContainer); err != nil || !running || s.appNode(source).volume(volumeName) != "stale source writes" {
				t.Fatalf("reconnect acted on fenced source's container or data: running %t, %v", running, err)
			}
			status, err := s.deployer.VolumeSetStatus(ctx, app)
			if err != nil || !status.Restored || status.ActivationRequired || !slices.Contains(status.FencedSourceNodeIDs, source) {
				t.Fatalf("stale source not flagged for reconciliation: %+v, %v", status, err)
			}
			if mode == "standalone" {
				s.restartWithReopenedStore()
				assertReplacement()
				if got := s.deliver(push); got.status != http.StatusAccepted || deployments(t, got) != 1 {
					t.Fatalf("push after explicit activation = %d %s", got.status, got.body)
				}
			} else {
				for _, check := range s.recoveryChecklist().Inventory.Apps {
					if check.AppID == app && (check.Status != service.RecoveryExact || len(check.FencedObserved) != 1) {
						t.Fatalf("stale source obstructed or replaced authoritative inventory: %+v", check)
					}
				}
			}
			id := slices.IndexFunc(s.cloudflare.recordsNow(), func(r fakeRecord) bool { return r.Name == host && r.Content == oldIP && r.Managed })
			if id == -1 {
				t.Fatalf("recovery took over DNS: %+v", s.cloudflare.recordsNow())
			}
		})
	}
}

type replacementSetNode struct{ runtime *fakeRuntime }

func (n replacementSetNode) VolumeSet(_ context.Context, req service.VolumeSetRequest, _ service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
	if req.Action == service.VolumeSetSwitch {
		for _, v := range req.Volumes {
			n.runtime.writeVolume("pantalan-"+req.AppID+"-volume-"+v.ID, "verified restored files")
		}
	}
	return service.VolumeSetReply{Restored: req.Restored}, nil
}
