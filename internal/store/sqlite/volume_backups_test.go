package sqlite

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeBackupMigrationPreservesTheExistingCaptureCheckpoint(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	migrations, err := fs.Sub(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	prior := fstest.MapFS{}
	for _, step := range steps {
		if strings.HasSuffix(step.name, "_volume_backups.sql") {
			break
		}
		prior[step.name] = &fstest.MapFile{Data: []byte(step.sql)}
	}
	old, err := open(ctx, dir, prior)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(42, 0).UTC()
	if err := old.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, `INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at)
		VALUES ('app', 'p', 'App', 'app', '', '', 'dockerfile', 8080, ?)`, formatTime(at)); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if err := old.SaveVolumeCapture(ctx, service.VolumeCaptureStatus{ID: "old-capture", AppID: "app", Phase: service.VolumeCaptureRecovering}); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pending, err := s.VolumeCapturePending(ctx, "app")
	if err != nil || !pending {
		t.Fatalf("Volume capture checkpoint was lost during migration: %v, %v", pending, err)
	}
	b := domain.VolumeBackup{ID: "one", AppID: "app", Status: domain.VolumeBackupUnprotected, StagedBytes: 123}
	if err := s.SaveVolumeBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	other := domain.VolumeBackup{ID: "two", AppID: "app", Status: domain.VolumeBackupRunning}
	if err := s.SaveVolumeBackup(ctx, other); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("database admitted a second outstanding Volume Backup: %v", err)
	}
	if err := s.DeleteVolumeBackup(ctx, "app", b.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("database deleted outstanding Volume Backup history: %v", err)
	}
	b.StagedBytes, b.Status = 0, domain.VolumeBackupProtected
	if err := s.SaveVolumeBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveVolumeBackup(ctx, other); err != nil {
		t.Fatalf("resolved staging blocked a later Volume Backup: %v", err)
	}
}
