package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeSetSchemaUpgradesExistingVolumesAndPersistsPolicy(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	old, err := open(ctx, dir, releasedMigrations(t, 72))
	must(err)
	at := time.Now().UTC()
	must(old.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	_, err = old.db.ExecContext(ctx, `INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at)
		VALUES ('app', 'p', 'Web', 'web', '', '', 'dockerfile', 8080, ?)`, formatTime(at))
	must(err)
	must(old.AddVolume(ctx, "app", domain.Volume{ID: "v", Path: "/saved", CreatedAt: at}))
	must(old.Close())
	store, err := Open(ctx, dir)
	must(err)
	app, err := store.GetApp(ctx, "app")
	must(err)
	if len(app.Volumes) != 1 || app.Volumes[0].Path != "/saved" || app.Volumes[0].Restored {
		t.Fatalf("existing mount changed on upgrade: %+v", app.Volumes)
	}
	state := service.VolumeSetStatus{
		ID: "restore", AppID: app.ID, NodeID: domain.FirstNodeID, Phase: service.VolumeSetRetained, Restored: true, Sequence: 1,
		Volumes: []service.VolumeRestoreVolume{{ID: "v", Path: "/saved"}},
	}
	must(store.SaveVolumeSet(ctx, state))
	another := state
	another.ID, another.Phase = "another-operation", service.VolumeSetStaging
	if err := store.SaveVolumeSet(ctx, another); !errors.Is(err, service.ErrVolumeSetRetained) {
		t.Fatalf("overwriting a retained checkpoint: %v", err)
	}
	must(store.Close())
	store, err = OpenCurrent(ctx, dir)
	must(err)
	defer store.Close()
	got, err := store.GetVolumeSet(ctx, app.ID)
	must(err)
	if got.ID != state.ID || got.Phase != state.Phase || !got.Restored || got.Sequence != 1 {
		t.Fatalf("selected set did not survive re-open: %+v", got)
	}
	must(store.DeleteVolumeSet(ctx, app.ID))
	if _, err := store.GetVolumeSet(ctx, app.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("discarded set still recorded: %v", err)
	}
	app, err = store.GetApp(ctx, app.ID)
	must(err)
	if !app.Volumes[0].Restored {
		t.Fatal("discarding retained data lost the selected mount's empty-data policy")
	}
}
