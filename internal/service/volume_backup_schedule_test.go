package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeBackupScheduleDoesNotReplayDowntimeAfterRestart(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	app := h.createApp(t, "scheduled")
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	deps := service.DeployerDeps{Apps: h.store, VolumeBackupSchedules: h.store, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler), Notifications: service.NewNotificationService(service.NotificationDeps{Repo: h.store, Now: func() time.Time { return now }})}
	d := service.NewDeployer(deps)
	if _, err := d.SetVolumeBackupSchedule(ctx, app.ID, domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: "02:00"}, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(75 * time.Minute)
	d = service.NewDeployer(deps)
	for range 2 {
		if err := d.CheckVolumeBackupSchedules(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.VolumeBackupSchedule(ctx, app.ID)
	if err != nil || got.LastSlot == nil || got.LastSlot.Status != domain.VolumeBackupSlotMissed || !got.LastSlot.ScheduledAt.Equal(now.Add(-15*time.Minute)) {
		t.Fatalf("missed restart window: %+v (%v)", got.LastSlot, err)
	}
	notices, err := deps.Notifications.List(ctx)
	if err != nil || len(notices) != 2 {
		t.Fatalf("want stale and missed notifications once: %+v (%v)", notices, err)
	}
	booted := now
	now = now.Add(24*time.Hour - 15*time.Minute)
	if err := d.CheckVolumeBackupSchedules(ctx, booted); err != nil {
		t.Fatal(err)
	}
	got, err = d.VolumeBackupSchedule(ctx, app.ID)
	if err != nil || got.LastSlot == nil || got.LastSlot.Status != domain.VolumeBackupSlotSkipped || got.LastSlot.Reason == "" {
		t.Fatalf("unavailable backup prerequisites were not recorded: %+v (%v)", got.LastSlot, err)
	}
}

type scheduleFixture struct {
	h     *harness
	deps  service.DeployerDeps
	d     *service.Deployer
	nodes *service.NodeService
	now   atomic.Int64
	boot  time.Time
	work  []func(context.Context)
}

func newVolumeScheduleFixture(t *testing.T, capture service.VolumeCaptureNode) *scheduleFixture {
	t.Helper()
	h := newHarness(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	s := &scheduleFixture{h: h, boot: at}
	s.setNow(at)
	clock := func() time.Time { return time.Unix(s.now.Load(), 0).UTC() }
	keys := service.NewInstallationBackupKeyService(h.store, h.store)
	if _, err := keys.Generate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SaveBackupDestination(ctx, domain.BackupDestinationConfig{Destination: domain.BackupDestination{Endpoint: "https://objects.example", Bucket: "archive", Region: "us-east-1"}}); err != nil {
		t.Fatal(err)
	}
	s.nodes = service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, nil)
	appNodes := service.NewAppNodes(service.AppNodeDeps{Nodes: s.nodes, Docker: service.NodeDocker{Runtime: h.runtime}, VolumeCapture: capture})
	log := slog.New(slog.DiscardHandler)
	s.deps = service.DeployerDeps{
		Apps: h.store, Deployments: h.store, VolumeBackupSchedules: h.store, VolumeCaptures: h.store, VolumeBackupKeys: keys, VolumeBackups: h.store, BackupDestinations: h.store,
		VolumeSets: h.store, AppNodes: appNodes, Nodes: s.nodes, Turns: service.NewTurns(time.Now, time.After), Serving: h.serving, Scheduler: h.scheduler,
		Now: clock, Log: log, DataDir: t.TempDir(), Notifications: service.NewNotificationService(service.NotificationDeps{Repo: h.store, Now: clock, Log: log}),
		VolumeBackupWorker: func(run func(context.Context)) bool { s.work = append(s.work, run); return true },
		SealVolumeBackup: func(_ context.Context, f io.Writer, src io.Reader, _ service.VolumeCaptureStatus, _ *service.InstallationBackupKeyService) (string, error) {
			_, err := io.Copy(f, src)
			return "test-fingerprint", err
		},
		VolumeBackupUpload: func(context.Context, domain.BackupDestinationConfig, string, *os.File) (string, error) {
			return "", nil
		},
	}
	s.d = service.NewDeployer(s.deps)
	return s
}

func (s *scheduleFixture) setNow(at time.Time) { s.now.Store(at.Unix()) }

func (s *scheduleFixture) app(t *testing.T, name, node, at string, limit int) domain.App {
	t.Helper()
	ctx := t.Context()
	app := s.h.createApp(t, name)
	if node != domain.FirstNodeID {
		if err := s.h.store.SetAppNode(ctx, app.ID, node); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.h.store.AddVolume(ctx, app.ID, domain.Volume{ID: app.ID, Path: "/data"}); err != nil {
		t.Fatal(err)
	}
	s.h.seed(t, domain.Deployment{AppID: app.ID, NodeID: node, Status: domain.DeploymentLive, ContainerID: "original", Commit: "revision"})
	if _, err := s.d.SetVolumeBackupSchedule(ctx, app.ID, domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: at, CaptureTimeoutMinutes: limit}, true); err != nil {
		t.Fatal(err)
	}
	return app
}

func (s *scheduleFixture) addedNode(t *testing.T, node string, capture service.VolumeCaptureNode) {
	t.Helper()
	if err := s.h.store.AddNode(t.Context(), domain.Node{ID: node, Name: node, Role: domain.NodeRoleApp, State: domain.NodeReady}, node); err != nil {
		t.Fatal(err)
	}
	if err := s.nodes.Connect(t.Context(), node, node, node, "", captureLink(t, capture)); err != nil {
		t.Fatal(err)
	}
}

func (s *scheduleFixture) check(t *testing.T) {
	t.Helper()
	if err := s.d.CheckVolumeBackupSchedules(t.Context(), s.boot); err != nil {
		t.Fatal(err)
	}
}

func (s *scheduleFixture) view(t *testing.T, app domain.App) domain.VolumeBackupSchedule {
	t.Helper()
	view, err := s.d.VolumeBackupSchedule(t.Context(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestVolumeBackupScheduleQueuesByNodeAndGlobalLimitWithoutHoldingDuringUpload(t *testing.T) {
	var first, second domain.App
	var started []service.VolumeCaptureRequest
	capture := &backupCaptureNode{
		volumeCaptureFunc: func(_ context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
			switch req.Action {
			case service.VolumeCaptureCheck:
				return service.VolumeCaptureReply{StartBefore: req.StartBefore}, nil
			case service.VolumeCaptureRun:
				started = append(started, req)
			case service.VolumeCaptureFinish:
				return service.VolumeCaptureReply{Bytes: 1, CapturedAt: time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC), PriorState: service.VolumeCaptureRestarted}, nil
			}
			return service.VolumeCaptureReply{}, nil
		},
		open: func(context.Context, string, string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("x")), nil
		},
		discard: func(context.Context, string, string) error { return nil },
	}
	s := newVolumeScheduleFixture(t, capture)
	uploadStarted, finishUpload := make(chan struct{}), make(chan struct{})
	s.deps.VolumeBackupUpload = func(ctx context.Context, _ domain.BackupDestinationConfig, key string, _ *os.File) (string, error) {
		if strings.Contains(key, "/"+first.ID+"/") {
			close(uploadStarted)
			select {
			case <-finishUpload:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "", nil
	}
	s.d = service.NewDeployer(s.deps)
	remoteStarted, finishRemote := make(chan service.VolumeCaptureRequest, 1), make(chan struct{})
	remote := volumeCaptureFunc(func(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
		if req.Action == service.VolumeCaptureCheck {
			return service.VolumeCaptureReply{StartBefore: req.StartBefore}, nil
		}
		if req.Action == service.VolumeCaptureRun {
			remoteStarted <- req
			select {
			case <-finishRemote:
			case <-ctx.Done():
				return service.VolumeCaptureReply{}, ctx.Err()
			}
		}
		return service.VolumeCaptureReply{}, nil
	})
	s.addedNode(t, "remote-a", remote)
	s.addedNode(t, "remote-b", remote)
	ctx := t.Context()
	first = s.app(t, "first", domain.FirstNodeID, "02:00", 12)
	other := s.app(t, "second-node", "remote-a", "02:01", 0)
	second = s.app(t, "same-node", domain.FirstNodeID, "02:02", 0)
	third := s.app(t, "third-node", "remote-b", "02:03", 0)
	s.setNow(s.boot.Add(63 * time.Minute))
	s.check(t)
	firstSlot, otherSlot := s.view(t, first).LastSlot, s.view(t, other).LastSlot
	if firstSlot == nil || otherSlot == nil || firstSlot.Status != domain.VolumeBackupSlotRunning || otherSlot.Status != domain.VolumeBackupSlotRunning || len(s.work) != 2 || s.view(t, second).LastSlot != nil || s.view(t, third).LastSlot != nil {
		t.Fatalf("initial capture turns: first=%+v second Node=%+v workers=%d", firstSlot, otherSlot, len(s.work))
	}
	firstWorker, remoteWorker := s.work[0], s.work[1]
	b, err := s.d.VolumeBackup(ctx, first.ID, firstSlot.BackupID)
	if err != nil || b.Origin != domain.VolumeBackupScheduled {
		t.Fatalf("scheduled history: %+v, %v", b, err)
	}
	done, remoteDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); firstWorker(ctx) }()
	go func() { defer close(remoteDone); remoteWorker(ctx) }()
	defer func() { close(finishUpload); close(finishRemote); <-done; <-remoteDone }()
	select {
	case req := <-remoteStarted:
		if req.AppID != other.ID || req.Timeout != 30*time.Minute {
			t.Fatalf("wrong independent Node capture or default timeout: %+v", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("independent App Node could not enter capture")
	}
	select {
	case <-uploadStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not hand off to upload")
	}
	if len(started) != 1 || started[0].AppID != first.ID || started[0].Timeout != 12*time.Minute || !started[0].StartBefore.Equal(s.boot.Add(90*time.Minute)) {
		t.Fatalf("wrong capture window or configured timeout: %+v", started)
	}
	s.setNow(s.boot.Add(90 * time.Minute))
	s.check(t)
	queued := s.view(t, second).LastSlot
	if queued == nil || queued.Status != domain.VolumeBackupSlotRunning || len(s.work) != 3 || s.view(t, third).LastSlot != nil {
		t.Fatalf("same-Node queue did not advance during upload: %+v, workers=%d", queued, len(s.work))
	}
	s.setNow(s.boot.Add(93 * time.Minute)) // exact end of the last queued App's window
	s.check(t)
	s.work[2](ctx) // admitted earlier, but not permitted to start downtime now
	s.check(t)
	if got := s.view(t, third).LastSlot; got == nil || got.Status != domain.VolumeBackupSlotMissed || got.BackupID != "" {
		t.Fatalf("queued Node after cutoff = %+v", got)
	}
	if got := s.view(t, second).LastSlot; got == nil || got.Status != domain.VolumeBackupSlotMissed || len(started) != 1 {
		t.Fatalf("reserved capture after cutoff = %+v, started=%+v", got, started)
	}
}

func TestVolumeBackupScheduleClaimsSurviveRestartAndBlockFailedUploads(t *testing.T) {
	capture := &backupCaptureNode{
		volumeCaptureFunc: func(_ context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
			if req.Action == service.VolumeCaptureCheck {
				return service.VolumeCaptureReply{StartBefore: req.StartBefore}, nil
			}
			if req.Action == service.VolumeCaptureFinish {
				return service.VolumeCaptureReply{Bytes: 1, PriorState: service.VolumeCaptureRestarted}, nil
			}
			return service.VolumeCaptureReply{}, nil
		},
		open: func(context.Context, string, string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("x")), nil
		},
		discard: func(context.Context, string, string) error { return nil },
	}
	s := newVolumeScheduleFixture(t, capture)
	s.deps.VolumeBackupUpload = func(context.Context, domain.BackupDestinationConfig, string, *os.File) (string, error) {
		return "", errors.New("S3 fixture failure")
	}
	s.d = service.NewDeployer(s.deps)
	app := s.app(t, "daily", domain.FirstNodeID, "02:00", 0)
	s.setNow(s.boot.Add(time.Hour))
	s.check(t)
	before := s.view(t, app).LastSlot
	if before == nil || before.BackupID == "" || len(s.work) != 1 {
		t.Fatalf("daily slot was not durably claimed: %+v", before)
	}
	// Drop the first process before its worker starts. Restart recovery must not replay it.
	s.work = nil
	s.d = service.NewDeployer(s.deps)
	ctx := t.Context()
	if err := s.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	s.check(t)
	after := s.view(t, app).LastSlot
	if after == nil || after.Status != domain.VolumeBackupSlotFailed || before.BackupID != after.BackupID || len(s.work) != 0 {
		t.Fatalf("restart replayed the same UTC slot: before %+v, after %+v, workers=%d", before, after, len(s.work))
	}
	// Editing to another time on the same UTC day is not another downtime grant.
	s.setNow(s.boot.Add(2 * time.Hour))
	if _, err := s.d.SetVolumeBackupSchedule(ctx, app.ID, domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: "03:10"}, true); err != nil {
		t.Fatal(err)
	}
	s.setNow(s.boot.Add(130 * time.Minute))
	s.check(t)
	if len(s.work) != 0 {
		t.Fatal("same UTC day ran twice after editing the schedule")
	}
	s.setNow(s.boot.Add(24*time.Hour + 130*time.Minute))
	s.check(t)
	if len(s.work) != 1 {
		t.Fatalf("next UTC day did not run: %d workers", len(s.work))
	}
	s.work[0](ctx)
	s.d = service.NewDeployer(s.deps)
	s.check(t)
	got := s.view(t, app)
	if got.LastSlot.Status != domain.VolumeBackupSlotFailed || !strings.Contains(got.LastSlot.Reason, "S3 did not confirm") || !strings.Contains(got.BlockedReason, "staged data") || !got.Stale {
		t.Fatalf("failed upload did not block the schedule: %+v, slot=%+v", got, got.LastSlot)
	}
	s.setNow(s.boot.Add(48*time.Hour + 130*time.Minute))
	s.check(t)
	got = s.view(t, app)
	if got.LastSlot.Status != domain.VolumeBackupSlotSkipped || len(s.work) != 1 {
		t.Fatalf("unresolved staging allowed a new capture: slot=%+v, workers=%d", got.LastSlot, len(s.work))
	}
	notices, err := s.deps.Notifications.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, n := range notices {
		if n.Kind == domain.NotificationVolumeBackupFailed && n.Subject.AppID == app.ID {
			failed++
		}
	}
	if failed != 3 {
		t.Fatalf("want restart failure, upload failure and skipped-slot notifications, got %+v", notices)
	}
}

func TestVolumeBackupScheduleRequiresNodeToEnforceWindowAndReportsTimeout(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "capture timeout"
		if legacy {
			name = "older App Node"
		}
		t.Run(name, func(t *testing.T) {
			var ran, resumed bool
			capture := volumeCaptureFunc(func(_ context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
				switch req.Action {
				case service.VolumeCaptureCheck:
					if !legacy {
						return service.VolumeCaptureReply{StartBefore: req.StartBefore}, nil
					}
				case service.VolumeCaptureRun:
					ran = true
					return service.VolumeCaptureReply{TimedOut: true, Problem: "context deadline exceeded"}, nil
				case service.VolumeCaptureFinish:
					resumed = req.Resume
					return service.VolumeCaptureReply{PriorState: service.VolumeCaptureRestarted}, nil
				}
				return service.VolumeCaptureReply{}, nil
			})
			s := newVolumeScheduleFixture(t, capture)
			app := s.app(t, "daily", domain.FirstNodeID, "02:00", 12)
			s.setNow(s.boot.Add(time.Hour))
			s.check(t)
			if len(s.work) != 1 {
				t.Fatalf("slot did not reach capture preflight: %d workers", len(s.work))
			}
			s.work[0](t.Context())
			slot := s.view(t, app).LastSlot
			if slot == nil {
				t.Fatal("no durable result from capture attempt")
			}
			if legacy {
				if ran || slot.Status != domain.VolumeBackupSlotSkipped || !strings.Contains(slot.Reason, "Update the App Node") {
					t.Fatalf("Node lacking window support was not skipped: ran=%v slot=%+v", ran, slot)
				}
			} else if !ran || !resumed || slot.Status != domain.VolumeBackupSlotFailed || !strings.Contains(slot.Reason, "timed out") {
				t.Fatalf("timed-out capture did not recover prior state: ran=%v resumed=%v slot=%+v", ran, resumed, slot)
			}
		})
	}
}

func TestVolumeBackupScheduleStaleOnlyTracksConfirmedOffNodeCopies(t *testing.T) {
	s := newVolumeScheduleFixture(t, nil)
	ctx := t.Context()
	app := s.app(t, "protected", domain.FirstNodeID, "02:00", 0)
	record := func(id string, status domain.VolumeBackupStatus, at time.Time) {
		t.Helper()
		if err := s.h.store.SaveVolumeBackup(ctx, domain.VolumeBackup{ID: id, AppID: app.ID, Status: status, Phase: domain.VolumeBackupDone, CompletedAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	record("manual-protected", domain.VolumeBackupProtected, s.boot)
	if err := s.d.RemoveVolumeBackup(ctx, app.ID, "manual-protected"); err != nil {
		t.Fatal(err)
	}
	s.setNow(s.boot.Add(48*time.Hour - time.Second))
	record("failed-upload", domain.VolumeBackupUnprotected, s.boot.Add(47*time.Hour))
	s.check(t)
	got := s.view(t, app)
	if got.Stale || got.LastProtectedAt == nil || !got.LastProtectedAt.Equal(s.boot) {
		t.Fatalf("recent off-Node receipt was lost: %+v", got)
	}
	s.setNow(s.boot.Add(48 * time.Hour))
	s.check(t)
	s.d = service.NewDeployer(s.deps)
	s.check(t)
	if got := s.view(t, app); !got.Stale {
		t.Fatalf("failed upload was counted as protection: %+v", got)
	}
	record("new-protected", domain.VolumeBackupProtected, s.boot.Add(48*time.Hour))
	if got := s.view(t, app); got.Stale {
		t.Fatalf("successful upload did not clear the warning: %+v", got)
	}
	s.setNow(s.boot.Add(96 * time.Hour))
	s.check(t)
	notices, err := s.deps.Notifications.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stale := 0
	for _, n := range notices {
		if n.Kind == domain.NotificationVolumeBackupStale && n.Subject.AppID == app.ID {
			stale++
		}
	}
	if stale != 2 {
		t.Fatalf("expected one warning per stale period across restart, got %+v", notices)
	}
}
