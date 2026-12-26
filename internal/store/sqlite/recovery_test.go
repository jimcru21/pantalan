package sqlite

import (
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestBeginRecoveryInterruptsWorkWithoutDiscardingResources(t *testing.T) {
	dir, s := installationSnapshotFixture(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, query, args...)
		must(err)
	}
	session := func(id string) {
		t.Helper()
		exec(`INSERT INTO sessions (token_hash, created_at, last_seen_at) VALUES (?, ?2, ?2)`, id, formatTime(at))
	}
	const nodeID = "remote-node"
	must(s.AddNode(ctx, domain.Node{ID: nodeID, Role: domain.NodeRoleApp, State: domain.NodeSettingUp, Name: nodeID}, "agent-secret-hash"))
	must(s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	must(s.CreateApp(ctx, domain.App{ID: "web", ProjectID: "p", NodeID: nodeID, Name: "Web", CreatedAt: at}))
	must(s.AddVolume(ctx, "web", domain.Volume{ID: "data", Path: "/data", Removed: true, CreatedAt: at}))
	for _, status := range []domain.DeploymentStatus{domain.DeploymentQueued, domain.DeploymentBuilding, domain.DeploymentStarting, domain.DeploymentSuperseded, domain.DeploymentLive} {
		must(s.SaveDeployment(ctx, domain.Deployment{ID: string(status), AppID: "web", NodeID: nodeID, ContainerID: "container", CreatedAt: at, Status: status}))
	}
	exec(`INSERT INTO app_move_retirements VALUES ('superseded', '["source.example"]')`)
	must(s.CreateDatabase(ctx, domain.Database{ID: "db", ProjectID: "p", NodeID: nodeID, Name: "Database", CreatedAt: at,
		State: domain.DatabaseStarting, Password: "database-password", RootPassword: "root-password", FirstStartPending: true}))
	must(s.CreateBackup(ctx, domain.Backup{ID: "dump", DatabaseID: "db", Kind: domain.BackupManual, State: domain.BackupRunning, CreatedAt: at}))
	must(s.SaveInstallationBackup(ctx, domain.InstallationBackup{ID: "installation", Destination: domain.InstallationBackupS3, Bucket: "bucket", StartedAt: at}))
	exec(`INSERT INTO template_setups (project_id, id, accepted_at, status, plan, database_blocker) VALUES
		('p', 'one', ?1, 'pending', '{"secret":"keep"}', ''), ('p', 'two', ?1, 'blocked', '{}', 'db')`, formatTime(at))
	exec(`INSERT INTO template_domain_reservations (hostname, app_id, project_id, setup_id, resource_step) VALUES ('reserved.example', 'web', 'p', 'one', 2)`)
	session("copied")

	if _, err := s.RecoveryState(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ordinary installation has Recovery state: %v", err)
	}
	exec(`CREATE TRIGGER reject_interruption BEFORE DELETE ON app_move_retirements BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`)
	if err := s.BeginRecovery(ctx, "restore-one"); err == nil {
		t.Fatal("Recovery entered despite the failure to retire a copied job")
	}
	if _, err := s.RecoveryState(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("failed entry committed the Recovery marker: %v", err)
	}
	_, err := s.GetSession(ctx, "copied")
	must(err)
	adminBefore, err := s.GetAdmin(ctx)
	must(err)
	exec(`DROP TRIGGER reject_interruption`)
	must(s.BeginRecovery(ctx, "restore-one"))
	if _, err := s.GetSession(ctx, "copied"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("copied session still valid: %v", err)
	}
	adminAfter, err := s.GetAdmin(ctx)
	must(err)
	if adminAfter.Username != adminBefore.Username || adminAfter.PasswordHash != adminBefore.PasswordHash {
		t.Error("Recovery changed Admin credentials")
	}
	for _, id := range []string{"queued", "building", "starting", "superseded", "live"} {
		dep, err := s.GetDeployment(ctx, id)
		must(err)
		want := domain.DeploymentStatus(id)
		if id != "superseded" && id != "live" {
			want = domain.DeploymentFailed
			if dep.Error == "" || dep.FinishedAt == nil {
				t.Errorf("interrupted Deployment %s lacks a reason or finish time: %+v", id, dep)
			}
		}
		if dep.Status != want || dep.NodeID != nodeID || dep.ContainerID != "container" {
			t.Errorf("unexpected Deployment after Recovery: %+v", dep)
		}
	}
	app, err := s.GetApp(ctx, "web")
	must(err)
	if app.NodeID != nodeID || len(app.Volumes) != 1 || app.Volumes[0].ID != "data" || app.Volumes[0].Removed {
		t.Errorf("Recovery changed placement or left a pending Volume deletion: %+v", app)
	}
	node, err := s.NodeBySecret(ctx, "agent-secret-hash")
	must(err)
	if node.ID != nodeID || node.State == domain.NodeReady || node.RefreshError == "" {
		t.Errorf("interrupted Node setup became ready or lacks a reason: %+v", node)
	}
	db, err := s.GetDatabase(ctx, "db")
	must(err)
	if db.State != domain.DatabaseFailed || db.Error == "" || db.FirstStartPending || db.Ran || db.NodeID != nodeID || db.Password != "database-password" || db.RootPassword != "root-password" {
		t.Errorf("interrupted Database start lost its original data or can replay: %+v", db)
	}
	b, err := s.GetBackup(ctx, "dump")
	must(err)
	if b.State != domain.BackupFailed || b.Error == "" {
		t.Errorf("Database Backup not marked as interrupted: %+v", b)
	}
	ib, err := s.InstallationBackup(ctx, "installation")
	must(err)
	if ib.CompletedAt == nil || ib.Error == "" || ib.Bucket != "bucket" {
		t.Errorf("Installation Backup not retained as interrupted: %+v", ib)
	}
	retirements, err := s.MoveRetirements(ctx)
	must(err)
	if len(retirements) != 0 {
		t.Errorf("copied retirement jobs can still replay: %v", retirements)
	}
	var abandoned, reservations int
	must(s.db.QueryRowContext(ctx, `SELECT count(*) FROM template_setups WHERE status = 'abandoned' AND blocker <> '' AND database_blocker = ''`).Scan(&abandoned))
	must(s.db.QueryRowContext(ctx, `SELECT count(*) FROM template_domain_reservations`).Scan(&reservations))
	if abandoned != 2 || reservations != 0 {
		t.Errorf("incomplete Setup can replay or still holds a reservation: abandoned=%d, reservations=%d", abandoned, reservations)
	}
	var plan string
	must(s.db.QueryRowContext(ctx, `SELECT plan FROM template_setups WHERE project_id = 'p' AND id = 'one'`).Scan(&plan))
	if plan != `{"secret":"keep"}` {
		t.Error("Recovery changed an incomplete Setup's plan")
	}

	state := domain.RecoveryState{AccessReviewed: true, OriginalFenced: true, Activated: true, PublicIP: "192.0.2.1"}
	state.SetResolution(domain.RecoveryAppPrefix, "web", "approved")
	must(s.SaveRecoveryState(ctx, state))
	session("new")
	must(s.SaveDeployment(ctx, domain.Deployment{ID: "fresh", AppID: "web", CreatedAt: at, Status: domain.DeploymentStarting}))
	must(s.Close())
	s, err = Open(ctx, dir)
	must(err)
	t.Cleanup(func() { _ = s.Close() })
	must(s.BeginRecovery(ctx, "restore-one"))
	_, err = s.GetSession(ctx, "new")
	must(err)
	got, err := s.RecoveryState(ctx)
	must(err)
	if !got.AccessReviewed || !got.OriginalFenced || !got.Activated || got.PublicIP != state.PublicIP || !maps.Equal(got.Resolutions, state.Resolutions) {
		t.Errorf("Recovery checklist did not survive restart: %+v", got)
	}
	dep, err := s.GetDeployment(ctx, "fresh")
	must(err)
	if dep.Status != domain.DeploymentFailed {
		t.Errorf("Deployment interrupted on recovery restart can replay: %+v", dep)
	}

	must(s.BeginRecovery(ctx, "restore-two"))
	if _, err := s.GetSession(ctx, "new"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("session from a previous restoration still valid: %v", err)
	}
	got, err = s.RecoveryState(ctx)
	must(err)
	if got.AccessReviewed || got.OriginalFenced || got.Activated || got.PublicIP != "" || len(got.Resolutions) != 0 {
		t.Errorf("new restoration inherited stale grants: %+v", got)
	}
}
