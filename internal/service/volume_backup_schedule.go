package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	volumeBackupDay                 = 24 * time.Hour
	volumeBackupWindow              = 30 * time.Minute
	volumeBackupStaleAfter          = 48 * time.Hour
	volumeBackupCaptureDefault      = 30 * time.Minute
	maxVolumeCaptures               = 2
	volumeBackupWindowMissedMessage = "The 30-minute UTC capture window closed before the App could be captured."
)

var (
	errVolumeCaptureBusy        = fmt.Errorf("%w: waiting for a Volume capture turn", domain.ErrConflict)
	errVolumeBackupAwaitingApp  = fmt.Errorf("%w: explicitly return the App to service before scheduled Volume Backups resume", domain.ErrConflict)
	errVolumeBackupSlotChanged  = fmt.Errorf("%w: the Volume Backup slot was already handled or the schedule changed", domain.ErrConflict)
	ErrVolumeBackupWindowMissed = errors.New(volumeBackupWindowMissedMessage)
)

// VolumeBackupScheduleRecord is the durable schedule and protection watermark.
type VolumeBackupScheduleRecord struct {
	domain.VolumeBackupScheduleConfig
	AppID                          string
	Revision                       int64
	ConfiguredAt, LastProtectedAt  time.Time
	StaleNotified, AwaitingService bool
}

type VolumeBackupSlotRecord struct {
	domain.VolumeBackupSlot
	AppID string
}

type scheduledVolumeCapture struct {
	schedule VolumeBackupScheduleRecord
	slot     domain.VolumeBackupSlot
}

func (d *Deployer) VolumeBackupSchedule(ctx context.Context, app string) (domain.VolumeBackupSchedule, error) {
	if _, err := d.deps.Apps.GetApp(ctx, app); err != nil {
		return domain.VolumeBackupSchedule{}, err
	}
	store := d.deps.VolumeBackupSchedules
	r, err := store.GetVolumeBackupSchedule(ctx, app)
	if errors.Is(err, domain.ErrNotFound) {
		r.VolumeBackupScheduleConfig = domain.VolumeBackupScheduleConfig{TimeUTC: "02:00", CaptureTimeoutMinutes: int(volumeBackupCaptureDefault / time.Minute)}
	} else if err != nil {
		return domain.VolumeBackupSchedule{}, err
	}
	view := domain.VolumeBackupSchedule{VolumeBackupScheduleConfig: r.VolumeBackupScheduleConfig}
	if !r.LastProtectedAt.IsZero() {
		view.LastProtectedAt = &r.LastProtectedAt
	}
	last, err := store.LatestVolumeBackupSlot(ctx, app)
	if err == nil {
		view.LastSlot = &last.VolumeBackupSlot
	} else if !errors.Is(err, domain.ErrNotFound) {
		return view, err
	}
	if !r.Enabled {
		return view, nil
	}
	now := d.deps.Now().UTC()
	view.Stale = r.stale(now)
	next := r.latestSlot(now)
	if next.Before(r.ConfiguredAt) || !now.Before(next.Add(volumeBackupWindow)) ||
		last.ScheduledAt.Truncate(volumeBackupDay).Equal(next.Truncate(volumeBackupDay)) {
		next = next.Add(volumeBackupDay)
	}
	if last.ScheduledAt.Truncate(volumeBackupDay).Equal(next.Truncate(volumeBackupDay)) {
		next = next.Add(volumeBackupDay)
	}
	view.NextSlotAt = &next
	view.BlockedReason, err = d.volumeBackupScheduleBlock(ctx, r)
	return view, err
}

func (d *Deployer) SetVolumeBackupSchedule(ctx context.Context, app string, cfg domain.VolumeBackupScheduleConfig, allowDowntime bool) (domain.VolumeBackupSchedule, error) {
	if d.deps.Recovery != nil {
		return domain.VolumeBackupSchedule{}, ErrRecoveryConflict
	}
	if _, err := d.deps.Apps.GetApp(ctx, app); err != nil {
		return domain.VolumeBackupSchedule{}, err
	}
	if cfg.Enabled && !allowDowntime {
		return domain.VolumeBackupSchedule{}, domain.InvalidField("allow_downtime", "Confirm that daily Volume Backups may stop the App.")
	}
	if !cfg.Enabled && cfg.TimeUTC == "" {
		current, err := d.VolumeBackupSchedule(ctx, app)
		if err != nil {
			return domain.VolumeBackupSchedule{}, err
		}
		cfg.TimeUTC = current.TimeUTC
		if cfg.CaptureTimeoutMinutes == 0 {
			cfg.CaptureTimeoutMinutes = current.CaptureTimeoutMinutes
		}
	}
	at, err := time.Parse("15:04", cfg.TimeUTC)
	if err != nil || at.Format("15:04") != cfg.TimeUTC {
		return domain.VolumeBackupSchedule{}, domain.InvalidField("time_utc", "Use a UTC time in HH:MM format (00:00–23:59).")
	}
	if cfg.CaptureTimeoutMinutes == 0 {
		cfg.CaptureTimeoutMinutes = int(volumeBackupCaptureDefault / time.Minute)
	}
	if cfg.CaptureTimeoutMinutes < 1 || cfg.CaptureTimeoutMinutes > 1440 {
		return domain.VolumeBackupSchedule{}, domain.InvalidField("capture_timeout_minutes", "Choose a capture timeout from 1 to 1440 minutes.")
	}
	d.starting.RLock()
	err = d.deps.VolumeBackupSchedules.SaveVolumeBackupSchedule(ctx, app, cfg, d.deps.Now().UTC())
	d.starting.RUnlock()
	if err != nil {
		return domain.VolumeBackupSchedule{}, err
	}
	return d.VolumeBackupSchedule(ctx, app)
}

func (r VolumeBackupScheduleRecord) latestSlot(now time.Time) time.Time {
	at, _ := time.Parse("15:04", r.TimeUTC) // validated before persistence
	slot := now.Truncate(volumeBackupDay).Add(time.Duration(at.Hour())*time.Hour + time.Duration(at.Minute())*time.Minute)
	if slot.After(now) {
		slot = slot.Add(-volumeBackupDay)
	}
	return slot
}

func (r VolumeBackupScheduleRecord) stale(now time.Time) bool {
	return r.LastProtectedAt.IsZero() || !now.Before(r.LastProtectedAt.Add(volumeBackupStaleAfter))
}

func (d *Deployer) volumeBackupScheduleBlock(ctx context.Context, r VolumeBackupScheduleRecord) (string, error) {
	if d.deps.Recovery != nil {
		return volumeBackupScheduleReason(ErrRecoveryConflict), nil
	}
	d.starting.RLock()
	defer d.starting.RUnlock()
	if err := d.checkAppVolumeOperation(ctx, r.AppID); err != nil {
		if !errors.Is(err, domain.ErrConflict) {
			return "", err
		}
		return volumeBackupScheduleReason(err), nil
	}
	if r.AwaitingService {
		return volumeBackupScheduleReason(errVolumeBackupAwaitingApp), nil
	}
	if err := d.allowVolumeBackup(); err != nil {
		return volumeBackupScheduleReason(err), nil
	}
	d.volumeBackupMu.Lock()
	b, err := d.outstandingVolumeBackup(ctx, r.AppID)
	d.volumeBackupMu.Unlock()
	if err == nil && b.Status != domain.VolumeBackupRunning && b.Outstanding() {
		return "Resolve the previous Volume Backup's staged data by retrying or discarding it.", nil
	}
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	if _, err := d.volumeBackupDestination(ctx); err != nil {
		if !errors.Is(err, domain.ErrConflict) {
			return "", err
		}
		return "Configure an S3 Backup destination before the next window.", nil
	}
	if _, err := d.volumeCapturePlan(ctx, r.AppID, ""); err != nil {
		if !errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrNotFound) {
			return "", err
		}
		return volumeBackupScheduleReason(err), nil
	}
	return "", nil
}

// RunVolumeBackupSchedules checks immediately after startup, then on its own ticks.
func (d *Deployer) RunVolumeBackupSchedules(ctx context.Context, ticks <-chan time.Time) {
	booted := d.deps.Now().UTC()
	for ctx.Err() == nil {
		if err := d.CheckVolumeBackupSchedules(ctx, booted); err != nil && ctx.Err() == nil {
			d.deps.Log.Error("check Volume Backup schedules", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
		}
	}
}

// CheckVolumeBackupSchedules makes one pass. A slot before boot is reported, not replayed.
func (d *Deployer) CheckVolumeBackupSchedules(ctx context.Context, booted time.Time) error {
	if d.deps.Recovery != nil {
		return nil
	}
	d.volumeScheduleMu.Lock()
	defer d.volumeScheduleMu.Unlock()
	store := d.deps.VolumeBackupSchedules
	schedules, err := store.ListVolumeBackupSchedules(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for _, r := range schedules {
		now := d.deps.Now().UTC()
		if r.stale(now) && !r.StaleNotified {
			err := d.notifyVolumeSchedule(ctx, r.AppID, domain.NotificationVolumeBackupStale, "stale", "There is no confirmed off-Node Volume Backup from the last 48 hours.")
			if err == nil {
				err = store.MarkVolumeBackupStaleNotified(ctx, r)
			}
			if err != nil {
				problems = append(problems, err)
			}
		}
		if err := d.checkVolumeBackupSlot(ctx, r, now, booted); err != nil {
			problems = append(problems, err)
		}
	}
	pending, err := store.PendingVolumeBackupSlots(ctx)
	if err != nil {
		return errors.Join(append(problems, err)...)
	}
	for _, slot := range pending {
		if err := d.updateVolumeBackupSlot(ctx, slot); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func (d *Deployer) checkVolumeBackupSlot(ctx context.Context, r VolumeBackupScheduleRecord, now, booted time.Time) error {
	slot := domain.VolumeBackupSlot{ScheduledAt: r.latestSlot(now)}
	if slot.ScheduledAt.Before(r.ConfiguredAt) {
		return nil
	}
	last, err := d.deps.VolumeBackupSchedules.LatestVolumeBackupSlot(ctx, r.AppID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if !last.ScheduledAt.Truncate(volumeBackupDay).Before(slot.ScheduledAt.Truncate(volumeBackupDay)) {
		return nil
	}
	switch {
	case !now.Before(slot.ScheduledAt.Add(volumeBackupWindow)):
		slot.Status, slot.Reason = domain.VolumeBackupSlotMissed, volumeBackupWindowMissedMessage
	case slot.ScheduledAt.Before(booted):
		slot.Status, slot.Reason = domain.VolumeBackupSlotMissed, "Pantalan was not running when the daily window opened; downtime is not replayed after restart."
	default:
		_, err := d.StartVolumeBackup(ctx, r.AppID, VolumeBackupOptions{
			Origin: domain.VolumeBackupScheduled, AllowDowntime: true,
			CaptureTimeout: time.Duration(r.CaptureTimeoutMinutes) * time.Minute, schedule: &scheduledVolumeCapture{schedule: r, slot: slot},
		})
		if err == nil || errors.Is(err, errVolumeCaptureBusy) || errors.Is(err, errVolumeBackupSlotChanged) {
			return nil
		}
		slot.Status, slot.Reason = domain.VolumeBackupSlotSkipped, volumeBackupScheduleReason(err)
		if errors.Is(err, ErrVolumeBackupWindowMissed) {
			slot.Status = domain.VolumeBackupSlotMissed
		}
	}
	_, err = d.deps.VolumeBackupSchedules.ClaimVolumeBackupSlot(ctx, r, slot)
	return err
}

func (d *Deployer) updateVolumeBackupSlot(ctx context.Context, slot VolumeBackupSlotRecord) error {
	store := d.deps.VolumeBackupSchedules
	if slot.Status == domain.VolumeBackupSlotRunning {
		// Reading history reconciles interrupted workers. Writing a backup
		// outcome also records the slot's result in the same store write.
		if _, err := d.VolumeBackup(ctx, slot.AppID, slot.BackupID); !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		slot.Status, slot.Reason = domain.VolumeBackupSlotFailed, "The scheduled capture was reserved but did not start."
		changed, err := store.FailInterruptedVolumeBackupSlot(ctx, slot)
		if err != nil || !changed {
			return err
		}
	}
	if slot.Status != domain.VolumeBackupSlotProtected {
		if err := d.notifyVolumeSchedule(ctx, slot.AppID, domain.NotificationVolumeBackupFailed, slot.ScheduledAt.Format(time.RFC3339), slot.Reason); err != nil {
			return err
		}
	}
	return store.MarkVolumeBackupSlotNotified(ctx, slot)
}

func (d *Deployer) notifyVolumeSchedule(ctx context.Context, appID string, kind domain.NotificationKind, key, message string) error {
	if d.deps.Notifications == nil {
		return nil
	}
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	subject := domain.NotificationSubject{ID: app.ID, AppID: app.ID, Name: app.Name, ProjectID: app.ProjectID}
	if d.deps.Projects != nil {
		subject.ProjectName = projectName(ctx, d.deps.Projects, app.ProjectID)
	}
	return d.deps.Notifications.NotifyFailure(ctx, kind, subject, key, "Volume Backup of "+app.Name+": "+message)
}

func (d *Deployer) checkVolumeBackupCaptureWindow(ctx context.Context, s *scheduledVolumeCapture, deadline time.Time) error {
	current, err := d.deps.VolumeBackupSchedules.GetVolumeBackupSchedule(ctx, s.schedule.AppID)
	if err != nil {
		return err
	}
	if current.Revision != s.schedule.Revision || !current.Enabled {
		return errVolumeBackupSlotChanged
	}
	if current.AwaitingService {
		return errVolumeBackupAwaitingApp
	}
	if !d.deps.Now().Before(deadline) {
		return ErrVolumeBackupWindowMissed
	}
	return nil
}

func volumeBackupScheduleReason(err error) string {
	switch {
	case errors.Is(err, ErrVolumeBackupWindowMissed):
		return volumeBackupWindowMissedMessage
	case errors.Is(err, ErrRecoveryConflict):
		return "Volume Backups are suspended in Recovery Mode."
	case errors.Is(err, errVolumeBackupSlotChanged):
		return "The Volume Backup schedule changed before capture."
	case errors.Is(err, errVolumeBackupOutstanding):
		return "Wait for the current Volume Backup or resolve its staged data by retrying or discarding it."
	case errors.Is(err, errVolumeBackupAwaitingApp):
		return "Explicitly return the restored App to service before scheduled Volume Backups resume."
	case errors.Is(err, ErrVolumeSetReconcile):
		return "Reconcile the unfinished Volume Restore before scheduled Volume Backups resume."
	case errors.Is(err, ErrAppVolumeOperation):
		return "Resolve the App's Volume operation before taking a Volume Backup."
	case errors.Is(err, errNotLive):
		return "Deploy the App before taking a Volume Backup."
	case errors.Is(err, errVolumeBackupDestination):
		return "Configure an S3 Backup destination before the next window."
	case errors.Is(err, errNodeMovePending):
		return "Wait for the App's move to finish."
	case errors.Is(err, errNodeBusy):
		return "The App Node is busy with other work."
	case errors.Is(err, errVolumeCaptureWindowUnsupported):
		return "Update the App Node before allowing scheduled downtime."
	case errors.Is(err, errUpgrading):
		return "An Upgrade is running."
	default:
		return "Check the App's Deployments, active Volumes, App Node, Backup keys and S3 destination."
	}
}

// The capture turn never waits; a scheduled App waits in its durable window,
// not in a worker. Prior-state handling keeps the turn, uploading does not.
func (d *Deployer) takeVolumeCaptureTurn(ctx context.Context, node string) (func(), error) {
	d.volumeCaptureMu.Lock()
	if len(d.volumeCaptureNodes) >= maxVolumeCaptures || d.volumeCaptureNodes[node] {
		d.volumeCaptureMu.Unlock()
		return nil, errVolumeCaptureBusy
	}
	d.volumeCaptureNodes[node] = true
	d.volumeCaptureMu.Unlock()
	release := func() {
		d.volumeCaptureMu.Lock()
		delete(d.volumeCaptureNodes, node)
		d.volumeCaptureMu.Unlock()
	}
	pending, err := d.deps.VolumeCaptures.PendingVolumeCaptures(ctx, node)
	if err != nil {
		release()
		return nil, err
	}
	if len(pending) != 0 {
		// After link loss a previous capture may still own the App Node.
		release()
		return nil, errVolumeCaptureBusy
	}
	return release, nil
}
