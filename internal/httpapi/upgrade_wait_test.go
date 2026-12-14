package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An Upgrade restarts Pantalan, so it first waits until no Deployment is
// building or starting and no Backup or restore runs; Deployments
// started meanwhile queue behind it and go on after the restart.

type upgradeWork struct {
	Builds   int `json:"builds"`
	Backups  int `json:"backups"`
	Restores int `json:"restores"`
}

type upgradeWait struct {
	State      string       `json:"state"`
	WaitingFor *upgradeWork `json:"waiting_for"`
}

// findRelease publishes release and checks for it, so an Upgrade goes to it.
func (s *seam) findRelease(release string) {
	s.t.Helper()
	s.github.publish(release)
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
}

// requestUpgrade POSTs an Upgrade and wants it to wait for want.
func (s *seam) requestUpgradeWaitingFor(want upgradeWork) {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))
	if w := decode[upgradeWait](s.t, got); got.status != http.StatusAccepted || w.State != "waiting" || w.WaitingFor == nil || *w.WaitingFor != want {
		s.t.Fatalf("POST /api/v1/upgrade = %d %s, want 202 waiting for %+v", got.status, got.body, want)
	}
	if w := decode[upgradeWait](s.t, s.get("/api/v1/upgrade", withToken(adminToken))); w.State != "waiting" || w.WaitingFor == nil || *w.WaitingFor != want {
		s.t.Errorf("GET /api/v1/upgrade = %+v, want waiting for %+v", w, want)
	}
	if req := s.requestedUpgrade(); req != "" {
		s.t.Errorf("while the Upgrade waits, the request file holds %q, want none", req)
	}
}

// waitForUpgradeRequest waits up to 5s for the request file to hold
// release, and wants the Upgrade running.
func (s *seam) waitForUpgradeRequest(release string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); s.requestedUpgrade() != release+"\n"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("the request file holds %q after 5s, want %s", s.requestedUpgrade(), release)
		}
	}
	if w := decode[upgradeWait](s.t, s.get("/api/v1/upgrade", withToken(adminToken))); w.State != "running" || w.WaitingFor != nil {
		s.t.Errorf("once the request is written, the Upgrade state = %+v, want running", w)
	}
}

func TestAnUpgradeWaitsForTheBuildRunning(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	build := s.builder.hold()
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	build.started(t)

	s.requestUpgradeWaitingFor(upgradeWork{Builds: 1})
	if got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("a second POST /api/v1/upgrade while one waits = %d %s, want 409", got.status, got.body)
	}

	build.finish()
	<-deployed
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
	s.waitForUpgradeRequest("v1.3.0")
}

func TestAnUpgradeWaitsForTheBackupRunning(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	id := s.runningDatabaseID("main")
	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	<-held.logs

	s.requestUpgradeWaitingFor(upgradeWork{Backups: 1})

	held.finish()
	if listed := s.waitForBackup(id, backup); !strings.Contains(listed.body, `"state":"done"`) {
		t.Errorf("GET backups = %s, want the Backup done", listed.body)
	}
	s.waitForUpgradeRequest("v1.3.0")
}

func TestAnUpgradeWaitsForTheRestoreRunning(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	held := s.runtime.holdStreams()
	s.restore(id, old)
	<-held.logs

	s.requestUpgradeWaitingFor(upgradeWork{Restores: 1})

	held.finish()
	if done := s.waitForRestore(id); strings.Contains(done.body, "restore_error") {
		t.Errorf("GET once restored = %s, want no restore error", done.body)
	}
	s.waitForUpgradeRequest("v1.3.0")
}

// runQueuedUntilStopped is runQueuedInBackground on a context of its own,
// as the queue's workers run on Pantalan's: stop cancels it, as a restart
// does, and returns once the run has returned.
func (s *seam) runQueuedUntilStopped() (stop func()) {
	ctx, cancel := context.WithCancel(s.t.Context())
	ids := s.scheduler.take()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, id := range ids {
			_ = s.deployer.Run(ctx, id)
		}
	}()
	stop = func() { cancel(); <-done }
	s.t.Cleanup(stop)
	return stop
}

// upgradeEnds does what the root runner does when the Upgrade ends: it
// leaves the result and clears the request.
func (s *seam) upgradeEnds(ok bool) {
	s.t.Helper()
	result := `{"started_at":"2026-01-02T03:04:05Z","ended_at":"2026-01-02T03:06:05Z","from":"v1.2.0","to":"v1.3.0","ok":` + map[bool]string{true: "true", false: "false"}[ok] + `}`
	if err := os.WriteFile(filepath.Join(s.dataDir, "upgrade-result.json"), []byte(result), 0o644); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.dataDir, "upgrade-request")); err != nil {
		s.t.Fatal(err)
	}
}

func TestADeploymentStartedWhileAnUpgradeWaitsQueuesBehindItAndGoesOnAfterTheRestart(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	id := s.runningDatabaseID("main")
	held := s.runtime.holdStreams()
	s.backUp(id)
	<-held.logs
	s.requestUpgradeWaitingFor(upgradeWork{Backups: 1})

	app := s.createApp("shop")
	dep := s.deploy(app, "")
	stop := s.runQueuedUntilStopped()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Upgrade of Pantalan to end")
	held.finish()
	s.waitForUpgradeRequest("v1.3.0")
	time.Sleep(50 * time.Millisecond) // the Deployment would build now, if it didn't wait

	if got := s.deploymentStatus(app, dep); got != "queued" {
		t.Errorf("while the Upgrade runs, the Deployment is %s, want queued", got)
	}
	if n := len(s.builder.requests()); n != 0 {
		t.Errorf("%d builds ran while the Upgrade waited or ran, want none", n)
	}
	if w := decode[upgradeWait](t, s.get("/api/v1/upgrade", withToken(adminToken))); w.State != "running" {
		t.Errorf("with a Deployment queued behind it, the Upgrade is %+v, want running", w)
	}

	stop() // the installer restarts Pantalan
	s.upgradeEnds(true)
	s.restart()
	s.runQueued()

	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("after the restart, the Deployment is %s, want live", got)
	}
}

func TestADeploymentHeldByAFailedUpgradeGoesOnWhilePantalanStaysUp(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	if got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("POST /api/v1/upgrade = %d %s, want 202", got.status, got.body)
	}
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	deployed := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, "==> waiting for the Upgrade of Pantalan to end")

	s.upgradeEnds(false)
	s.clock.waitForTimer(t)
	s.clock.advance(time.Minute)

	select {
	case <-deployed:
	case <-time.After(5 * time.Second):
		t.Fatal("the Deployment still waits after the Upgrade failed")
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("the Deployment is %s, want live", got)
	}
}

func TestBackupsAndRestoresAreRefusedWhileAnUpgradeRuns(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	if got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("POST /api/v1/upgrade = %d %s, want 202", got.status, got.body)
	}

	for _, path := range []string{"/api/v1/databases/" + id + "/backups", "/api/v1/databases/" + id + "/backups/" + old + "/restore"} {
		if got := s.do(http.MethodPost, path, "", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "Upgrade") {
			t.Errorf("POST %s while an Upgrade runs = %d %s, want 409 about the Upgrade", path, got.status, got.body)
		}
	}
}
