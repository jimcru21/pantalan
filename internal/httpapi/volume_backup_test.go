package httpapi_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

func TestVolumeBackupHTTPKeepsStagingAfterShutdownAndAllowsExplicitDiscard(t *testing.T) {
	s := newSeam(t)
	node := &httpVolumeCapture{directory: t.TempDir(), capturedAt: time.Unix(42, 0).UTC()}
	s.edges.VolumeCapture = node
	s.edges.SealVolumeBackup = func(_ context.Context, out io.Writer, src io.Reader, _ service.VolumeCaptureStatus, _ *service.InstallationBackupKeyService) (string, error) {
		_, err := io.Copy(out, src)
		return "fixture-fingerprint", err
	}
	started := make(chan struct{})
	s.edges.VolumeBackupUpload = func(ctx context.Context, _ domain.BackupDestinationConfig, _ string, _ *os.File) (string, error) {
		close(started)
		<-ctx.Done()
		return "", errors.New("provider echoed fixture-secret-key")
	}
	s.restart()
	app := s.createApp("volume-backup")
	vol := s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	s.generateInstallationKit("")
	base := "/api/v1/apps/" + app
	path := base + "/volume-backups"
	if got := s.do(http.MethodPost, path, `{"allow_downtime":true}`, withToken(adminToken)); got.status != http.StatusConflict || node.captures.Load() != 0 {
		t.Fatalf("capture without an S3 destination: %d %s", got.status, got.body)
	}
	settings := `{"provider":"custom","endpoint":"https://objects.example","bucket":"archive","region":"us-east-1","access_key":"fixture-access-key","secret_key":"fixture-secret-key"}`
	if got := s.do(http.MethodPut, "/api/v1/backup-destination", settings, withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("configure S3: %d %s", got.status, got.body)
	}
	if got := s.get(path); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated history: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, path, `{"allow_downtime":false}`, withToken(adminToken)); got.status != http.StatusBadRequest || node.captures.Load() != 0 {
		t.Fatalf("capture without consent: %d %s", got.status, got.body)
	}
	got := s.do(http.MethodPost, path, `{"allow_downtime":true}`, withToken(adminToken))
	if got.status != http.StatusAccepted {
		t.Fatalf("start Volume Backup: %d %s", got.status, got.body)
	}
	backup := decode[domain.VolumeBackup](t, got)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("S3 upload never began")
	}
	if got := s.appAction(app, "stop"); got.status != http.StatusOK || field(t, got, "state") != "stopped" {
		t.Fatalf("upload blocked ordinary App operation: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, base, "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("deleted App during upload: %d %s", got.status, got.body)
	}
	s.restartWithReopenedStore()
	got = s.get(path, withToken(adminToken))
	assertNoBackupSecrets(t, got.body)
	history := decode[[]domain.VolumeBackup](t, got)
	if got.status != http.StatusOK || len(history) != 1 || history[0].ID != backup.ID || history[0].Status != domain.VolumeBackupUnprotected || history[0].StagedBytes <= 0 || history[0].Object.Bucket != "archive" || len(history[0].Volumes) != 1 || history[0].Volumes[0].ID != vol {
		t.Fatalf("staging not retained after restart: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, path+"/"+backup.ID, "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("removed unresolved history: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, path+"/"+backup.ID+"/discard", `{"confirm":false}`, withToken(adminToken)); got.status != http.StatusBadRequest || node.discards.Load() != 0 {
		t.Fatalf("discarded staging without consent: %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, path+"/"+backup.ID+"/discard", `{"confirm":true}`, withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("explicit discard: %d %s", got.status, got.body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.get(path+"/"+backup.ID, withToken(adminToken))
		b := decode[domain.VolumeBackup](t, got)
		if b.Status == domain.VolumeBackupDiscarded && b.StagedBytes == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("discard not recorded: %d %s", got.status, got.body)
		}
		time.Sleep(time.Millisecond)
	}
	if node.captures.Load() != 1 || node.discards.Load() != 1 {
		t.Fatal("discard recaptured or did not remove the original staging")
	}
	if got := s.do(http.MethodDelete, base, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("App deletion blocked after resolving staging: %d %s", got.status, got.body)
	}
	if got := s.get(path+"/"+backup.ID, withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("App deletion removed durable history: %d %s", got.status, got.body)
	}
}

func TestVolumeBackupScheduleHTTPConsentValidationAndPersistence(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("daily")
	path := "/api/v1/apps/" + app + "/volume-backup-schedule"
	if got := s.get(path); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated schedule: %d %s", got.status, got.body)
	}
	get := func() domain.VolumeBackupSchedule {
		got := s.get(path, withToken(adminToken))
		if got.status != http.StatusOK {
			t.Fatalf("read schedule: %d %s", got.status, got.body)
		}
		return decode[domain.VolumeBackupSchedule](t, got)
	}
	if got := get(); got.Enabled || got.CaptureTimeoutMinutes != 30 || got.Stale {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	for _, req := range []string{
		`{"time_utc":"02:00","allow_downtime":true}`,
		`{"enabled":true,"time_utc":"02:00"}`,
		`{"enabled":true,"time_utc":"2:00","allow_downtime":true}`,
		`{"enabled":true,"time_utc":"24:00","allow_downtime":true}`,
		`{"enabled":true,"time_utc":"02:00","capture_timeout_minutes":-1,"allow_downtime":true}`,
		`{"enabled":true,"time_utc":"02:00","capture_timeout_minutes":1441,"allow_downtime":true}`,
	} {
		if got := s.do(http.MethodPut, path, req, withToken(adminToken)); got.status != http.StatusBadRequest {
			t.Fatalf("accepted %s: %d %s", req, got.status, got.body)
		}
	}
	req := `{"enabled":true,"time_utc":"04:05","capture_timeout_minutes":42,"allow_downtime":true}`
	if got := s.do(http.MethodPut, path, req, withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("enable schedule: %d %s", got.status, got.body)
	}
	s.restartWithReopenedStore()
	if got := get(); !got.Enabled || got.TimeUTC != "04:05" || got.CaptureTimeoutMinutes != 42 || !got.Stale || got.BlockedReason == "" || got.NextSlotAt == nil {
		t.Fatalf("lost configuration or blocked/stale status: %+v", got)
	}
	if got := s.do(http.MethodPut, path, `{"enabled":false}`, withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("disable schedule: %d %s", got.status, got.body)
	}
	if got := get(); got.Enabled || got.Stale || got.NextSlotAt != nil || got.TimeUTC != "04:05" || got.CaptureTimeoutMinutes != 42 {
		t.Fatalf("unexpected disabled schedule: %+v", got)
	}
	if got := s.do(http.MethodPut, path, req, withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("re-enable schedule: %d %s", got.status, got.body)
	}
	s.enterRecovery("schedule-recovery")
	if got := get(); !got.Enabled || !strings.Contains(got.BlockedReason, "Recovery Mode") {
		t.Fatalf("schedule not visibly suspended in Recovery Mode: %+v", got)
	}
	if got := s.do(http.MethodPut, path, `{"enabled":false}`, withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("Recovery Mode changed the schedule: %d %s", got.status, got.body)
	}
}

type httpVolumeCapture struct {
	directory          string
	capturedAt         time.Time
	artifact           string
	captures, discards atomic.Int32
}

func (n *httpVolumeCapture) VolumeCapture(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
	switch req.Action {
	case service.VolumeCaptureRun:
		n.captures.Add(1)
		var cipher strings.Builder
		if err := volumebackup.Capture(ctx, &cipher, req.Recipient, []volumebackup.Source{{Volume: volumebackup.Volume{ID: req.Volumes[0].ID, MountPath: "/data"}, Directory: n.directory}}); err != nil {
			return service.VolumeCaptureReply{}, err
		}
		n.artifact = cipher.String()
	case service.VolumeCaptureFinish:
		return service.VolumeCaptureReply{PriorState: service.VolumeCaptureRestarted, CapturedAt: n.capturedAt, Bytes: int64(len(n.artifact))}, nil
	}
	return service.VolumeCaptureReply{}, nil
}

func (n *httpVolumeCapture) OpenVolumeCapture(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(n.artifact)), nil
}

func (n *httpVolumeCapture) DiscardVolumeCapture(context.Context, string, string) error {
	n.discards.Add(1)
	n.artifact = ""
	return nil
}
