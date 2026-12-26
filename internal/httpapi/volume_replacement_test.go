package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/pantalan"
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
			checkpoint := service.VolumeSetStatus{
				ID: "interrupted-at-source", AppID: app, NodeID: source, Phase: service.VolumeSetSwitching,
				Sequence: 1, Volumes: []service.VolumeRestoreVolume{{ID: volume, Path: "/data"}},
			}
			if err := s.store.SaveVolumeSet(ctx, checkpoint); err != nil {
				t.Fatal(err)
			}
			abandon := "/" + checkpoint.ID + "/abandon"
			if mode == "installation-recovery" {
				s.reconnected(source, agent)
				if got := post(abandon, map[string]any{"confirm": true, "fenced_node_id": source}); got.status != http.StatusConflict {
					t.Fatalf("abandoned restore on a connected App Node: %+v", got)
				}
				s.restartWithReopenedStore()
			}
			if got := post(abandon, map[string]any{"confirm": true, "fenced_node_id": domain.FirstNodeID}); got.status != http.StatusBadRequest {
				t.Fatalf("abandonment accepted the wrong fenced Node: %+v", got)
			}
			if got := post(abandon, map[string]any{"confirm": true, "fenced_node_id": source}); got.status != http.StatusNoContent {
				t.Fatalf("could not abandon the interrupted operation on the fenced lost source: %+v", got)
			}
			s.restartWithReopenedStore()
			got := s.get(restorePath, withToken(adminToken))
			abandoned := decode[httpapi.VolumeRestoreStatus](t, got).Set
			if abandoned.ID != "" || !abandoned.ActivationRequired || !slices.Contains(abandoned.FencedSourceNodeIDs, source) {
				t.Fatalf("abandonment lost the startup hold or source fence after restart: %+v", abandoned)
			}
			if got := s.do(http.MethodPost, appPath+"/deployments", "", withToken(adminToken)); got.status != http.StatusConflict {
				t.Fatalf("abandonment authorized a Deployment: %+v", got)
			}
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

func TestRecoveryModeVolumeRestoreOnSurvivingAddedNode(t *testing.T) {
	s := newSeam(t, withProxy())
	var app, volume, node string
	s.edges.VolumeRestoreDownload = func(context.Context, domain.BackupObject, service.VolumeRestoreCredentials, io.Writer) error {
		return nil
	}
	s.edges.VolumeRestoreVerify = func(context.Context, io.ReaderAt, int64, domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
		return service.VolumeRestoreArtifact{AppID: app, Fingerprint: "artifact", Volumes: []service.VolumeRestoreVolume{{ID: volume, Path: "/data"}}}, nil
	}
	added := s.edges.AppNodeDocker
	s.edges.AppNodeDocker = func(id, socket string) pantalan.AppNodeDocker {
		d := added(id, socket)
		d.RestoreContainer = func(ctx context.Context, container string) (service.VolumeRestoreContainer, error) {
			runtime := s.appNode(id)
			running, err := runtime.Running(ctx, container)
			return service.VolumeRestoreContainer{ContainerPresent: err == nil, Running: running, Mounts: runtime.mountsOf(container)}, err
		}
		return d
	}
	var agent *fakeNodeAgent
	s.edges.VolumeSets = replacementSetNode{runtime: s.runtime}
	s.edges.VolumeRestoreSpace = func(context.Context) (service.VolumeRestoreSpace, error) {
		return service.VolumeRestoreSpace{FreeBytes: 1 << 20, BlockBytes: 4096}, nil
	}
	s.restart()
	const host = "restore.example.com"
	const neighbor = "neighbor.example.test"
	node, _, agent = s.readyAppNode("surviving-source", func(a *nodelink.Agent) {
		a.Node.(*nodeinfo.AgentReader).RestoreSpace = func(string) (service.VolumeRestoreSpace, error) {
			return service.VolumeRestoreSpace{FreeBytes: 1 << 20, BlockBytes: 4096}, nil
		}
		a.VolumeSets = func(ctx context.Context, req service.VolumeSetRequest, _ io.Reader) (service.VolumeSetReply, error) {
			if req.Action == service.VolumeSetStop {
				if agent.request(host).status != http.StatusNotFound || agent.request(neighbor).status != http.StatusOK {
					return service.VolumeSetReply{}, fmt.Errorf("App route withdrawal was not scoped and acknowledged")
				}
				if err := s.appNode(node).Stop(ctx, req.ContainerID); err != nil {
					return service.VolumeSetReply{}, err
				}
			}
			return replacementSetNode{runtime: s.appNode(node)}.VolumeSet(ctx, req, nil)
		}
	})
	s.appNode(node).listenAt(revisionBackend(t, "surviving revision"))
	s.onNode(node)
	app = s.createPrivateApp("restore")
	s.mustAddDomain(app, host)
	volume = s.mustAddVolume(app, "/data")
	s.deployNow(app, "original")
	original := s.liveContainer(app)
	other := s.createApp("neighbor")
	s.deployNow(other, "untouched")
	agent.waitServes(host, http.StatusOK)
	agent.waitServes(neighbor, http.StatusOK)
	s.enterRecovery("same-node")
	s.reconnected(node, agent)
	s.recoveryAction(http.StatusNoContent, service.RecoveryReviewAccess, "", "")
	s.recoveryAction(http.StatusNoContent, service.RecoveryFenceOriginal, "", "")
	s.recoveryAction(http.StatusNoContent, service.RecoveryActivate, "", "")
	s.recoveryAction(http.StatusConflict, service.RecoveryRestoreAppData, app, "")

	path := "/api/v1/apps/" + app
	post := func(suffix string, body any) response {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodPost, path+suffix, string(raw), withToken(adminToken))
	}
	request := httpapi.VolumeRestorePreviewRequest{
		Object:         &domain.BackupObject{Endpoint: "https://s3.example.test", Bucket: "backups", Region: "region-1", Key: "app/artifact"},
		InstallationID: "installation", SigningFingerprint: "fingerprint", RecoveryKey: "recovery-key",
		ReadCredentials: &httpapi.VolumeRestoreReadCredentials{AccessKey: "fixture-access", SecretKey: "fixture-secret"},
	}
	got := post("/volume-restore/preview", request)
	if got.status != http.StatusOK {
		t.Fatalf("restore preview = %+v", got)
	}
	p := decode[service.VolumeRestorePreview](t, got)
	if got := post("/volume-restore", httpapi.VolumeRestoreConfirmation{Confirmation: p.Confirmation, AppName: p.Target.AppName}); got.status != http.StatusNoContent {
		t.Fatalf("restore same-Node App = %+v; App route = %+v; neighbor route = %+v", got, agent.request(host), agent.request(neighbor))
	}
	current := decode[httpapi.VolumeRestoreStatus](t, s.get(path+"/volume-restore", withToken(adminToken))).Set
	request.ReplacementNodeID, request.FencedSourceNodeID = domain.FirstNodeID, node
	got = post("/volume-restore/preview", request)
	if got.status != http.StatusOK {
		t.Fatalf("preview replacement before applying the retained-set gate: %+v", got)
	}
	replacement := decode[service.VolumeRestorePreview](t, got)
	got = post("/volume-restore", httpapi.VolumeRestoreConfirmation{Confirmation: replacement.Confirmation, AppName: replacement.Target.AppName})
	if got.status != http.StatusConflict || !strings.Contains(got.body, "retained Volume set") {
		t.Fatalf("replacement bypassed retained Volume data: %+v", got)
	}
	if got := decode[httpapi.VolumeRestoreStatus](t, s.get(path+"/volume-restore", withToken(adminToken))).Set; got.ID != current.ID || !got.Restored {
		t.Fatalf("replacement changed the retained checkpoint: %+v", got)
	}
	if got := post("/deployments", struct{}{}); got.status != http.StatusConflict {
		t.Fatalf("Deployment without approval = %+v", got)
	}
	s.recoveryAction(http.StatusConflict, service.RecoveryAdoptApp, app, original)
	s.recoveryAction(http.StatusNoContent, service.RecoveryRestoreAppData, app, "")
	agent.waitServes(host, http.StatusNotFound)
	s.deployNow(app, "restored")
	s.recoveryAction(http.StatusNoContent, service.RecoveryAdoptApp, other, s.liveContainer(other))
	s.recoveryAction(http.StatusNoContent, service.RecoveryPublishNodeRoutes, node, "")
	agent.waitServes(host, http.StatusOK)
	agent.waitServes(neighbor, http.StatusOK)
}

func TestVolumeRestoreHistoryPinsArtifact(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("history")
	volume := s.mustAddVolume(app, "/data")
	object := domain.BackupObject{Endpoint: "https://old.example.test", Bucket: "archive", Region: "region-1", Key: "app/backup", VersionID: "original-version"}
	row := domain.VolumeBackup{ID: "original", AppID: app, Status: domain.VolumeBackupProtected, Object: object, Fingerprint: "original-fingerprint"}
	if err := s.store.SaveVolumeBackup(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	s.edges.VolumeRestoreSpace = func(context.Context) (service.VolumeRestoreSpace, error) {
		return service.VolumeRestoreSpace{FreeBytes: 1 << 20, BlockBytes: 4096}, nil
	}
	s.edges.VolumeRestoreDownload = func(_ context.Context, got domain.BackupObject, _ service.VolumeRestoreCredentials, w io.Writer) error {
		if got != object {
			return fmt.Errorf("download used %+v; want %+v", got, object)
		}
		_, err := io.WriteString(w, "valid-artifact")
		return err
	}
	s.edges.VolumeRestoreVerify = func(_ context.Context, _ io.ReaderAt, _ int64, trust domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
		return service.VolumeRestoreArtifact{AppID: app, Fingerprint: trust.RecoveryKey, Volumes: []service.VolumeRestoreVolume{{ID: volume, Path: "/data"}}}, nil
	}
	s.restartWithReopenedStore()
	for _, test := range []struct {
		name, fingerprint string
		want              int
	}{
		{"different-valid-backup", "different-fingerprint", http.StatusConflict},
		{"recorded-backup", row.Fingerprint, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(httpapi.VolumeRestorePreviewRequest{
				BackupID: row.ID, InstallationID: "installation", SigningFingerprint: "signer", RecoveryKey: test.fingerprint,
				ReadCredentials: &httpapi.VolumeRestoreReadCredentials{AccessKey: "fixture-access", SecretKey: "fixture-secret"},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/volume-restore/preview", string(body), withToken(adminToken))
			if got.status != test.want {
				t.Fatalf("preview = %+v, want %d", got, test.want)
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
