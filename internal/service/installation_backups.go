package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrInstallationBackupFailed = errors.New("Installation Backup failed")

const (
	installationBackupLimit    = 15 * time.Minute
	installationBackupPeriod   = 24 * time.Hour
	installationCaptureFailure = "Could not create an encrypted Installation Backup. Check the installation state and local storage."
)

type InstallationBackupDeps struct {
	Store         InstallationBackupStore
	Keys          InstallationBackupKeyStore
	Destinations  BackupDestinations
	Capture       InstallationBackupCapture
	Upload        BackupUploader
	Notifications *NotificationService
	DataDir       string
	Now           func() time.Time
	Log           *slog.Logger
}

type InstallationBackupService struct {
	deps InstallationBackupDeps
	dir  string
	work sync.Mutex
	wake chan struct{}
}

func NewInstallationBackupService(deps InstallationBackupDeps) *InstallationBackupService {
	return &InstallationBackupService{deps: deps, dir: filepath.Join(deps.DataDir, "installation-backups"), wake: make(chan struct{}, 1)}
}

func (s *InstallationBackupService) Status(ctx context.Context) (domain.InstallationBackupStatus, error) {
	var status domain.InstallationBackupStatus
	daily, err := s.deps.Store.InstallationBackupDaily(ctx)
	if err != nil {
		return status, err
	}
	ready, err := s.readiness(ctx, true)
	if err != nil {
		return status, err
	}
	backups, err := s.deps.Store.ListInstallationBackups(ctx)
	if err != nil {
		return status, err
	}
	status.Daily, status.Backups = daily, backups
	status.HasRecipient = ready.keys.Revision != ""
	status.DestinationConfigured = ready.destination.Destination.Bucket != ""
	status.ScheduleBlocked = ready.blocked(true)
	var lastScheduledSuccess time.Time
	for i := range backups {
		b := &backups[i]
		if b.Scheduled && status.LastScheduledAttempt == nil {
			status.LastScheduledAttempt = b
		}
		if b.ObjectKey != "" && b.CompletedAt != nil {
			if status.LastOffNodeCopy == nil || b.CompletedAt.After(*status.LastOffNodeCopy.CompletedAt) {
				status.LastOffNodeCopy = b
			}
			if b.Scheduled && b.CompletedAt.After(lastScheduledSuccess) {
				lastScheduledSuccess = *b.CompletedAt
			}
		}
		if b.Destination == domain.InstallationBackupLocal && b.CompletedAt != nil {
			b.Available = s.localAvailable(b.ID)
		}
	}
	status.Overdue = daily && (lastScheduledSuccess.IsZero() || s.deps.Now().Sub(lastScheduledSuccess) >= installationBackupPeriod)
	return status, nil
}

type installationBackupReadiness struct {
	keys        domain.InstallationBackupKeyRecord
	destination domain.BackupDestinationConfig
}

func (s *InstallationBackupService) readiness(ctx context.Context, remote bool) (installationBackupReadiness, error) {
	var r installationBackupReadiness
	keys, err := s.deps.Keys.InstallationBackupKeyRecord(ctx)
	if err != nil {
		return r, errors.New("Could not read the Installation Backup recipient")
	}
	r.keys = keys
	if remote {
		r.destination, err = s.deps.Destinations.BackupDestination(ctx)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return r, errors.New("Could not read the S3 Backup destination")
		}
	}
	return r, nil
}

func (r installationBackupReadiness) blocked(scheduled bool) string {
	switch {
	case r.keys.Revision == "":
		return "Set up an Installation Backup recipient first."
	case scheduled && !r.keys.Confirmed:
		return "Confirm safekeeping for the current Recovery Kit before scheduling Installation Backups."
	case scheduled && r.destination.Destination.Bucket == "":
		return "Configure the S3 Backup destination before scheduling Installation Backups."
	default:
		return ""
	}
}

func (s *InstallationBackupService) SetDaily(ctx context.Context, daily bool) error {
	var revision string
	if daily {
		ready, err := s.readiness(ctx, true)
		if err != nil {
			return err
		}
		if reason := ready.blocked(true); reason != "" {
			return fmt.Errorf("%w: %s", domain.ErrConflict, reason)
		}
		revision = ready.keys.Revision
	}
	if err := s.deps.Store.SetInstallationBackupDaily(ctx, daily, revision); err != nil {
		return err
	}
	if daily {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *InstallationBackupService) Create(ctx context.Context, target domain.InstallationBackupTarget) (domain.InstallationBackup, error) {
	if target != domain.InstallationBackupLocal && target != domain.InstallationBackupS3 {
		return domain.InstallationBackup{}, domain.InvalidField("destination", "Choose a local or S3 Installation Backup.")
	}
	if !s.work.TryLock() {
		return domain.InstallationBackup{}, fmt.Errorf("%w: an Installation Backup is already running", domain.ErrConflict)
	}
	defer s.work.Unlock()
	ready, err := s.readiness(ctx, target == domain.InstallationBackupS3)
	if err != nil {
		return domain.InstallationBackup{}, err
	}
	if reason := ready.blocked(false); reason != "" {
		return domain.InstallationBackup{}, fmt.Errorf("%w: %s", domain.ErrConflict, reason)
	}
	if target == domain.InstallationBackupS3 && ready.destination.Destination.Bucket == "" {
		return domain.InstallationBackup{}, fmt.Errorf("%w: configure the S3 Backup destination first", domain.ErrConflict)
	}
	b := domain.InstallationBackup{ID: domain.NewID(), Destination: target, StartedAt: s.deps.Now().UTC()}
	// Persist the local record before publishing: a stop cannot leave a
	// completed encrypted file that is invisible to the Admin.
	if target == domain.InstallationBackupLocal {
		if err := s.deps.Store.SaveInstallationBackup(ctx, b); err != nil {
			return b, err
		}
	}
	return s.take(ctx, b, ready)
}

func (s *InstallationBackupService) take(ctx context.Context, b domain.InstallationBackup, ready installationBackupReadiness) (domain.InstallationBackup, error) {
	takeCtx, cancel := context.WithTimeout(ctx, installationBackupLimit)
	defer cancel()
	b.Error = s.capture(takeCtx, &b, ready)
	if b.Error != "" && ctx.Err() != nil && b.Scheduled {
		b.Error = "Pantalan stopped before the scheduled Installation Backup completed."
	}
	if err := s.finish(ctx, &b); err != nil {
		return b, err
	}
	if b.Error != "" {
		return b, fmt.Errorf("%w: %s", ErrInstallationBackupFailed, b.Error)
	}
	return b, nil
}

func (s *InstallationBackupService) capture(ctx context.Context, b *domain.InstallationBackup, ready installationBackupReadiness) string {
	if s.deps.Capture == nil || os.MkdirAll(s.dir, 0o700) != nil {
		return "Could not prepare storage for the encrypted Installation Backup."
	}
	if b.Destination == domain.InstallationBackupLocal {
		_, err := s.deps.Capture.Create(ctx, s.path(b.ID), b.StartedAt, func(meta domain.InstallationBackupArtifact) error {
			b.Release, b.RecipientFingerprint = meta.Release, meta.RecipientFingerprint
			return s.deps.Store.SaveInstallationBackup(ctx, *b)
		})
		if err != nil {
			return installationCaptureFailure
		}
		b.Available = true
		return ""
	}
	var revision string
	if b.Scheduled {
		revision = ready.keys.Revision
	}
	meta, file, err := s.deps.Capture.Stage(ctx, s.dir, b.StartedAt, revision)
	if errors.Is(err, domain.ErrInstallationBackupRecipientChanged) {
		return "The Installation Backup recipient changed before capture. Confirm the current Recovery Kit."
	}
	if err != nil {
		return installationCaptureFailure
	}
	defer file.Close()
	b.Release, b.RecipientFingerprint = meta.Release, meta.RecipientFingerprint
	if b.Scheduled {
		current, err := s.readiness(ctx, true)
		if err != nil || current.keys.Revision != revision || !current.keys.Confirmed || current.destination != ready.destination {
			return "Backup readiness changed before upload. Check the Recovery Kit and S3 Backup destination."
		}
	}
	key := "installation-backups/" + meta.InstallationID + "/" + installationBackupFilename(b.ID)
	if s.deps.Upload == nil || s.deps.Upload(ctx, ready.destination, key, file) != nil {
		return "S3 upload was not confirmed. Check the Backup destination and its permissions."
	}
	d := ready.destination.Destination
	b.Bucket, b.Endpoint, b.Region, b.ObjectKey = d.Bucket, d.Endpoint, d.Region, key
	return ""
}

func (s *InstallationBackupService) finish(ctx context.Context, b *domain.InstallationBackup) error {
	// Record the outcome even if the request or worker context was canceled.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	at := s.deps.Now().UTC()
	b.CompletedAt = &at
	if err := s.deps.Store.SaveInstallationBackup(saveCtx, *b); err != nil {
		return errors.New("Could not record the Installation Backup outcome")
	}
	return nil
}

func installationBackupFilename(id string) string { return "pantalan-" + id + ".backup" }

func (s *InstallationBackupService) path(id string) string {
	return filepath.Join(s.dir, installationBackupFilename(id))
}

func (s *InstallationBackupService) localAvailable(id string) bool {
	info, err := os.Lstat(s.path(id))
	return err == nil && info.Mode().IsRegular()
}

func (s *InstallationBackupService) localRecord(ctx context.Context, id string) (domain.InstallationBackup, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id {
		return domain.InstallationBackup{}, domain.ErrNotFound
	}
	b, err := s.deps.Store.InstallationBackup(ctx, id)
	if err != nil {
		return b, err
	}
	if b.Destination != domain.InstallationBackupLocal {
		return b, fmt.Errorf("%w: retrieve remote Installation Backups from the bucket; its lifecycle manages expiration", domain.ErrConflict)
	}
	if b.CompletedAt == nil {
		return b, fmt.Errorf("%w: the Installation Backup is still running", domain.ErrConflict)
	}
	return b, nil
}

func (s *InstallationBackupService) Download(ctx context.Context, id string) (*os.File, error) {
	if _, err := s.localRecord(ctx, id); err != nil {
		return nil, err
	}
	path := s.path(id)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return nil, errLocalBackupUnavailable
	}
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errLocalBackupUnavailable
	}
	return file, err
}

func (s *InstallationBackupService) Delete(ctx context.Context, id string) error {
	if _, err := s.localRecord(ctx, id); err != nil {
		return err
	}
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.Open(s.dir)
	if err == nil {
		defer dir.Close()
		err = dir.Sync()
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil // local files do not travel with a restored installation
	}
	if err != nil {
		return err
	}
	return s.deps.Store.DeleteInstallationBackup(ctx, id)
}
