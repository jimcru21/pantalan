package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

func TestVolumeBackupRetriesTheSameCaptureAfterInterruptedTransferAndFailedUpload(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	app := h.createApp(t, "volume-backup")
	if err := h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "files", Path: "/data"}); err != nil {
		t.Fatal(err)
	}
	dep := h.seed(t, domain.Deployment{AppID: app.ID, Status: domain.DeploymentLive, ContainerID: "original", Commit: "deployed-revision"})
	if err := h.store.SetAppRunState(ctx, app.ID, domain.AppRunning, dep.ID); err != nil {
		t.Fatal(err)
	}
	config := domain.BackupDestinationConfig{Destination: domain.BackupDestination{Provider: domain.BackupProviderCustom, Endpoint: "https://s3.example", Bucket: "volume-backups", Region: "us-east-1"}, AccessKey: "fixture-access", SecretKey: "fixture-secret"}
	if err := h.store.SaveBackupDestination(ctx, config); err != nil {
		t.Fatal(err)
	}
	keys := service.NewInstallationBackupKeyService(h.store, h.store)
	kit, err := keys.Generate(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	files := t.TempDir()
	const data = "recover these Volume files"
	if err := os.WriteFile(filepath.Join(files, "contents"), []byte(data), 0o640); err != nil {
		t.Fatal(err)
	}
	var work func(context.Context)
	node := &backupCaptureNode{}
	var finished bool
	var captures, reads, uploads, removals int
	capturedAt := time.Unix(42, 0).UTC()
	var artifact *os.File
	node.volumeCaptureFunc = func(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
		switch req.Action {
		case service.VolumeCaptureRun:
			captures++
			if captures != 1 || req.Recipient != kit.Recipient || req.Timeout != 3*time.Second {
				t.Fatalf("unexpected capture request: %+v", req)
			}
			var err error
			artifact, err = os.CreateTemp(t.TempDir(), "capture")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = artifact.Close() })
			if err := volumebackup.Capture(ctx, artifact, req.Recipient, []volumebackup.Source{{Volume: volumebackup.Volume{ID: "files", MountPath: "/data"}, Directory: files}}); err != nil {
				t.Fatal(err)
			}
		case service.VolumeCaptureFinish:
			if !req.Resume {
				t.Fatal("original App was not authorized to restart")
			}
			finished = true
			size, err := artifact.Seek(0, io.SeekEnd)
			if err != nil {
				t.Fatal(err)
			}
			return service.VolumeCaptureReply{PriorState: service.VolumeCaptureRestarted, Bytes: size, CapturedAt: capturedAt}, nil
		}
		return service.VolumeCaptureReply{}, nil
	}
	node.open = func(_ context.Context, appID, _ string) (io.ReadCloser, error) {
		if !finished || appID != app.ID {
			t.Fatal("transfer began before prior-state handling")
		}
		reads++
		size, err := artifact.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, err
		}
		if reads == 1 {
			size /= 2 // peer disconnects before the promised size
		}
		return io.NopCloser(io.NewSectionReader(artifact, 0, size)), nil
	}
	node.discard = func(_ context.Context, _, _ string) error {
		removals++
		if uploads != 2 {
			t.Fatal("staging was removed before S3 confirmed success")
		}
		if removals == 1 {
			return errors.New("cleanup fixture failure")
		}
		return os.Remove(artifact.Name())
	}
	nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, nil)
	appNodes := service.NewAppNodes(service.AppNodeDeps{Nodes: nodes, Docker: service.NodeDocker{Runtime: h.runtime}, VolumeCapture: node})
	deps := service.DeployerDeps{
		Apps: h.store, Deployments: h.store, VolumeCaptures: h.store, VolumeBackupKeys: keys, VolumeBackups: h.store,
		BackupDestinations: h.store,
		SealVolumeBackup: func(ctx context.Context, out io.Writer, src io.Reader, capture service.VolumeCaptureStatus, keys *service.InstallationBackupKeyService) (string, error) {
			mount := capture.Volumes[0]
			return volumebackup.Seal(ctx, out, src, volumebackup.Manifest{
				AppID: capture.AppID, Revision: capture.Revision, CapturedAt: capture.CapturedAt,
				Volumes: []volumebackup.Volume{{ID: mount.ID, MountPath: mount.Path}},
			}, capture.Keys, keys.Sign)
		},
		VolumeBackupWorker: func(run func(context.Context)) bool { work = run; return true },
		AppNodes:           appNodes, Nodes: nodes, Serving: h.serving, Turns: service.NewTurns(time.Now, time.After),
		DataDir: t.TempDir(), Log: slog.New(slog.DiscardHandler),
	}
	var objectKey, verifiedFingerprint string
	deps.VolumeBackupUpload = func(ctx context.Context, got domain.BackupDestinationConfig, key string, f *os.File) (string, error) {
		uploads++
		if got != config || key == "" || uploads == 2 && key != objectKey {
			t.Fatalf("retry changed S3 object coordinates: %s", key)
		}
		objectKey = key
		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			t.Fatal(err)
		}
		size, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			t.Fatal(err)
		}
		verified, err := volumebackup.Verify(ctx, f, size, domain.InstallationBackupTrust{
			InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint, RecoveryKey: kit.RecoveryKey,
		})
		if err != nil || verified.Manifest().AppID != app.ID || verified.Manifest().Revision != "deployed-revision" || verified.DataBytes() != int64(len(data)) {
			t.Fatalf("S3 did not receive a verified backup of the App's Volume: %v", err)
		}
		verifiedFingerprint = verified.Fingerprint()
		if uploads == 1 {
			return "", errors.New("provider echoed fixture-secret")
		}
		return "protected-version", nil
	}
	d := service.NewDeployer(deps)
	opts := service.VolumeBackupOptions{AllowDowntime: true, CaptureTimeout: 3 * time.Second}
	backup, err := d.StartVolumeBackup(ctx, app.ID, opts)
	if err != nil {
		t.Fatal(err)
	}
	work(ctx)
	read := func(want domain.VolumeBackupStatus) domain.VolumeBackup {
		t.Helper()
		got, err := d.VolumeBackup(ctx, app.ID, backup.ID)
		if err != nil || got.Status != want || got.CapturedAt == nil || !got.CapturedAt.Equal(capturedAt) || got.Origin != domain.VolumeBackupManual || len(got.Volumes) != 1 || strings.Contains(got.Error, "fixture-secret") {
			t.Fatalf("Volume Backup did not show %s: %+v (%v)", want, got, err)
		}
		return got
	}
	if got := read(domain.VolumeBackupUnprotected); uploads != 0 || got.StagedBytes == 0 || got.CompletedAt == nil {
		t.Fatalf("interrupted transfer must retain only source staging: %+v", got)
	}
	if err := d.DeleteApp(ctx, app.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("deleted an App with staging: %v", err)
	}
	if _, err := d.StartVolumeBackup(ctx, app.ID, opts); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("admitted another capture with staging: %v", err)
	}
	d = service.NewDeployer(deps) // Retry after a controller restart.
	if _, err := d.RetryVolumeBackup(ctx, app.ID, backup.ID); err != nil {
		t.Fatal(err)
	}
	work(ctx)
	if got := read(domain.VolumeBackupUnprotected); uploads != 1 || got.StagedBytes == 0 {
		t.Fatalf("failed upload lost staging: %+v", got)
	}
	if _, err := d.RetryVolumeBackup(ctx, app.ID, backup.ID); err != nil {
		t.Fatal(err)
	}
	work(ctx)
	if got := read(domain.VolumeBackupProtected); got.StagedBytes == 0 || got.CleanupError == "" || got.Fingerprint != verifiedFingerprint || got.Size <= got.StagedBytes || got.Object.Key != objectKey || got.Object.VersionID != "protected-version" {
		t.Fatalf("did not record confirmed S3 protection separately from cleanup: %+v", got)
	}
	otherDestination := config
	otherDestination.Destination.Bucket = "replacement-bucket"
	if err := h.store.SaveBackupDestination(ctx, otherDestination); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RetryVolumeBackup(ctx, app.ID, backup.ID); err != nil {
		t.Fatal(err)
	}
	work(ctx)
	if got := read(domain.VolumeBackupProtected); reads != 3 || uploads != 2 || got.StagedBytes != 0 || got.CleanupError != "" || got.Object.Bucket != config.Destination.Bucket {
		t.Fatalf("cleanup-only retry did not resolve staging: %+v", got)
	}
	if err := d.DeleteApp(ctx, app.ID); err != nil {
		t.Fatalf("resolved Volume Backup blocked App deletion: %v", err)
	}
	if got := read(domain.VolumeBackupProtected); got.Object.Key != objectKey {
		t.Fatal("App deletion changed the protected S3 object coordinates")
	}
	if err := d.RemoveVolumeBackup(ctx, app.ID, backup.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.VolumeBackup(ctx, app.ID, backup.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("removed history is still visible: %v", err)
	}
}

func TestVolumeBackupStartupReconcilesUnfinishedHistoryWithoutRecapturing(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	at := time.Unix(42, 0).UTC()
	for _, test := range []struct {
		name  string
		phase domain.VolumeBackupPhase
		bytes int64
		want  domain.VolumeBackupStatus
	}{
		{"unstarted", domain.VolumeBackupCapturing, 0, domain.VolumeBackupFailed},
		{"staged", domain.VolumeBackupCapturing, 4096, domain.VolumeBackupUnprotected},
		{"uploading", domain.VolumeBackupUploading, 4096, domain.VolumeBackupUnprotected},
	} {
		app := h.createApp(t, test.name)
		if err := h.store.SaveVolumeBackup(ctx, domain.VolumeBackup{
			ID: test.name, AppID: app.ID, StartedAt: at, Phase: test.phase, Status: domain.VolumeBackupRunning,
			Object: domain.BackupObject{Bucket: "original", Key: test.name},
		}); err != nil {
			t.Fatal(err)
		}
		if test.bytes > 0 {
			if err := h.store.SaveVolumeCapture(ctx, service.VolumeCaptureStatus{
				ID: test.name, AppID: app.ID, CapturedAt: at, Bytes: test.bytes, Phase: service.VolumeCaptureStaged,
			}); err != nil {
				t.Fatal(err)
			}
			if test.phase == domain.VolumeBackupUploading {
				b, err := h.store.GetVolumeBackup(ctx, app.ID, test.name)
				if err != nil {
					t.Fatal(err)
				}
				b.StagedBytes, b.CapturedAt = test.bytes, &at
				if err := h.store.SaveVolumeBackup(ctx, b); err != nil {
					t.Fatal(err)
				}
			}
		}
		d := service.NewDeployer(service.DeployerDeps{
			Apps: h.store, Deployments: h.store, VolumeBackups: h.store, VolumeCaptures: h.store,
			Serving: h.serving, Scheduler: h.scheduler, Log: slog.New(slog.DiscardHandler),
			VolumeBackupWorker: func(func(context.Context)) bool {
				t.Fatal("startup replayed a Volume Backup")
				return false
			},
		})
		if err := d.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		// Check the durable result before a history read could reconcile it.
		got, err := h.store.GetVolumeBackup(ctx, app.ID, test.name)
		if err != nil || got.Status != test.want || got.StagedBytes != test.bytes || got.Object.Bucket != "original" || got.CompletedAt == nil {
			t.Fatalf("%s after restart: %+v (%v)", test.name, got, err)
		}
	}
}

type backupCaptureNode struct {
	volumeCaptureFunc
	open    func(context.Context, string, string) (io.ReadCloser, error)
	discard func(context.Context, string, string) error
}

func (n *backupCaptureNode) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	return n.open(ctx, app, id)
}

func (n *backupCaptureNode) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	return n.discard(ctx, app, id)
}
