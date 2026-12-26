package service

import (
	"context"
	"errors"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Recover marks attempts interrupted by a stop before handling requests or ticks.
func (s *InstallationBackupService) Recover(ctx context.Context) error {
	backups, err := s.deps.Store.ListInstallationBackups(ctx)
	if err != nil {
		return err
	}
	for _, b := range backups {
		if b.CompletedAt != nil {
			continue
		}
		// Local paths are published atomically only after ciphertext and metadata are durable.
		if b.Destination != domain.InstallationBackupLocal || b.Release == "" || !s.localAvailable(b.ID) {
			b.Error = "Pantalan stopped before the Installation Backup completed."
		}
		if err := s.finish(ctx, &b); err != nil {
			return err
		}
		if b.Scheduled {
			s.notifyFailure(ctx, b.ID, b.Error)
		}
	}
	return nil
}

// RunSchedule catches up the latest daily slot on startup and checks on its
// own ticks, independent of how long Database Backups take.
func (s *InstallationBackupService) RunSchedule(ctx context.Context, ticks <-chan time.Time) {
	var daily bool
	for ctx.Err() == nil {
		s.backUpDue(ctx, &daily)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case _, ok := <-ticks:
			if !ok {
				return
			}
		}
	}
}

func (s *InstallationBackupService) backUpDue(ctx context.Context, lastKnownDaily *bool) {
	daily, err := s.deps.Store.InstallationBackupDaily(ctx)
	if err != nil {
		if ctx.Err() == nil && *lastKnownDaily {
			s.notifyFailure(ctx, "start", "Could not read the schedule for Installation Backups.")
		}
		s.deps.Log.Error("could not read Installation Backup schedule")
		return
	}
	*lastKnownDaily = daily
	if !daily || !s.work.TryLock() {
		return
	}
	defer s.work.Unlock()

	now := s.deps.Now().UTC()
	const hour = 2
	slot := now.Add(-hour * time.Hour).Truncate(installationBackupPeriod).Add(hour * time.Hour)
	last, err := s.deps.Store.LatestScheduledInstallationBackup(ctx)
	switch {
	case err == nil && !last.StartedAt.Before(slot):
		return
	case err != nil && !errors.Is(err, domain.ErrNotFound):
		s.notifyFailure(ctx, "start", "Could not read the last scheduled Installation Backup attempt.")
		return
	}
	b := domain.InstallationBackup{ID: domain.NewID(), Destination: domain.InstallationBackupS3, Scheduled: true, StartedAt: now}
	if err := s.deps.Store.SaveInstallationBackup(ctx, b); err != nil {
		s.notifyFailure(ctx, "start", "Could not record the start of the scheduled Installation Backup.")
		return
	}
	ready, err := s.readiness(ctx, true)
	if err != nil {
		b.Error = err.Error()
	} else {
		b.Error = ready.blocked(true)
	}
	if b.Error != "" {
		if err := s.finish(ctx, &b); err != nil {
			s.deps.Log.Error("record scheduled Installation Backup result", "err", err)
		}
		s.notifyFailure(ctx, b.ID, b.Error)
		return
	}
	b, err = s.take(ctx, b, ready)
	if err != nil {
		message := b.Error
		if message == "" {
			message = "Could not record the result of the scheduled Installation Backup."
		}
		s.notifyFailure(ctx, b.ID, message)
	}
}

func (s *InstallationBackupService) notifyFailure(ctx context.Context, attempt, message string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	subject := domain.NotificationSubject{ID: "installation", Name: "Installation Backups"}
	if err := s.deps.Notifications.NotifyFailure(ctx, domain.NotificationInstallationBackupFailed, subject, attempt, message); err != nil {
		s.deps.Log.Error("notify scheduled Installation Backup failure", "err", err)
	}
}
