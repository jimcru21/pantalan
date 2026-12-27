package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func (*fakeRuntime) ContainerGeneration(context.Context, string) (string, string, error) {
	return "", "", domain.ErrNotFound
}

type restoreFenceRuntime struct {
	service.Runtime
	state      atomic.Int32
	dispatched chan struct{}
}

func (r *restoreFenceRuntime) ContainerGeneration(context.Context, string) (string, string, error) {
	switch r.state.Load() {
	case 1:
		return "", "", service.ErrNotConnected
	case 3:
		return "immutable", "new-start", nil
	default:
		return "immutable", "original-start", nil
	}
}

func (r *restoreFenceRuntime) Exec(_ context.Context, _ string, cmd []string) (int, string, error) {
	if cmd[3] == "pantalan-restore-probe" {
		switch r.state.Load() {
		case 2:
			return 0, "finished:1", nil
		case 3:
			return 0, "missing", nil
		default:
			return 0, "running", nil
		}
	}
	return 0, "", nil
}

func (r *restoreFenceRuntime) ExecStream(_ context.Context, _ string, _ []string, in io.Reader, out io.Writer) (int, string, error) {
	if in == nil {
		_, err := io.WriteString(out, "PGDMP test data")
		return 0, "", err
	}
	r.state.Store(1)
	close(r.dispatched)
	return 0, "", service.ErrNotConnected
}

func TestRestoreFenceSurvivesLostContactAndStartup(t *testing.T) {
	ctx := t.Context()
	store := openStore(t)
	project := domain.Project{ID: "project", Name: "Project", CreatedAt: time.Now(), UploadLimitMB: domain.DefaultUploadLimitMB}
	db := domain.Database{ID: "db", ProjectID: project.ID, Name: "DB", CreatedAt: time.Now(),
		Engine: domain.EnginePostgreSQL, Version: "17", Size: domain.SizeSmall,
		NodeID: domain.FirstNodeID, State: domain.DatabaseRunning}
	if err := store.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	b := domain.Backup{ID: "source", DatabaseID: db.ID, Kind: domain.BackupManual, State: domain.BackupDone, CreatedAt: time.Now()}
	if err := store.CreateBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, db.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, db.ID, b.ID+".dump"), []byte("PGDMP source"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := &restoreFenceRuntime{dispatched: make(chan struct{})}
	newService := func(lifetime context.Context) *service.DatabaseService {
		turns := service.NewTurns(time.Now, time.After)
		nodes := service.NewNodeService(store, service.NodeAgentVersion{}, nil, turns)
		docker := service.NewAppNodes(service.AppNodeDeps{Nodes: nodes, Docker: service.NodeDocker{Runtime: rt}})
		s := service.NewDatabaseService(service.DatabaseDeps{Databases: store, Nodes: nodes, AppNodes: docker,
			Turns: turns, BackupDir: dir, BackupDestinations: store, Log: slog.New(slog.DiscardHandler)})
		if err := s.RecoverRestoreFences(lifetime); err != nil {
			t.Fatal(err)
		}
		return s
	}
	beforeRestart, stop := context.WithCancel(ctx)
	defer stop()
	s := newService(beforeRestart)
	if _, err := s.Restore(ctx, db.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-rt.dispatched:
	case <-time.After(5 * time.Second):
		t.Fatal("restore never dispatched")
	}
	fenced, err := store.GetDatabase(ctx, db.ID)
	if err != nil || fenced.RestoreFence.Operation == "" || fenced.RestoreFence.Before == "" || !strings.Contains(fenced.RestoreError, "unconfirmed") {
		t.Fatalf("dispatch did not have a durable fence: %+v, %v", fenced.RestoreFence, err)
	}
	if err := store.FinishDatabaseRestore(ctx, db.ID, "stale-operation", "wrong"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("a stale completion was not refused: %v", err)
	}
	stop()

	afterRestart, stopAgain := context.WithCancel(ctx)
	defer stopAgain()
	s = newService(afterRestart)
	assertFenced := func() {
		t.Helper()
		recovered, err := s.Get(ctx, db.ID)
		if err != nil || recovered.Activity != domain.DatabaseRestoring || !strings.Contains(recovered.RestoreError, "unconfirmed") {
			t.Fatalf("recovered activity/error = %s/%q, %v", recovered.Activity, recovered.RestoreError, err)
		}
		_, restartErr := s.Restart(ctx, db.ID)
		_, startErr := s.Start(ctx, db.ID)
		_, backupErr := s.BackUp(ctx, db.ID)
		deleteErr := s.DeleteBackup(ctx, db.ID, fenced.RestoreFence.Before)
		for _, err := range []error{restartErr, startErr, backupErr, deleteErr, s.DismissRestoreError(ctx, db.ID)} {
			if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "unconfirmed") {
				t.Fatalf("fenced action = %v, want restore conflict", err)
			}
		}
	}
	assertFenced()
	stopAgain()
	rt.state.Store(2)
	lastLifetime, stopLast := context.WithCancel(ctx)
	defer stopLast()
	s = newService(lastLifetime)
	assertFenced()
	rt.state.Store(3)

	deadline := time.Now().Add(7 * time.Second)
	for {
		recovered, err := s.Get(ctx, db.ID)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Activity == "" && recovered.RestoreFence.Operation == "" {
			if !strings.Contains(recovered.RestoreError, "Before restore") {
				t.Fatalf("generation change did not name the recovery Backup: %q", recovered.RestoreError)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("verified new container generation did not release the fence")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
