//go:build installtest

package installtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	localVolumeDomain = "local-volume.example.test"
	addedVolumeDomain = "added-volume.example.test"
	volumeRevision    = "25001:25002 captured companion"
)

func TestAppVolumeRecoveryDrill(t *testing.T) {
	if os.Getenv("INSTALLTEST_RECOVERY_DRILL") != "1" {
		t.Skip("opt-in: see docs/development.md for the real Dashboard and disposable Docker requirements")
	}
	d := recoveryDrillDistro(t)
	control := installAppNode(t, d)
	source := substrate.Boot(t, d, DockerOK)
	dest := substrate.Boot(t, d, DockerOK)
	trustPantalan(t, source, "root", control.publicKey(t), false)
	if _, done := control.addNode(t, source, "app", "root", ""); done != "ready" {
		t.Fatalf("added App Node setup = %q", done)
	}
	nodes := control.addedNodes(t)
	if len(nodes) != 1 || nodes[0]["address"] != source.Addr() {
		t.Fatal("could not find the added App Node")
	}
	sourceID := nodes[0]["id"].(string)
	tlsFP := sh(t, control, "pantalan tls fingerprint")
	original := drillAPI{addr: control.Addr() + ":8443", token: control.token, client: pinned(tlsFP)}
	replacement := drillAPI{addr: dest.Addr() + ":8443", token: control.token, client: pinned(tlsFP)}

	var rejectUpload atomic.Bool
	var denied atomic.Int64
	cfg, reader, _ := recoveryStorageWithFault(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut || !rejectUpload.Load() {
			return false
		}
		denied.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return true
	}, control, dest)
	// Reload system trust after the bridge listener's CA was installed.
	sh(t, control, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, original)
	original.request(t, "PUT", "/api/v1/backup-destination", cfg, nil, 200)
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	kitJSON := sh(t, control, "pantalan installation-backup-keys set-recipient "+shellQuote(key.Recipient().String()))
	var kit service.RecoveryKit
	mustJSON(t, kitJSON, &kit)
	sh(t, control, "pantalan installation-backup-keys confirm "+shellQuote(kit.Revision))

	makeVolumeDrillRepo(t, control)
	var project struct{ ID string }
	mustJSON(t, original.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Volume drill"}, nil, 201), &project)
	create := func(name, nodeID, host string, node Node) volumeDrillApp {
		t.Helper()
		var app volumeDrillApp
		var created struct{ ID string }
		mustJSON(t, original.request(t, "POST", "/api/v1/apps", httpapi.CreateAppRequest{
			ProjectID: project.ID, NodeID: nodeID, Name: name, RepoURL: "/var/lib/pantalan/volume-drill-app", Port: 8080,
		}, nil, 201), &created)
		app = volumeDrillApp{id: created.ID, host: host, name: name, node: node}
		for _, mount := range []string{"/data", "/extra"} {
			original.request(t, "POST", app.path()+"/volumes", httpapi.AddVolumeRequest{Path: mount}, nil, 201)
		}
		original.request(t, "POST", app.path()+"/domains", map[string]string{"hostname": host, "certificate_authority": "none"}, nil, 201)
		original.deploy(t, app.path())
		app.exec(t, `umask 027; printf captured >/data/value; printf companion >/extra/value
			ln /data/value /data/hard; ln -s value /data/sym; mkdir -m 750 /data/sub
			dd if=/dev/zero of=/data/capacity bs=1M count=2 2>/dev/null`)
		app.assertRoute(t, volumeRevision)
		return app
	}
	local := create("local-volume", domain.FirstNodeID, localVolumeDomain, control)
	added := create("added-volume", sourceID, addedVolumeDomain, source)
	var old domain.InstallationBackup
	mustJSON(t, sh(t, control, "pantalan installation-backup create --s3"), &old)
	if old.CompletedAt == nil || old.ObjectKey == "" {
		t.Fatal("older Installation Backup was not confirmed off-Node")
	}

	browserSessions := map[string]*http.Cookie{
		original.addr: original.signIn(t, control, control.adminPassword),
	}
	browser := func(api drillAPI, app volumeDrillApp, phase string, args map[string]string) {
		t.Helper()
		opts := map[string]string{"origin": "https://" + api.addr, "phase": phase, "appID": app.id, "appName": app.name, "domain": app.host}
		for k, v := range args {
			opts[k] = v
		}
		browserRecovery(t, browserSessions[api.addr], opts)
	}
	keys := map[string]string{"key": key.String(), "installation": kit.InstallationID, "signing": kit.SigningFingerprint}
	status := func(api drillAPI, app volumeDrillApp) service.VolumeSetStatus {
		t.Helper()
		var out httpapi.VolumeRestoreStatus
		mustJSON(t, api.request(t, "GET", app.path()+"/volume-restore", nil, nil, 200), &out)
		return out.Set
	}
	preview := func(api drillAPI, app volumeDrillApp, req httpapi.VolumeRestorePreviewRequest, code int) string {
		t.Helper()
		return api.request(t, "POST", app.path()+"/volume-restore/preview", req, nil, code)
	}
	local.exec(t, "touch /data/hold-stop")
	started := time.Now().UTC().Format(time.RFC3339Nano)
	forced := waitVolumeBackup(t, original, local, startVolumeBackup(t, original, local), domain.VolumeBackupFailed)
	exits := sh(t, control, "docker events --filter event=die --filter container="+local.container(t)+
		" --format '{{index .Actor.Attributes \"exitCode\"}}' --since "+shellQuote(started)+" --until "+shellQuote(time.Now().UTC().Format(time.RFC3339Nano)))
	_, err = reader.HeadObject(t.Context(), &s3.HeadObjectInput{Bucket: aws.String(forced.Object.Bucket), Key: aws.String(forced.Object.Key)})
	var missing *s3types.NotFound
	if exits != "137" || forced.CapturedAt != nil || forced.StagedBytes != 0 || !errors.As(err, &missing) {
		t.Fatalf("forced shutdown: exit codes %q, capture time %v, staged %d, object read %v", exits, forced.CapturedAt, forced.StagedBytes, err)
	}
	local.assertRoute(t, volumeRevision)
	local.exec(t, "rm /data/hold-stop")
	t.Log("forced shutdown refused protection and restored prior serving")

	rejectUpload.Store(true)
	localBackup := waitVolumeBackup(t, original, local, startVolumeBackup(t, original, local), domain.VolumeBackupUnprotected)
	if localBackup.CapturedAt == nil || localBackup.StagedBytes == 0 || denied.Load() == 0 {
		t.Fatalf("upload failure did not reach the fault or retain encrypted staging: denied=%d, staged=%d", denied.Load(), localBackup.StagedBytes)
	}
	local.assertRoute(t, volumeRevision)
	startedBeforeRetry := sh(t, local.node, "docker inspect -f '{{.State.StartedAt}}' "+local.container(t))
	rejectUpload.Store(false)
	original.request(t, "POST", local.path()+"/volume-backups/"+localBackup.ID+"/retry", nil, nil, 202)
	localBackup = waitVolumeBackup(t, original, local, localBackup.ID, domain.VolumeBackupProtected)
	if sh(t, local.node, "docker inspect -f '{{.State.StartedAt}}' "+local.container(t)) != startedBeforeRetry {
		t.Fatal("retry restarted the original App")
	}
	localArtifact := retrieveRecoveryArtifact(t, reader, localBackup.Object.Key)
	t.Log("S3 denied upload after App resumed; retry protected the same capture without restarting it")

	localReq := httpapi.VolumeRestorePreviewRequest{BackupID: localBackup.ID, RecoveryKey: key.String(), InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint}
	wrong, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	bad := localReq
	bad.RecoveryKey = wrong.String()
	if out := preview(original, local, bad, 400); !strings.Contains(out, "wrong Recovery Key") {
		t.Fatalf("wrong Recovery Key rejection: %s", out)
	}
	bad = localReq
	last := "0"
	if strings.HasSuffix(kit.SigningFingerprint, last) {
		last = "1"
	}
	bad.SigningFingerprint = kit.SigningFingerprint[:len(kit.SigningFingerprint)-1] + last
	if out := preview(original, local, bad, 400); !strings.Contains(out, "trusted signing fingerprint") {
		t.Fatalf("untrusted signing fingerprint rejection: %s", out)
	}
	s3Writer := s3.New(reader.Options(), func(o *s3.Options) {
		o.Credentials = credentials.NewStaticCredentialsProvider(cfg["access_key"], cfg["secret_key"], "")
	})
	corrupt := localBackup.Object
	corrupt.Key += ".corrupt"
	corrupt.VersionID = ""
	localArtifact[len(localArtifact)/2] ^= 1
	if _, err := s3Writer.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(corrupt.Bucket), Key: aws.String(corrupt.Key), Body: bytes.NewReader(localArtifact)}); err != nil {
		t.Fatal("could not seed corrupted copy:", err)
	}
	bad = localReq
	bad.BackupID, bad.Object = "", &corrupt
	if out := preview(original, local, bad, 400); !strings.Contains(out, `"field":"artifact"`) {
		t.Fatalf("corrupted object rejection: %s", out)
	}
	local.assertRoute(t, volumeRevision)
	if status(original, local).ID != "" {
		t.Fatal("invalid artifacts created a restore checkpoint")
	}
	t.Log("wrong Recovery Key, untrusted fingerprint and corrupted S3 copy refused without replacing live data")

	// Hold the graceful stop so the controller can be killed after saving its checkpoint.
	local.exec(t, "rm /data/value /data/hard; printf accidental-loss >/data/later; printf later-companion >/extra/value; touch /data/hold-stop")
	var p service.VolumeRestorePreview
	mustJSON(t, preview(original, local, localReq, 200), &p)
	applyBody := httpapi.VolumeRestoreConfirmation{Confirmation: p.Confirmation, AppName: local.name}
	interruptVolumeRestore(t, control, original, local, applyBody, func() service.VolumeSetStatus { return status(original, local) })
	interrupted := status(original, local)
	if interrupted.Phase != service.VolumeSetStaging {
		t.Fatalf("interrupted restore checkpoint = %q, want staging", interrupted.Phase)
	}
	assertNoVolumeRoute(t, control, local.host)
	original.request(t, "POST", local.path()+"/deployments", nil, nil, 409)
	browser(original, local, "volume-reconcile", nil)
	assertNoVolumeRoute(t, control, local.host)
	if status(original, local).ID != "" {
		t.Fatal("reconciliation did not clear interrupted restore")
	}
	volumePath := local.volumePath(t, "/data")
	sh(t, control, "test ! -e "+shellQuote(volumePath+"/value")+" && test \"$(cat "+shellQuote(volumePath+"/later")+")\" = accidental-loss")
	sh(t, control, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, original)
	assertNoVolumeRoute(t, control, local.host)
	t.Log("controller interruption left a staging checkpoint; Dashboard reconciliation and another restart kept original files and the route closed")

	mustJSON(t, preview(original, local, localReq, 200), &p)
	first, second := local.volumePath(t, p.Volumes[0].Path), local.volumePath(t, p.Volumes[1].Path)
	oldFirst, oldSecond := sh(t, control, volumeDrillRead(first)), sh(t, control, volumeDrillRead(second))
	// Bind in the Node's namespace, inherited by the socket-started Volume
	// helper. The second directory keeps its inode but cannot be exchanged.
	mountpoint := shellQuote(second)
	sh(t, control, "mount --bind "+mountpoint+" "+mountpoint)
	got := original.request(t, "POST", local.path()+"/volume-restore", httpapi.VolumeRestoreConfirmation{
		Confirmation: p.Confirmation, AppName: local.name,
	}, nil, 409)
	if !strings.Contains(got, "device or resource busy") || status(original, local).Phase != service.VolumeSetSwitching ||
		sh(t, control, volumeDrillRead(first)) == oldFirst || sh(t, control, volumeDrillRead(second)) != oldSecond {
		t.Fatalf("restore did not interrupt after exactly one exchange: %s", got)
	}
	sh(t, control, "umount "+mountpoint+" && systemctl restart pantalan.service")
	awaitDrillDashboard(t, original)
	if status(original, local).Phase != service.VolumeSetSwitching {
		t.Fatal("restart did not preserve the interrupted switching checkpoint")
	}
	assertNoVolumeRoute(t, control, local.host)
	original.request(t, "POST", local.path()+"/deployments", nil, nil, 409)
	browser(original, local, "volume-reconcile", nil)
	if status(original, local).ID != "" || sh(t, control, volumeDrillRead(first)) != oldFirst ||
		sh(t, control, volumeDrillRead(second)) != oldSecond {
		t.Fatal("reconciliation did not restore the original complete Volume set")
	}
	assertNoVolumeRoute(t, control, local.host)
	t.Log("real second exchange failed after the first changed disk; restart held the mixed set offline and explicit reconciliation undid it")

	browser(original, local, "volume-restore", mergeDrillOptions(keys, map[string]string{"backupID": localBackup.ID}))
	sh(t, control, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, original)
	if selected := status(original, local); !selected.Restored || !selected.ActivationRequired {
		t.Fatalf("restart lost successful selection or the activation hold: %+v", selected)
	}
	assertNoVolumeRoute(t, control, local.host)
	browser(original, local, "volume-start", nil)
	local.assertRoute(t, volumeRevision)
	local.assertMetadataAndWrite(t)
	browser(original, local, "volume-rollback", nil)
	assertNoVolumeRoute(t, control, local.host)
	browser(original, local, "volume-start", nil)
	local.exec(t, `test ! -e /data/value; test "$(cat /data/later)" = accidental-loss; test ! -e /data/written`)
	browser(original, local, "volume-reselect", nil)
	browser(original, local, "volume-start", nil)
	local.assertRoute(t, volumeRevision)
	local.exec(t, `test "$(cat /data/written /extra/written)" = 25001:25002`)
	t.Log("Dashboard recovered accidental loss; rollback and re-selection kept both sets including post-restore non-root writes")

	remoteBackup := waitVolumeBackup(t, original, added, startVolumeBackup(t, original, added), domain.VolumeBackupProtected)
	if !remoteBackup.StartedAt.After(*old.CompletedAt) || remoteBackup.NodeID != sourceID || len(remoteBackup.Volumes) != 2 {
		t.Fatal("remote capture did not follow the older Installation Backup")
	}
	t.Log("added App Node protected both Volumes after the older Installation Backup")
	added.exec(t, "printf stale >/data/value")
	added.assertRoute(t, "25001:25002 stale companion")
	staleContainer := added.container(t)
	stopRecoveryNode(t, source)
	stopRecoveryNode(t, control.Node)
	remoteArtifact := retrieveRecoveryArtifact(t, reader, remoteBackup.Object.Key)
	t.Logf("retrieved added-Node capture after stopping both Node containers: %d bytes, SHA-256 %x", len(remoteArtifact), sha256.Sum256(remoteArtifact))
	install := retrieveRecoveryArtifact(t, reader, old.ObjectKey)
	putRecoveryInput(t, dest, "/tmp/drill.backup.b64", base64.StdEncoding.EncodeToString(install))
	putRecoveryInput(t, dest, "/tmp/drill.kit", kitJSON)
	putRecoveryInput(t, dest, "/tmp/drill.key", key.String()+"\n")
	sh(t, dest, "umask 077; base64 -d /tmp/drill.backup.b64 >/tmp/drill.backup; rm /tmp/drill.backup.b64")
	if r := (installer{}).run(t, dest, "--restore", "/tmp/drill.backup", "--recovery-kit", "/tmp/drill.kit", "--recovery-key", "/tmp/drill.key"); r.Code != 0 {
		t.Fatalf("restoring older Installation Backup exited %d", r.Code)
	}
	sh(t, dest, "rm /tmp/drill.backup /tmp/drill.kit /tmp/drill.key; printf '%s\\n' "+shellQuote("PANTALAN_PUBLIC_IP="+dest.Addr())+" >>/etc/pantalan/pantalan.env; systemctl restart pantalan.service")
	awaitDrillDashboard(t, replacement)
	browserSessions[replacement.addr] = replacement.signIn(t, dest, control.adminPassword)
	var history []domain.VolumeBackup
	mustJSON(t, replacement.request(t, "GET", added.path()+"/volume-backups", nil, nil, 200), &history)
	if len(history) != 0 {
		t.Fatal("older Installation Backup unexpectedly knew the newer Volume Backup")
	}
	assertNoVolumeRoute(t, dest, added.host)
	browser(replacement, added, "volume-activate", map[string]string{"publicIP": dest.Addr()})

	creds, err := reader.Options().Credentials.Retrieve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	remoteReq := httpapi.VolumeRestorePreviewRequest{
		Object: &remoteBackup.Object, RecoveryKey: key.String(), InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint,
		ReplacementNodeID: domain.FirstNodeID, ReadCredentials: &httpapi.BackupReadCredentials{AccessKey: creds.AccessKeyID, SecretKey: creds.SecretAccessKey},
	}
	preview(replacement, added, remoteReq, 400)
	remoteReq.FencedSourceNodeID = sourceID
	root := sh(t, dest, "docker info -f '{{.DockerRootDir}}'") + "/volumes"
	sh(t, dest, "mount -t tmpfs -o size=1m tmpfs "+shellQuote(root))
	if out := preview(replacement, added, remoteReq, 409); !strings.Contains(out, "Not enough space") {
		t.Fatalf("insufficient capacity was not explained: %s", out)
	}
	sh(t, dest, "umount "+shellQuote(root))
	volume := "pantalan-" + added.id + "-volume-" + remoteBackup.Volumes[0].ID
	sh(t, dest, "docker volume create "+volume)
	occupied := sh(t, dest, "docker volume inspect -f '{{.Mountpoint}}' "+volume)
	sh(t, dest, "echo do-not-overwrite >"+shellQuote(occupied+"/sentinel"))
	preview(replacement, added, remoteReq, 409)
	if sh(t, dest, "cat "+shellQuote(occupied+"/sentinel")) != "do-not-overwrite" {
		t.Fatal("replacement preview overwrote target data")
	}
	sh(t, dest, "docker volume rm "+volume)
	assertNoVolumeRoute(t, dest, added.host)
	t.Log("replacement refused missing fence, insufficient space and a nonempty target; sentinel and held route unchanged")

	var firstNode struct{ Name string }
	mustJSON(t, replacement.request(t, "GET", "/api/v1/nodes/"+domain.FirstNodeID, nil, nil, 200), &firstNode)
	browser(replacement, added, "volume-restore", mergeDrillOptions(keys, map[string]string{
		"object": remoteBackup.Object.Key, "version": remoteBackup.Object.VersionID, "endpoint": cfg["endpoint"], "bucket": cfg["bucket"], "region": cfg["region"],
		"target": firstNode.Name, "readKey": creds.AccessKeyID, "readSecret": creds.SecretAccessKey,
	}))
	sh(t, dest, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, replacement)
	selected := status(replacement, added)
	if selected.NodeID != domain.FirstNodeID || !selected.Restored || !selected.ActivationRequired || !slices.Contains(selected.FencedSourceNodeIDs, sourceID) {
		t.Fatalf("replacement restore did not persist selection and authorization hold: %+v", selected)
	}
	assertNoVolumeRoute(t, dest, added.host)
	replacement.request(t, "POST", added.path()+"/deployments", nil, nil, 409)
	sh(t, dest, "printf '%s\\n' "+shellQuote(source.Addr()+" "+added.host)+" >>/etc/hosts")
	browser(replacement, added, "volume-dns-mismatch", nil)
	makeVolumeDrillRepo(t, dest)
	browser(replacement, added, "volume-deploy", nil)
	restored := added
	restored.node = dest
	restored.assertRoute(t, volumeRevision)
	restored.assertMetadataAndWrite(t)
	assertNoVolumeRoute(t, dest, local.host)
	rewriteDrillDNS(t, dest, added.host, dest.Addr())
	browser(replacement, added, "volume-dns", nil)
	awaitRecovery(t, "the Domain resolves and serves only on the replacement", func() bool {
		r := dest.Run(t, Cmd{Script: "curl --noproxy '*' -fsS --max-time 5 http://" + added.host + "/cgi-bin/data"})
		return r.Code == 0 && strings.TrimSpace(r.Stdout) == volumeRevision
	})
	t.Log("Dashboard restored a newer exact object with independent read credentials; manual approval and Deployment restored non-root service after the restart hold; manual DNS matched only after cutover")

	if _, err := docker(t.Context(), nil, "start", source.(*container).name); err != nil {
		t.Fatal(err)
	}
	// The agent still targets the stopped controller. Let boot finish loading
	// firewall rules, then fence HTTP before pointing it at the replacement.
	awaitRecovery(t, "the fenced Node boots", func() bool {
		r := source.Run(t, Cmd{Script: "systemctl is-system-running"})
		state := strings.TrimSpace(r.Stdout)
		return state == "running" || state == "degraded"
	})
	const httpFence = "INPUT ! -i lo -p tcp --dport 80 -j DROP"
	sh(t, source, `set -e
		iptables -I `+httpFence+`
		sed -i `+shellQuote("s/^server=.*/server="+replacement.addr+"/")+` /etc/pantalan/agent.conf
		systemctl restart pantalan-agent.service`)
	awaitRecovery(t, "the stale source agent reconnects", func() bool {
		return slices.ContainsFunc(replacement.checklist(t).Inventory.Nodes, func(n service.RecoveryNodeInspection) bool {
			return n.NodeID == sourceID && n.Status == service.RecoveryAvailable
		})
	})
	assertNoVolumeRoute(t, source, added.host)
	if added.container(t) != staleContainer || sh(t, source, "cat "+shellQuote(added.volumePath(t, "/data")+"/value")) != "stale" {
		t.Fatal("reconnection changed the fenced container identity or data")
	}
	sourceIP, err := docker(t.Context(), nil, "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", source.(*container).name)
	if err != nil {
		t.Fatal(err)
	}
	sh(t, source, "iptables -C "+httpFence)
	if r := dest.Run(t, Cmd{Script: "curl --noproxy '*' -sS --max-time 2 -o /dev/null -H " + shellQuote("Host: "+added.host) + " http://" + strings.TrimSpace(sourceIP) + "/"}); r.Code != 28 {
		t.Fatalf("the old Node's HTTP fence did not drop external traffic: %d", r.Code)
	}
	restored.assertRoute(t, volumeRevision)
	assertNoVolumeRoute(t, dest, local.host)
	t.Log("fenced agent reconnected without adopting stale data or publishing the old route; only authorized App serves on replacement")
}

func mergeDrillOptions(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func startVolumeBackup(t *testing.T, api drillAPI, app volumeDrillApp) string {
	t.Helper()
	var b domain.VolumeBackup
	mustJSON(t, api.request(t, "POST", app.path()+"/volume-backups", httpapi.VolumeBackupRequest{AllowDowntime: true}, nil, 202), &b)
	return b.ID
}

func waitVolumeBackup(t *testing.T, api drillAPI, app volumeDrillApp, id string, want domain.VolumeBackupStatus) domain.VolumeBackup {
	t.Helper()
	var b domain.VolumeBackup
	awaitRecovery(t, "Volume Backup "+string(want), func() bool {
		mustJSON(t, api.request(t, "GET", app.path()+"/volume-backups/"+id, nil, nil, 200), &b)
		if b.Status == domain.VolumeBackupRunning || b.Phase == domain.VolumeBackupCleaning {
			return false
		}
		if b.Status != want {
			t.Fatalf("Volume Backup = %s, want %s: %s (%s; %s)", b.Status, want, b.Error, b.RecoveryError, b.CleanupError)
		}
		return true
	})
	return b
}

func interruptVolumeRestore(t *testing.T, control Node, api drillAPI, app volumeDrillApp, body httpapi.VolumeRestoreConfirmation, status func() service.VolumeSetStatus) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+api.addr+app.path()+"/volume-restore", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	go func() {
		client := *api.client
		client.Timeout = 0
		response, err := client.Do(req)
		if response != nil {
			response.Body.Close()
		}
		done <- err
	}()
	awaitRecovery(t, "the running restore saves its staging checkpoint", func() bool {
		select {
		case err := <-done:
			t.Fatalf("restore ended before interruption: %v", err)
		default:
		}
		return status().Phase == service.VolumeSetStaging
	})
	sh(t, control, "systemctl kill --signal=KILL pantalan.service; systemctl restart pantalan.service")
	if err := <-done; err == nil {
		t.Fatal("interrupted restore returned a response")
	}
	awaitDrillDashboard(t, api)
}

func volumeDrillRead(path string) string {
	file := shellQuote(path + "/value")
	return "if test -f " + file + "; then cat " + file + "; else printf '(missing)'; fi"
}

func awaitDrillDashboard(t *testing.T, api drillAPI) {
	t.Helper()
	awaitRecovery(t, "Pantalan Dashboard after restart", func() bool {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+api.addr+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := api.client.Do(req)
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
}

func stopRecoveryNode(t *testing.T, n Node) {
	t.Helper()
	if _, err := docker(t.Context(), nil, "stop", "--time", "10", n.(*container).name); err != nil {
		t.Fatal(err)
	}
}

func rewriteDrillDNS(t *testing.T, dest Node, host, ip string) {
	t.Helper()
	sh(t, dest, `set -e
		awk -v host=`+shellQuote(host)+` '$2 != host' /etc/hosts >/tmp/drill.hosts
		printf '%s\n' `+shellQuote(ip+" "+host)+` >>/tmp/drill.hosts
		cat /tmp/drill.hosts >/etc/hosts
		rm /tmp/drill.hosts`)
}

type volumeDrillApp struct {
	id, host, name string
	node           Node
}

func (a volumeDrillApp) path() string { return "/api/v1/apps/" + a.id }

func (a volumeDrillApp) container(t *testing.T) string {
	t.Helper()
	id := sh(t, a.node, "docker ps -aq --filter label=pantalan.app="+a.id)
	if id == "" || strings.Contains(id, "\n") {
		t.Fatalf("expected one %s container, got %q", a.name, id)
	}
	return id
}

func (a volumeDrillApp) volumePath(t *testing.T, target string) string {
	t.Helper()
	format := `{{range .Mounts}}{{if eq .Destination "` + target + `"}}{{.Source}}{{end}}{{end}}`
	path := sh(t, a.node, "docker inspect -f "+shellQuote(format)+" "+a.container(t))
	if path == "" {
		t.Fatalf("no %s mount on %s", target, a.name)
	}
	return path
}

func (a volumeDrillApp) exec(t *testing.T, script string) string {
	t.Helper()
	return sh(t, a.node, "docker exec "+a.container(t)+" sh -ec "+shellQuote(script))
}

func (a volumeDrillApp) assertRoute(t *testing.T, want string) {
	t.Helper()
	awaitRecovery(t, "routed data for "+a.host, func() bool {
		r := a.node.Run(t, Cmd{Script: "curl -fsS --max-time 5 -H " + shellQuote("Host: "+a.host) + " http://127.0.0.1/cgi-bin/data"})
		return r.Code == 0 && strings.TrimSpace(r.Stdout) == want
	})
}

func assertNoVolumeRoute(t *testing.T, n Node, host string) {
	t.Helper()
	if code := sh(t, n, "curl --max-time 5 -sS -o /dev/null -w '%{http_code}' -H "+shellQuote("Host: "+host)+" http://127.0.0.1/"); code != "404" {
		t.Fatalf("held Domain %s answered HTTP %s, want 404", host, code)
	}
}

func (a volumeDrillApp) assertMetadataAndWrite(t *testing.T) {
	t.Helper()
	a.exec(t, `test "$(id -u):$(id -g)" = 25001:25002
		test "$(stat -c '%u:%g %a %h' /data/value)" = '25001:25002 640 2'
		test "$(stat -c '%u:%g %a' /data/sub)" = '25001:25002 750'
		test "$(stat -c '%u:%g %a' /extra/value)" = '25001:25002 640'
		test "$(stat -c '%i' /data/value)" = "$(stat -c '%i' /data/hard)"
		test "$(readlink /data/sym)" = value
		test "$(cat /data/sym /data/hard /extra/value)" = capturedcapturedcompanion`)
	if got := sh(t, a.node, "curl -fsS --max-time 5 -H "+shellQuote("Host: "+a.host)+" http://127.0.0.1/cgi-bin/write"); got != "25001:25002" {
		t.Fatalf("non-root HTTP write returned %q", got)
	}
	a.exec(t, `test "$(cat /data/written /extra/written)" = 25001:25002
		test "$(stat -c '%u:%g %a' /data/written)" = '25001:25002 600'
		test "$(stat -c '%u:%g %a' /extra/written)" = '25001:25002 600'`)
}

func makeVolumeDrillRepo(t *testing.T, n Node) {
	t.Helper()
	const repo = "/var/lib/pantalan/volume-drill-app"
	sh(t, n, "install -d -o pantalan -g pantalan "+repo)
	putRecoveryInput(t, n, repo+"/Dockerfile", `FROM busybox@sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4
RUN mkdir -p /www/cgi-bin /data /extra && chown 25001:25002 /data /extra
COPY entry data write /fixture/
RUN chmod 755 /fixture/* && mv /fixture/data /fixture/write /www/cgi-bin/
USER 25001:25002
CMD ["/fixture/entry"]
`)
	putRecoveryInput(t, n, repo+"/entry", `#!/bin/sh
httpd -f -p 8080 -h /www &
server=$!
trap 'if [ ! -e /data/hold-stop ]; then kill "$server"; exit 0; fi' TERM
while kill -0 "$server" 2>/dev/null; do sleep 0.1 & wait "$!"; done
`)
	putRecoveryInput(t, n, repo+"/data", `#!/bin/sh
printf 'Content-Type: text/plain\r\n\r\n%s:%s %s %s\n' "$(id -u)" "$(id -g)" "$(cat /data/sym 2>/dev/null)" "$(cat /extra/value 2>/dev/null)"
`)
	putRecoveryInput(t, n, repo+"/write", `#!/bin/sh
set -e
umask 077
printf %s "$(id -u):" >/data/written
printf %s "$(id -g)" >/extra/written
printf 'Content-Type: text/plain\r\n\r\n%s:%s\n' "$(id -u)" "$(id -g)"
`)
	sh(t, n, "chown -R pantalan:pantalan "+repo+"; runuser -u pantalan -- sh -ec "+shellQuote("cd "+repo+"; git init -q -b main; git add .; git -c user.name=drill -c user.email=drill@example.test commit -qm app"))
}
