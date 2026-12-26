package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/pantalan"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

const (
	installationBackupsURL    = "/api/v1/installation-backups"
	recoveryKitURL            = "/api/v1/installation-backup-keys"
	installationEnvSecret     = "fixture-installation-webhook-secret"
	installationAdminPassword = "fixture-installation-admin-password"
)

var installationArtifactState = installationbackup.State{
	Snapshot: sqlite.CaptureInstallation,
	Check: func(ctx context.Context, image []byte) (domain.InstallationBackupKeyRecord, error) {
		return sqlite.CheckInstallation(ctx, image, password.ValidHash)
	},
}

func withInstallationCapture(c *seamConfig) {
	c.installationBackupCapture = func(s *seam) service.InstallationBackupCapture {
		t := s.t
		if _, err := dashtls.Generate(t.Context(), s.storeDir, s.clock.Now()); err != nil {
			t.Fatal(err)
		}
		hasher := password.Hasher{}
		s.edges.Hasher = hasher
		hash, err := hasher.Hash(installationAdminPassword)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.CreateAdmin(t.Context(), domain.Admin{Username: "fixture-admin", PasswordHash: hash}); err != nil {
			t.Fatal(err)
		}
		env := filepath.Join(t.TempDir(), "pantalan.env")
		if err := os.WriteFile(env, []byte("PANTALAN_DATA_DIR="+s.storeDir+"\nPANTALAN_ADMIN_TOKEN="+adminToken+"\nPANTALAN_WEBHOOK_SECRET="+installationEnvSecret+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return installationbackup.Capture{
			DataDir: s.storeDir, Release: c.version, State: installationArtifactState,
			Settings: func() (map[string]string, error) { return config.InstalledSettings(env, s.storeDir) },
		}
	}
}

func (s *seam) generateInstallationKit(previous string) httpapi.GeneratedRecoveryKit {
	s.t.Helper()
	got := s.do(http.MethodPost, recoveryKitURL, `{"previous_revision":"`+previous+`"}`, withToken(adminToken))
	var kit httpapi.GeneratedRecoveryKit
	if err := json.Unmarshal([]byte(got.body), &kit); got.status != http.StatusCreated || err != nil {
		s.t.Fatalf("generate Recovery Kit: status %d, decode error %v", got.status, err)
	}
	return kit
}

func (s *seam) confirmInstallationKit(kit httpapi.GeneratedRecoveryKit) {
	s.t.Helper()
	if got := s.do(http.MethodPost, recoveryKitURL+"/confirm", `{"revision":"`+kit.Keys.Revision+`"}`, withToken(adminToken)); got.status != http.StatusNoContent {
		s.t.Fatalf("confirm Recovery Kit: %d %s", got.status, got.body)
	}
}

func (s *seam) installationBackupStatus() domain.InstallationBackupStatus {
	s.t.Helper()
	got := s.get(installationBackupsURL, withToken(adminToken))
	assertNoBackupSecrets(s.t, got.body)
	var status domain.InstallationBackupStatus
	if err := json.Unmarshal([]byte(got.body), &status); got.status != http.StatusOK || err != nil {
		s.t.Fatalf("Installation Backup status: %d %s: %v", got.status, got.body, err)
	}
	return status
}

func (s *seam) createInstallationBackup(destination domain.InstallationBackupTarget) domain.InstallationBackup {
	s.t.Helper()
	got := s.do(http.MethodPost, installationBackupsURL, `{"destination":"`+string(destination)+`"}`, withToken(adminToken))
	assertNoBackupSecrets(s.t, got.body)
	var backup domain.InstallationBackup
	if err := json.Unmarshal([]byte(got.body), &backup); got.status != http.StatusCreated || err != nil {
		s.t.Fatalf("create %s Installation Backup: %d %s: %v", destination, got.status, got.body, err)
	}
	if backup.ID == "" || backup.Destination != destination || backup.Scheduled || backup.CompletedAt == nil || backup.Error != "" {
		s.t.Fatalf("manual %s Installation Backup did not succeed: %+v", destination, backup)
	}
	return backup
}

func assertNoBackupSecrets(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{"fixture-access-key", "fixture-secret-key", installationEnvSecret, "fixture-notification-token", "provider echoed"} {
		if strings.Contains(text, secret) {
			t.Fatal("Installation Backup response, notification or log exposed a secret or raw provider error")
		}
	}
}

func (s *seam) verifyInstallationArtifact(data string, kit httpapi.GeneratedRecoveryKit) {
	s.t.Helper()
	assertNoBackupSecrets(s.t, data)
	if strings.Contains(data, "BEGIN PRIVATE KEY") || strings.Contains(data, "SQLite format 3") {
		s.t.Fatal("Installation Backup exposed identity or SQLite plaintext")
	}
	verified, err := installationArtifactState.Verify(s.t.Context(), strings.NewReader(data), domain.InstallationBackupTrust{
		InstallationID: kit.Keys.InstallationID, SigningFingerprint: kit.Keys.SigningFingerprint, RecoveryKey: kit.RecoveryKey,
	}, pantalanVersion, s.clock.Now())
	if err != nil {
		s.t.Fatalf("verify downloaded Installation Backup: %v", err)
	}
	settings, _ := verified.File("settings.json")
	if !strings.Contains(string(settings), installationEnvSecret) || verified.Release != pantalanVersion || verified.RecipientFingerprint != kit.Keys.RecipientFingerprint {
		s.t.Fatal("valid artifact did not contain the captured settings, Release and recipient")
	}
}

func TestInstallationBackupLocalDownloadRetentionAndDeletion(t *testing.T) {
	s := newSeam(t, withInstallationCapture)
	kit := s.generateInstallationKit("")
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, installationBackupsURL, ""},
		{http.MethodPost, installationBackupsURL, `{"destination":"local"}`},
		{http.MethodPut, installationBackupsURL + "/schedule", `{"daily":true}`},
	} {
		if got := s.do(req.method, req.path, req.body); got.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s: %d, want 401", req.method, req.path, got.status)
		}
	}
	first := s.createInstallationBackup(domain.InstallationBackupLocal)
	path := installationBackupsURL + "/" + first.ID
	if got := s.get(path + "/download"); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download: %d, want 401", got.status)
	}
	if got := s.do(http.MethodDelete, path, ""); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated delete: %d, want 401", got.status)
	}

	s.advanceTo(15, 2, 0)
	second := s.createInstallationBackup(domain.InstallationBackupLocal)
	s.restartWithReopenedStore()
	status := s.installationBackupStatus()
	if len(status.Backups) != 2 || status.LastOffNodeCopy != nil || status.Overdue {
		t.Fatalf("retained local Backups or off-Node status after restart: %+v", status)
	}
	for _, backup := range status.Backups {
		if !backup.Available || backup.RecipientFingerprint != kit.Keys.RecipientFingerprint || backup.Release != pantalanVersion {
			t.Fatalf("retained Backup lost its file or metadata: %+v", backup)
		}
	}
	session, err := s.admins.SignIn(t.Context(), "fixture-admin", installationAdminPassword)
	if err != nil {
		t.Fatalf("sign in as the capture fixture Admin: %v", err)
	}
	got := s.get(path+"/download", withSession(session))
	disposition, params, err := mime.ParseMediaType(got.header.Get("Content-Disposition"))
	if got.status != http.StatusOK || err != nil || disposition != "attachment" || params["filename"] == "" {
		t.Fatalf("download: status %d, disposition %q (%v)", got.status, disposition, err)
	}
	s.verifyInstallationArtifact(got.body, kit)
	if got := s.do(http.MethodDelete, path, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete local Backup: %d %s", got.status, got.body)
	}
	if got := s.get(path+"/download", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Fatalf("download after delete: %d, want 404", got.status)
	}
	if status := s.installationBackupStatus(); len(status.Backups) != 1 || status.Backups[0].ID != second.ID || !status.Backups[0].Available {
		t.Fatalf("deleting one Backup removed or retained the wrong copies: %+v", status)
	}
}

func TestMissingLocalInstallationBackupIsUnavailableAfterRestart(t *testing.T) {
	s := newSeam(t, withInstallationCapture)
	now := s.clock.Now()
	local := domain.InstallationBackup{
		ID: domain.NewID(), Destination: domain.InstallationBackupLocal,
		StartedAt: now, CompletedAt: &now, Release: pantalanVersion,
	}
	remote := local
	remote.ID, remote.Destination = domain.NewID(), domain.InstallationBackupS3
	remote.Bucket, remote.ObjectKey = "off-node", "installation-backups/remote.backup"
	for _, b := range []domain.InstallationBackup{local, remote} {
		if err := s.store.SaveInstallationBackup(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	s.restartWithReopenedStore()

	status := s.installationBackupStatus()
	if len(status.Backups) != 2 || status.LastOffNodeCopy == nil ||
		status.LastOffNodeCopy.ID != remote.ID || status.LastOffNodeCopy.ObjectKey != remote.ObjectKey {
		t.Fatalf("missing local file changed the off-Node receipt or Backup history: %+v", status)
	}
	for _, b := range status.Backups {
		if b.ID == local.ID && (b.Available || b.CompletedAt == nil || b.Error != "") {
			t.Errorf("missing local file did not preserve the original outcome as unavailable: %+v", b)
		}
	}

	got := s.get(installationBackupsURL+"/"+local.ID+"/download", withToken(adminToken))
	if got.status != http.StatusConflict || !strings.Contains(got.body, "isn't available") {
		t.Errorf("download missing local copy = %d %q, want 409 unavailable", got.status, got.body)
	}
}

func TestInstallationBackupManualS3KeepsRetrievalCoordinatesWithoutRemoteDelete(t *testing.T) {
	type uploadedObject struct{ key, data string }
	uploaded := make(chan uploadedObject, 1)
	s := newSeam(t, withInstallationCapture, func(c *seamConfig) {
		c.backupUpload = func(_ context.Context, _ domain.BackupDestinationConfig, key string, f *os.File) error {
			data, err := io.ReadAll(f)
			uploaded <- uploadedObject{key: key, data: string(data)}
			return err
		}
	})
	kit := s.generateInstallationKit("") // Manual copies do not require schedule confirmation.
	s.setBackupDestination()
	copy := s.createInstallationBackup(domain.InstallationBackupS3)
	select {
	case obj := <-uploaded:
		if !strings.HasPrefix(obj.key, "installation-backups/") || copy.ObjectKey != obj.key {
			t.Fatalf("Installation Backup used the Database prefix or recorded the wrong key: %q, recorded %q", obj.key, copy.ObjectKey)
		}
		s.verifyInstallationArtifact(obj.data, kit)
	default:
		t.Fatal("manual S3 copy was reported without an upload")
	}
	if got := s.do(http.MethodDelete, backupDestinationURL, "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("remove S3 destination: %d %s", got.status, got.body)
	}
	path := installationBackupsURL + "/" + copy.ID
	if got := s.do(http.MethodDelete, path, "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("delete remote Backup: %d, want 409", got.status)
	}
	if got := s.get(path+"/download", withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("download remote Backup through Pantalan: %d, want 409", got.status)
	}
	status := s.installationBackupStatus()
	if status.DestinationConfigured || len(status.Backups) != 1 || status.Backups[0].ID != copy.ID || status.LastOffNodeCopy == nil {
		t.Fatalf("successful S3 copy disappeared on destination removal or rejected deletion: %+v", status)
	}
	last := status.LastOffNodeCopy
	if last.ID != copy.ID || last.Available || last.Bucket != "shop-backups" || last.ObjectKey != copy.ObjectKey ||
		last.Endpoint != "https://objects.example.test" || last.Region != "test-1" || last.CompletedAt == nil || !copy.CompletedAt.Equal(*last.CompletedAt) {
		t.Fatalf("manual S3 copy lost its historical retrieval coordinates or asserted availability: %+v", last)
	}
}

func (s *seam) putInstallationSchedule(daily bool) response {
	body := `{"daily":false}`
	if daily {
		body = `{"daily":true}`
	}
	return s.do(http.MethodPut, installationBackupsURL+"/schedule", body, withToken(adminToken))
}

func (s *seam) scheduleInstallationBackup(daily bool) {
	s.t.Helper()
	if got := s.putInstallationSchedule(daily); got.status != http.StatusNoContent {
		s.t.Fatalf("set daily Installation Backup to %v: %d %s", daily, got.status, got.body)
	}
}

// No tick here: these checks must run on enable and restart themselves.
func (s *seam) waitForAutomaticInstallationBackup(after string) domain.InstallationBackupStatus {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := s.installationBackupStatus()
		if last := status.LastOffNodeCopy; last != nil && last.Scheduled && last.ID != after {
			return status
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no automatic Installation Backup after %q: %+v", after, status)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestInstallationBackupDailyChecksAreIndependentOfDatabases(t *testing.T) {
	var uploads atomic.Int32
	uploading, proceed := make(chan struct{}), make(chan struct{}, 1)
	defer close(proceed)
	s := newSeam(t, withInstallationCapture, func(c *seamConfig) {
		c.backupUpload = func(ctx context.Context, _ domain.BackupDestinationConfig, _ string, _ *os.File) error {
			if uploads.Add(1) == 1 {
				close(uploading)
				select {
				case <-proceed:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
	})
	// No Databases: the schedule belongs to this installation, not a workload.
	tick(s.installationBackupTicks)
	if status := s.installationBackupStatus(); status.Daily || status.HasRecipient || status.DestinationConfigured || status.Overdue || status.LastScheduledAttempt != nil || uploads.Load() != 0 {
		t.Fatalf("unconfigured schedule is not inactive: %+v", status)
	}
	s.setBackupDestination()
	kit := s.generateInstallationKit("")
	if got := s.putInstallationSchedule(true); got.status != http.StatusConflict {
		t.Fatalf("enable without confirming Recovery Kit: %d, want 409", got.status)
	}
	s.confirmInstallationKit(kit)
	local := s.createInstallationBackup(domain.InstallationBackupLocal)
	s.scheduleInstallationBackup(true)
	select {
	case <-uploading:
	case <-time.After(5 * time.Second):
		t.Fatal("enabling the schedule did not start an upload")
	}
	if status := s.installationBackupStatus(); !status.Daily || !status.Overdue || status.LastOffNodeCopy != nil {
		t.Fatalf("local capture and unconfirmed upload counted as off-Node protection: %+v", status)
	}
	proceed <- struct{}{}
	status := s.waitForAutomaticInstallationBackup("")
	first := status.LastOffNodeCopy.ID
	if !status.Daily || status.Overdue || !status.HasRecipient || !status.DestinationConfigured || status.ScheduleBlocked != "" || len(status.Backups) != 2 || uploads.Load() != 1 {
		t.Fatalf("enabling the schedule did not catch up exactly once: %+v", status)
	}
	s.advanceTo(3, 1, 59)
	tick(s.installationBackupTicks)
	if uploads.Load() != 1 {
		t.Fatal("second attempt before 02:00 UTC")
	}
	s.advanceTo(3, 2, 0)
	tick(s.installationBackupTicks)
	status = s.installationBackupStatus()
	if status.LastOffNodeCopy == nil || status.LastOffNodeCopy.ID == first || !status.LastOffNodeCopy.StartedAt.Equal(s.clock.Now()) || uploads.Load() != 2 {
		t.Fatalf("daily slot at 02:00 UTC was not uploaded once: %+v", status)
	}
	second := status.LastOffNodeCopy.ID
	s.restartWithReopenedStore()
	tick(s.installationBackupTicks)
	if uploads.Load() != 2 {
		t.Fatal("restarted in the same slot and uploaded again")
	}
	s.advanceTo(7, 4, 0)
	s.restartWithReopenedStore()
	status = s.waitForAutomaticInstallationBackup(second)
	tick(s.installationBackupTicks)
	if len(status.Backups) != 4 || status.Overdue || uploads.Load() != 3 {
		t.Fatalf("restart after missed days did not catch up to the latest slot only: %+v", status)
	}
	if got := s.get(installationBackupsURL+"/"+local.ID+"/download", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("scheduled copies affected local retention: download returned %d", got.status)
	}
	s.scheduleInstallationBackup(false)
	s.advanceTo(9, 2, 0)
	tick(s.installationBackupTicks)
	if status := s.installationBackupStatus(); status.Daily || status.Overdue || uploads.Load() != 3 {
		t.Fatalf("disabled schedule attempted a new copy or warned it was overdue: %+v", status)
	}
}

func TestInstallationBackupRecoversPublishedLocalCopyAndInterruptedSchedule(t *testing.T) {
	s := newSeam(t, withInstallationCapture, func(c *seamConfig) {
		c.backupUpload = func(context.Context, domain.BackupDestinationConfig, string, *os.File) error { return nil }
	})
	kit := s.generateInstallationKit("")
	s.confirmInstallationKit(kit)
	s.setBackupDestination()
	manual := s.createInstallationBackup(domain.InstallationBackupS3)
	s.stop()

	// Reproduce a stop after atomic publication but before recording completion.
	now := s.clock.Now()
	local := domain.InstallationBackup{ID: domain.NewID(), Destination: domain.InstallationBackupLocal, StartedAt: now}
	dir := filepath.Join(s.dataDir, "installation-backups")
	if _, err := s.edges.InstallationBackupCapture.Create(t.Context(), filepath.Join(dir, "pantalan-"+local.ID+".backup"), now, func(meta domain.InstallationBackupArtifact) error {
		local.Release, local.RecipientFingerprint = meta.Release, meta.RecipientFingerprint
		return s.store.SaveInstallationBackup(t.Context(), local)
	}); err != nil {
		t.Fatal(err)
	}
	interrupted := domain.InstallationBackup{ID: domain.NewID(), Destination: domain.InstallationBackupS3, Scheduled: true, StartedAt: now}
	if err := s.store.SaveInstallationBackup(t.Context(), interrupted); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetInstallationBackupDaily(t.Context(), true, kit.Keys.Revision); err != nil {
		t.Fatal(err)
	}
	s.startAfterRestart()
	check := func() {
		t.Helper()
		status := s.installationBackupStatus()
		if last, attempt := status.LastOffNodeCopy, status.LastScheduledAttempt; last == nil || last.ID != manual.ID ||
			attempt == nil || attempt.ID != interrupted.ID || attempt.CompletedAt == nil || attempt.Error == "" || !status.Overdue {
			t.Fatalf("interrupted schedule was lost, replayed or counted as protected by the manual upload: %+v", status)
		}
		var recovered domain.InstallationBackup
		for _, backup := range status.Backups {
			if backup.ID == local.ID {
				recovered = backup
			}
		}
		if recovered.CompletedAt == nil || !recovered.Available || recovered.Error != "" ||
			recovered.Release != pantalanVersion || recovered.RecipientFingerprint != kit.Keys.RecipientFingerprint {
			t.Fatalf("restart lost a published local copy or its signed metadata: %+v", recovered)
		}
		notices := 0
		for _, n := range s.listNotifications() {
			if n.Kind == string(domain.NotificationInstallationBackupFailed) {
				notices++
			}
		}
		if notices != 1 {
			t.Fatalf("got %d interruption notifications; want 1", notices)
		}
	}
	check()
	got := s.get(installationBackupsURL+"/"+local.ID+"/download", withToken(adminToken))
	if got.status != http.StatusOK {
		t.Fatalf("download recovered local copy: %d", got.status)
	}
	s.verifyInstallationArtifact(got.body, kit)
	s.restartWithReopenedStore()
	check()
}

type failingInstallationScheduleStore struct {
	pantalan.Store
	unreadable atomic.Bool
}

func (s *failingInstallationScheduleStore) InstallationBackupDaily(ctx context.Context) (bool, error) {
	if s.unreadable.Load() {
		return false, errors.New("fixture-secret-key")
	}
	return s.Store.InstallationBackupDaily(ctx)
}

func TestInstallationBackupNotifiesWhenEnabledScheduleBecomesUnreadable(t *testing.T) {
	s := newSeam(t, withInstallationCapture, func(c *seamConfig) {
		c.backupUpload = func(context.Context, domain.BackupDestinationConfig, string, *os.File) error { return nil }
	})
	store := &failingInstallationScheduleStore{Store: s.edges.Store}
	s.edges.Store = store
	s.restart()
	s.confirmInstallationKit(s.generateInstallationKit(""))
	s.setBackupDestination()
	hook := s.webhookAt("chat.example.test")
	if got := s.setWebhook("https://chat.example.test/hooks/pantalan"); got.status != http.StatusOK {
		t.Fatalf("configure Notification Webhook: %d", got.status)
	}
	s.scheduleInstallationBackup(true)
	s.waitForAutomaticInstallationBackup("")
	store.unreadable.Store(true)
	tick(s.installationBackupTicks)
	call := hook.nextCall(t)
	payload, err := json.Marshal(call.body)
	if err != nil || !strings.Contains(string(payload), "Could not read the schedule for Installation Backups.") {
		t.Fatalf("webhook did not explain schedule read failure: %v", err)
	}
	assertNoBackupSecrets(t, string(payload))
	for _, n := range s.listNotifications() {
		if n.Kind == string(domain.NotificationInstallationBackupFailed) && strings.Contains(n.Message, "Could not read the schedule") {
			return
		}
	}
	t.Fatal("no Admin notification for schedule read failure")
}

type pausedInstallationCapture struct {
	service.InstallationBackupCapture
	at             time.Time
	staged, resume chan struct{}
}

func (p pausedInstallationCapture) Stage(ctx context.Context, dir string, now time.Time, revision string) (domain.InstallationBackupArtifact, *os.File, error) {
	meta, file, err := p.InstallationBackupCapture.Stage(ctx, dir, now, revision)
	if err == nil && now.Equal(p.at) {
		close(p.staged)
		select {
		case <-p.resume:
		case <-ctx.Done():
			file.Close()
			return meta, nil, ctx.Err()
		}
	}
	return meta, file, err
}

func TestInstallationBackupScheduleReportsFailuresAndRecovers(t *testing.T) {
	var failUpload atomic.Bool
	var uploads atomic.Int32
	rotation := pausedInstallationCapture{
		at:     time.Date(2026, 1, 5, 2, 0, 0, 0, time.UTC),
		staged: make(chan struct{}),
		resume: make(chan struct{}, 1),
	}
	defer close(rotation.resume)
	s := newSeam(t, func(c *seamConfig) {
		withInstallationCapture(c)
		fixture := c.installationBackupCapture
		c.installationBackupCapture = func(s *seam) service.InstallationBackupCapture {
			rotation.InstallationBackupCapture = fixture(s)
			return rotation
		}
		c.backupUpload = func(_ context.Context, cfg domain.BackupDestinationConfig, _ string, _ *os.File) error {
			uploads.Add(1)
			if failUpload.Load() {
				return errors.New("provider echoed " + cfg.SecretKey + " " + cfg.AccessKey)
			}
			return nil
		}
	})
	kit := s.generateInstallationKit("")
	s.confirmInstallationKit(kit)
	if got := s.putInstallationSchedule(true); got.status != http.StatusConflict {
		t.Fatalf("enable without S3: %d, want 409", got.status)
	}
	hook := s.webhookAt("chat.example.test")
	if got := s.setWebhook("https://chat.example.test/hooks/pantalan?key=fixture-notification-token"); got.status != http.StatusOK {
		t.Fatalf("configure Notification Webhook: %d", got.status)
	}
	s.setBackupDestination()
	s.scheduleInstallationBackup(true)
	prior := s.waitForAutomaticInstallationBackup("").LastOffNodeCopy
	if prior.CompletedAt == nil {
		t.Fatal("successful copy has no timestamp")
	}

	const failureKind = "installation_backup_failed"
	failures := 0
	checkFailure := func(blocked, overdue bool, wantUploads int32) {
		t.Helper()
		failures++
		status := s.installationBackupStatus()
		attempt, last := status.LastScheduledAttempt, status.LastOffNodeCopy
		if !status.Daily || (status.ScheduleBlocked != "") != blocked || status.Overdue != overdue ||
			attempt == nil || !attempt.Scheduled || attempt.Destination != domain.InstallationBackupS3 || attempt.Error == "" || attempt.ObjectKey != "" ||
			!attempt.StartedAt.Equal(s.clock.Now()) || last == nil || last.ID != prior.ID || last.CompletedAt == nil || !last.CompletedAt.Equal(*prior.CompletedAt) || uploads.Load() != wantUploads {
			t.Fatalf("scheduled failure lost readiness, attempt or last successful timestamp: %+v (uploads=%d)", status, uploads.Load())
		}
		call := hook.nextCall(t)
		payload, err := json.Marshal(call.body)
		if err != nil || !strings.Contains(string(payload), `"kind":"`+failureKind+`"`) {
			t.Fatalf("failure webhook did not carry the Installation Backup failure kind: %v", err)
		}
		assertNoBackupSecrets(t, string(payload))
		var seen int
		for _, n := range s.listNotifications() {
			if n.Kind == failureKind {
				seen++
				assertNoBackupSecrets(t, n.Message)
			}
		}
		if seen != failures {
			t.Fatalf("got %d Installation Backup failure Notifications, want %d", seen, failures)
		}
		assertNoBackupSecrets(t, s.notifyLog.String())
	}

	if got := s.do(http.MethodDelete, backupDestinationURL, "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("remove S3 destination: %d", got.status)
	}
	s.advanceTo(3, 2, 0)
	tick(s.installationBackupTicks)
	checkFailure(true, false, 1)

	s.setBackupDestination()
	failUpload.Store(true)
	s.advanceTo(4, 2, 0)
	tick(s.installationBackupTicks)
	checkFailure(false, true, 2)

	failUpload.Store(false)
	s.advanceTo(5, 2, 0)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-rotation.staged:
	case s.installationBackupTicks <- time.Time{}:
	case <-timer.C:
		t.Fatal("scheduler did not check the new slot")
	}
	select {
	case <-rotation.staged:
	case <-timer.C:
		t.Fatal("scheduled capture did not reach staging before rotation")
	}
	replacement := s.generateInstallationKit(kit.Keys.Revision)
	rotation.resume <- struct{}{}
	tick(s.installationBackupTicks)
	checkFailure(true, true, 2)
	s.confirmInstallationKit(replacement)
	tick(s.installationBackupTicks)
	if uploads.Load() != 2 {
		t.Fatal("confirming the replacement recipient retried an already-attempted slot")
	}

	s.advanceTo(6, 2, 0)
	tick(s.installationBackupTicks)
	status := s.installationBackupStatus()
	last, attempt := status.LastOffNodeCopy, status.LastScheduledAttempt
	if status.ScheduleBlocked != "" || status.Overdue || last == nil || last.CompletedAt == nil || !last.CompletedAt.Equal(s.clock.Now()) ||
		last.RecipientFingerprint != replacement.Keys.RecipientFingerprint || last.Release != pantalanVersion || attempt == nil || attempt.ID != last.ID || attempt.Error != "" || uploads.Load() != 3 {
		t.Fatalf("successful copy did not clear the warning and replace the old timestamp and recipient: %+v", status)
	}
}
