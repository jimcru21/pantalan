package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/pantalan"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *seam) enterRecovery(generation string) {
	s.t.Helper()
	s.stop()
	_ = s.scheduler.take() // the old process's in-memory queue is gone
	if err := s.store.BeginRecovery(s.t.Context(), generation); err != nil {
		s.t.Fatal(err)
	}
	s.edges.RecoveryMode = true
	s.edges.RecoveryInventory = s.runtime.observedRecovery
	added := s.edges.AppNodeDocker
	s.edges.AppNodeDocker = func(id, socket string) pantalan.AppNodeDocker {
		d := added(id, socket)
		d.RecoveryInventory = s.appNode(id).observedRecovery
		return d
	}
	s.startAfterRestart()
}

func (r *fakeRuntime) observedRecovery(_ context.Context) (domain.RecoveryInventory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var i domain.RecoveryInventory
	for _, c := range r.containers {
		state := "running"
		if c.exited {
			state = "exited"
		}
		i.Containers = append(i.Containers, domain.RecoveryContainer{
			ID: c.id, Name: c.name, State: state,
			AppID: c.labels[domain.AppLabel], DeploymentID: c.labels[domain.DeploymentLabel], DatabaseID: c.labels[domain.DatabaseLabel],
		})
	}
	for name := range r.volumes {
		i.Volumes = append(i.Volumes, name)
	}
	return i, nil
}

func (s *seam) recoveryAction(want int, action, id, token string) {
	s.t.Helper()
	body, err := json.Marshal(service.RecoveryDecision{Action: action, ID: id, Token: token})
	if err != nil {
		s.t.Fatal(err)
	}
	got := s.do(http.MethodPost, "/api/v1/recovery/actions", string(body), withToken(adminToken))
	if got.status != want {
		s.t.Fatalf("%s: %d %s, want %d", action, got.status, got.body, want)
	}
}

func (s *seam) recoveryChecklist() service.RecoveryChecklist {
	s.t.Helper()
	got := s.get("/api/v1/recovery", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("checklist: %d %s", got.status, got.body)
	}
	return decode[struct {
		Checklist service.RecoveryChecklist `json:"checklist"`
	}](s.t, got).Checklist
}

func TestRecoveryModeProtectsSurvivorsAndReleasesOnlyResolvedApps(t *testing.T) {
	s := newSeam(t, withProxy())
	revision := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "current revision") }))
	defer revision.Close()
	s.runtime.listenAt(strings.TrimPrefix(revision.URL, "http://"))
	password := s.adminPassword()
	oldSession := sessionCookie(t, s.signIn("alice", password)).Value
	exact := s.createPrivateApp("exact")
	s.mustAddDomain(exact, "exact.example.test")
	exactDep := s.deployNow(exact, "v1")
	exactID := s.liveContainer(exact)
	newer := s.createPrivateApp("newer")
	s.mustAddDomain(newer, "newer.example.test")
	s.deployNow(newer, "snapshot")
	newerDef, err := s.store.GetApp(t.Context(), newer)
	if err != nil {
		t.Fatal(err)
	}
	newerContainer, err := s.runtime.Start(t.Context(), service.ContainerSpec{
		Name: "pantalan-" + newer + "-newer", Network: "pantalan-" + newerDef.ProjectID, Image: "after-capture", Port: 8080,
		Labels: map[string]string{domain.AppLabel: newer, domain.DeploymentLabel: "newer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	missing := s.createPrivateApp("missing")
	s.mustAddDomain(missing, "missing.example.test")
	pending := s.deploy(missing, "old-queue")
	volumeApp := s.createPrivateApp("volume")
	volume := s.mustAddVolume(volumeApp, "/uploads")
	offlineNode, secret := s.addAppNode()
	offlineApp := s.createPrivateApp("offline")
	if err := s.store.SetAppNode(t.Context(), offlineApp, offlineNode); err != nil {
		t.Fatal(err)
	}
	unreachable, _ := s.addAppNode()
	unreachableApp := s.createPrivateApp("unreachable")
	if err := s.store.SetAppNode(t.Context(), unreachableApp, unreachable); err != nil {
		t.Fatal(err)
	}

	s.enterRecovery("fixture")
	assertProxy := func(host string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.proxy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
		if w.Code != want || want == http.StatusOK && w.Body.String() != "current revision" {
			t.Fatalf("%s: %d %q, want %d", host, w.Code, w.Body.String(), want)
		}
	}
	assertProxy("exact.example.test", http.StatusNotFound)
	assertProxy("newer.example.test", http.StatusNotFound)
	if got := s.get("/api/v1/recovery", withSession(oldSession)); got.status != http.StatusUnauthorized {
		t.Fatalf("copied session: %d %s", got.status, got.body)
	}
	newSession := sessionCookie(t, s.signIn("alice", password)).Value
	if got := s.get("/api/v1/recovery", withSession(newSession)); got.status != http.StatusOK {
		t.Fatalf("restored Admin: %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps/"+missing+"/deployments/"+pending, withToken(adminToken)); decodeDeployment(t, "interrupted Deployment", got, http.StatusOK).Status != "failed" {
		t.Fatalf("queued operation replayed: %s", got.body)
	}
	for _, path := range []string{"/webhooks/github", "/api/v1/nodes/" + offlineNode + "/refresh", "/api/v1/upgrade"} {
		if got := s.do(http.MethodPost, path, "{}", withToken(adminToken)); got.status != http.StatusConflict {
			t.Errorf("%s bypass: %d %s", path, got.status, got.body)
		}
	}
	before := s.recoveryChecklist().Inventory
	if !slices.ContainsFunc(before.Apps, func(a service.RecoveryAppInspection) bool {
		return a.AppID == newer && a.Status == service.RecoveryConflict
	}) ||
		!slices.ContainsFunc(before.Apps, func(a service.RecoveryAppInspection) bool {
			return a.AppID == unreachableApp && a.Status == service.RecoveryUnreachable && a.NodeID == unreachable
		}) {
		t.Fatalf("workload discrepancies not reported: %+v", before.Apps)
	}
	agent := s.startNodeAgent(secret, "replacement-address", running("previous-release"))
	agent.waitConnectedAs("previous-release")
	if got := s.get("/api/v1/nodes/"+offlineNode, withToken(adminToken)); got.status != http.StatusOK || strings.Contains(got.body, "replacement-address") {
		t.Fatalf("reconnect rewrote a restored registration: %d %s", got.status, got.body)
	}
	s.recoveryAction(http.StatusConflict, "activate", "", "")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "acknowledge-node", unreachable, "")
	s.recoveryAction(http.StatusConflict, "adopt-app", newer, newerContainer.ID)
	s.recoveryAction(http.StatusNoContent, "adopt-app", exact, exactID)
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	assertProxy("exact.example.test", http.StatusOK)
	assertProxy("newer.example.test", http.StatusNotFound)
	if got := s.deploymentStatus(exact, exactDep); got != "live" {
		t.Fatalf("surviving Deployment = %s", got)
	}
	s.recoveryAction(http.StatusConflict, "deploy-stateless", volumeApp, "")
	s.recoveryAction(http.StatusConflict, "accept-empty-volumes", volumeApp, "wrong-volume")
	if got := s.do(http.MethodPost, "/api/v1/apps/"+volumeApp+"/deployments", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("missing Volume bypass: %d %s", got.status, got.body)
	}
	s.recoveryAction(http.StatusNoContent, "deploy-stateless", missing, "")
	newDep := s.deployNow(missing, "manual")
	if got := s.deploymentStatus(missing, newDep); got != "live" {
		t.Fatalf("manual Deployment = %s", got)
	}
	assertProxy("missing.example.test", http.StatusOK)

	s.stop()
	if err := s.store.BeginRecovery(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	s.startAfterRestart()
	assertProxy("exact.example.test", http.StatusOK)
	assertProxy("missing.example.test", http.StatusOK)
	assertProxy("newer.example.test", http.StatusNotFound)
	if got := s.recoveryChecklist(); !got.State.Activated || got.State.Complete || got.State.Resolution(domain.RecoveryNodePrefix, unreachable) != service.RecoveryAcknowledged {
		t.Fatalf("partial activation lost: %+v", got.State)
	}
	if got := s.get("/api/v1/recovery", withSession(newSession)); got.status != http.StatusOK {
		t.Fatalf("new session was lost on recovery restart: %d", got.status)
	}
	s.recoveryAction(http.StatusNoContent, "accept-empty-volumes", volumeApp, volume)
	withVolume := s.deployNow(volumeApp, "data-reviewed")
	if got := s.deploymentStatus(volumeApp, withVolume); got != "live" {
		t.Fatalf("explicit Volume deployment = %s", got)
	}
	if running, err := s.runtime.Running(t.Context(), newerContainer.ID); err != nil || !running {
		t.Fatalf("newer workload changed: %t %v", running, err)
	}
}

func TestLocalRecoveryReconcilesMixedAgentsWithoutReleasingUnreviewedNodes(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	const reason = "local-recovery: 20261229T000000.000000000Z-v1.2.0"
	s.upgrader.suspended = reason

	mixed, secret := s.addBuildNode()
	offline, offlineSecret := s.addAppNode()
	protected := s.createPrivateApp("protected")
	if err := s.store.SetAppNode(t.Context(), protected, offline); err != nil {
		t.Fatal(err)
	}
	s.enterRecovery("local-upgrade-rollback")
	if n := s.onlyNotification("Local recovery"); !strings.Contains(n.Message, reason) {
		t.Fatalf("recovery Notification lost its reason: %+v", n)
	}
	agent := s.startNodeAgent(secret, "build", running("v1.3.0"))
	agent.waitConnectedAs("v1.3.0")
	got := s.get("/api/v1/recovery", withToken(adminToken))
	if !strings.Contains(got.body, `"agent_release":"v1.3.0"`) || !strings.Contains(got.body, `"restored_release":"v1.2.0"`) {
		t.Errorf("mixed agent not reported: %s", got.body)
	}
	s.recoveryAction(http.StatusConflict, "activate", "", "")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	s.recoveryAction(http.StatusNoContent, "reconcile-node-agent", mixed, "v1.3.0")
	agent.waitConnectedAs(pantalanVersion)
	s.recoveryAction(http.StatusNoContent, "acknowledge-node", offline, "")
	s.recoveryAction(http.StatusNoContent, "complete", "", "")
	if state := s.recoveryChecklist().State; !state.PartiallyComplete || state.Complete {
		t.Fatalf("acknowledging the Node fully completed recovery: %+v", state)
	}

	s.restart()
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "" {
		t.Fatalf("Recovery Mode requested an Upgrade after restart: %q", req)
	}
	if got := s.get("/api/v1/upgrade", withToken(adminToken)); !strings.Contains(got.body, reason) {
		t.Fatalf("local suspension was lost: %s", got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/upgrade/automatic/resume", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("resumption before full reconciliation = %d %s", got.status, got.body)
	}
	s.reconnected(mixed, agent)
	reconnected := s.startNodeAgent(offlineSecret, "app")
	reconnected.waitConnectedAs(pantalanVersion)
	s.recoveryAction(http.StatusConflict, "adopt-app", protected, "")
	if got := s.do(http.MethodPost, "/api/v1/apps/"+protected+"/deployments", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("a reconnected but held App could deploy: %d %s", got.status, got.body)
	}
	s.recoveryAction(http.StatusNoContent, "reconcile-node-agent", offline, pantalanVersion)
	s.recoveryAction(http.StatusNoContent, "adopt-app", protected, "")
	s.recoveryAction(http.StatusNoContent, "complete", "", "")
	if state := s.recoveryChecklist().State; !state.Complete {
		t.Fatalf("the reviewed reconnected Node did not complete recovery: %+v", state)
	}
	s.stop()
	s.edges.RecoveryMode = false // recovery-boot retires the handoff after full completion
	s.startAfterRestart()
	s.github.publish("v1.3.0")
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "" {
		t.Fatalf("completed recovery resumed automatic Upgrades: %q", req)
	}
	if got := s.do(http.MethodPost, "/api/v1/upgrade/automatic/resume", `{"reason":"`+reason+`"}`, withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("resumption after recovery = %d %s", got.status, got.body)
	}
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "v1.3.0" {
		t.Fatalf("the next eligible daily check after resumption requested %q", req)
	}
}

func TestRecoveryModeRequiresExplicitPersistentDatabaseDataDecision(t *testing.T) {
	s := newSeam(t)
	db := s.createDatabase("postgres")
	s.waitForDatabase(db)
	blocked := s.runningDatabaseID("unreviewed")
	redis := s.runningRedis(persistenceOff...)
	if err := s.runtime.Remove(t.Context(), domain.DatabaseContainerPrefix+redis); err != nil {
		t.Fatal(err)
	}
	name := domain.DatabaseContainerPrefix + db
	if err := s.runtime.Remove(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if err := s.runtime.RemoveVolume(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	s.enterRecovery("database-fixture")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	s.recoveryAction(http.StatusNoContent, "recreate-ephemeral", redis, "")
	if i, err := s.runtime.observedRecovery(t.Context()); err != nil || slices.Contains(i.Volumes, domain.DatabaseContainerPrefix+redis) {
		t.Fatalf("recreated ephemeral Redis with persistent storage: %+v %v", i, err)
	}
	s.recoveryAction(http.StatusNoContent, "acknowledge-database", db, "")
	s.recoveryAction(http.StatusConflict, "recreate-ephemeral", db, "")
	s.recoveryAction(http.StatusConflict, "restore-database-data", db, "")
	if got := s.do(http.MethodPost, "/api/v1/databases/"+db+"/start", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("ordinary Database start bypassed review: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/databases/"+db+"/backups/restore-s3", "{}", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("S3 restore bypassed Recovery Mode: %d %s", got.status, got.body)
	}
	s.runtime.writeVolume(name, "restored from external backup")
	s.recoveryAction(http.StatusConflict, "accept-empty-database", db, "")
	s.recoveryAction(http.StatusNoContent, "restore-database-data", db, "")
	if got := s.runtime.volume(name); got != "restored from external backup" {
		t.Fatalf("restored data overwritten: %q", got)
	}
	matched := false
	for _, entry := range s.recoveryChecklist().Inventory.Databases {
		if entry.DatabaseID == db && len(entry.Observed) == 1 {
			s.recoveryAction(http.StatusNoContent, "adopt-database", db, entry.Observed[0].ID)
			matched = true
		}
	}
	if !matched {
		t.Fatal("explicitly started Database is not in the live inventory")
	}
	s.publicIP.set("192.0.2.47")
	if got := s.do(http.MethodPost, "/api/v1/recovery/actions", `{"action":"confirm-public-ip","public_ip":"192.0.2.47"}`, withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("confirm replacement Public IP: %d %s", got.status, got.body)
	}
	s.recoveryAction(http.StatusNoContent, "acknowledge-database", blocked, "")
	s.recoveryAction(http.StatusNoContent, "acknowledge-database", redis, "")
	s.recoveryAction(http.StatusNoContent, "complete", "", "")
	if state := s.recoveryChecklist().State; state.Complete || !state.PartiallyComplete {
		t.Fatalf("acknowledged Databases were released by partial completion: %+v", state)
	}
	s.stop()
	if err := s.store.BeginRecovery(t.Context(), "database-fixture"); err != nil {
		t.Fatal(err)
	}
	s.startAfterRestart()
	tick(s.backupTicks)
	for id, want := range map[string]bool{db: true, blocked: false} {
		got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
		rows := decode[[]domain.Backup](t, got)
		scheduled := len(rows) == 1 && rows[0].Kind == domain.BackupScheduled && rows[0].State == domain.BackupDone
		if want && !scheduled || !want && len(rows) != 0 {
			t.Errorf("scheduled Backups after partial completion for Database %s: %s", id, got.body)
		}
	}
	if got := s.do(http.MethodPost, "/api/v1/databases/"+blocked+"/backups", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("manual Backup bypassed hold: %d %s", got.status, got.body)
	}
}

func TestRecoveryModeManualBuildUsesReconnectedBuildNode(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	app := s.createPrivateApp("missing-git-app")
	s.enterRecovery("build-fixture")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	s.recoveryAction(http.StatusNoContent, "deploy-stateless", app, "")
	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/deployments", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("an unavailable Build Node fell back to the App Node: %d %s", got.status, got.body)
	}
	s.reconnected(id, agent)
	dep := s.deployNow(app, "v2")
	if status := s.deploymentStatus(app, dep); status != "live" || !strings.Contains(s.plainLog(app, dep), "building on the Build Node") {
		t.Fatalf("manual Git Deployment = %s: %s", status, s.plainLog(app, dep))
	}
}

func TestRecoveryModeDoesNotExposeOriginCAWithoutApprovedCertificate(t *testing.T) {
	s := newSeam(t, withProxy())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "Cloudflare-only app")
	}))
	defer upstream.Close()
	s.runtime.listenAt(strings.TrimPrefix(upstream.URL, "http://"))
	app := s.createPrivateApp("origin-app")
	const host = "origin.example.test"
	if err := s.store.AddDomain(t.Context(), app, domain.Domain{Hostname: host, Enabled: true, CertificateAuthority: domain.AuthorityCloudflareOriginCA}); err != nil {
		t.Fatal(err)
	}
	s.deployNow(app, "v1")
	container := s.liveContainer(app)
	s.enterRecovery("origin-fixture")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "adopt-app", app, container)
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	got := httptest.NewRecorder()
	s.proxy.ServeHTTP(got, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
	if got.Code != http.StatusNotFound {
		t.Fatalf("unapproved Origin CA route = %d %q", got.Code, got.Body.String())
	}
}

func TestRecoveryModeRepairsOnlyAnExistingCloudflareConnection(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("replacement")
	app := s.createPrivateApp("managed")
	if err := s.store.AddDomain(t.Context(), app, domain.Domain{Hostname: "app.example.com", Enabled: true, CertificateAuthority: domain.AuthorityNone}); err != nil {
		t.Fatal(err)
	}
	s.publicIP.set("192.0.2.47")
	s.enterRecovery("cloudflare-fixture")
	check := func() response {
		return s.do(http.MethodPost, "/api/v1/cloudflare-connection/check", `{"token":"replacement"}`, withToken(adminToken))
	}
	if err := s.store.SaveCloudflareConnection(t.Context(), domain.CloudflareConnection{Token: "revoked", Zones: aliceZones}); err != nil {
		t.Fatal(err)
	}
	if check().status != http.StatusConflict || s.saveCloudflareToken("replacement").status != http.StatusConflict {
		t.Fatal("allowed provider access before activation")
	}
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	if check().status != http.StatusOK || s.saveCloudflareToken("invalid").status != http.StatusBadRequest {
		t.Fatal("replacement bypassed token validation")
	}
	if c, err := s.store.CloudflareConnection(t.Context()); err != nil || c.Token != "revoked" {
		t.Fatal("checking or refusing a token replaced the restored credential")
	}
	if got := s.saveCloudflareToken("replacement"); got.status != http.StatusOK || strings.Contains(got.body, "replacement") {
		t.Fatal("failed to replace the token privately")
	}
	if c, err := s.store.CloudflareConnection(t.Context()); err != nil || c.Token != "replacement" {
		t.Fatal("new credential not saved")
	}
	if len(s.cloudflare.recordsNow()) != 0 {
		t.Fatal("replacing credentials published DNS without review")
	}
	if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatal("removal must remain blocked")
	}
	if err := s.store.DeleteCloudflareConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.saveCloudflareToken("replacement").status != http.StatusConflict {
		t.Fatal("allowed a new connection during recovery")
	}
}

func TestRecoveryModeCompletesOnlyWithConfirmedReplacementAddress(t *testing.T) {
	s := newSeam(t)
	s.enterRecovery("complete-fixture")
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	s.recoveryAction(http.StatusConflict, "complete", "", "")
	got := s.do(http.MethodPost, "/api/v1/recovery/actions", `{"action":"confirm-public-ip","public_ip":"192.0.2.47"}`, withToken(adminToken))
	if got.status != http.StatusNoContent {
		t.Fatalf("confirm replacement Public IP: %d %s", got.status, got.body)
	}
	s.publicIP.set("192.0.2.48")
	s.recoveryAction(http.StatusConflict, "complete", "", "")
	s.publicIP.set("192.0.2.47")
	s.recoveryAction(http.StatusNoContent, "complete", "", "")
	if state := s.recoveryChecklist().State; !state.Complete {
		t.Fatalf("completion not recorded: %+v", state)
	}
}
