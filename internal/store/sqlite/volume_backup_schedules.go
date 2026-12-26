package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const volumeBackupScheduleColumns = `app_id, enabled, time_utc, capture_timeout_minutes, configured_at, revision, awaiting_service, last_protected_at, stale_notified`

func (s *Store) GetVolumeBackupSchedule(ctx context.Context, app string) (service.VolumeBackupScheduleRecord, error) {
	return scanBackupSchedule(s.db.QueryRowContext(ctx, `SELECT `+volumeBackupScheduleColumns+` FROM volume_backup_schedules WHERE app_id = ?`, app))
}

func (s *Store) ListVolumeBackupSchedules(ctx context.Context) ([]service.VolumeBackupScheduleRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+volumeBackupScheduleColumns+` FROM volume_backup_schedules WHERE enabled ORDER BY time_utc, app_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var schedules []service.VolumeBackupScheduleRecord
	for rows.Next() {
		schedule, err := scanBackupSchedule(rows)
		if err != nil {
			return nil, err
		}
		schedules = append(schedules, schedule)
	}
	return schedules, rows.Err()
}

func scanBackupSchedule(row scanner) (r service.VolumeBackupScheduleRecord, err error) {
	var configured, protected int64
	err = row.Scan(&r.AppID, &r.Enabled, &r.TimeUTC, &r.CaptureTimeoutMinutes, &configured, &r.Revision, &r.AwaitingService, &protected, &r.StaleNotified)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	}
	r.ConfiguredAt = time.Unix(0, configured).UTC()
	if protected != 0 {
		r.LastProtectedAt = time.Unix(protected, 0).UTC()
	}
	return r, err
}

func (s *Store) SaveVolumeBackupSchedule(ctx context.Context, app string, cfg domain.VolumeBackupScheduleConfig, now time.Time) error {
	_, err := s.execDurableBackup(ctx, `INSERT INTO volume_backup_schedules (app_id, enabled, time_utc, capture_timeout_minutes, configured_at, revision)
 VALUES (?, ?, ?, ?, ?, 1) ON CONFLICT(app_id) DO UPDATE SET
 enabled = excluded.enabled, time_utc = excluded.time_utc, capture_timeout_minutes = excluded.capture_timeout_minutes,
 configured_at = CASE WHEN enabled != excluded.enabled OR time_utc != excluded.time_utc THEN excluded.configured_at ELSE configured_at END,
 revision = revision + 1,
 stale_notified = CASE WHEN enabled != excluded.enabled THEN 0 ELSE stale_notified END
 WHERE enabled != excluded.enabled OR time_utc != excluded.time_utc OR capture_timeout_minutes != excluded.capture_timeout_minutes`,
		app, cfg.Enabled, cfg.TimeUTC, cfg.CaptureTimeoutMinutes, now.UnixNano())
	return err
}

func (s *Store) SetVolumeBackupScheduleHold(ctx context.Context, app string, awaitingService bool) error {
	return setVolumeBackupScheduleHold(ctx, s.execDurableBackup, app, awaitingService)
}

func setVolumeBackupScheduleHold(ctx context.Context, exec func(context.Context, string, ...any) (sql.Result, error), app string, awaitingService bool) error {
	if !awaitingService {
		_, err := exec(ctx, `UPDATE volume_backup_schedules SET awaiting_service = 0, revision = revision + 1 WHERE app_id = ? AND awaiting_service`, app)
		return err
	}
	_, err := exec(ctx, `INSERT INTO volume_backup_schedules (app_id, awaiting_service) VALUES (?, 1)
		ON CONFLICT(app_id) DO UPDATE SET awaiting_service = 1, revision = revision + 1 WHERE NOT awaiting_service`, app)
	return err
}

func (s *Store) MarkVolumeBackupStaleNotified(ctx context.Context, r service.VolumeBackupScheduleRecord) error {
	var protected int64
	if !r.LastProtectedAt.IsZero() {
		protected = r.LastProtectedAt.Unix()
	}
	_, err := s.execDurableBackup(ctx, `UPDATE volume_backup_schedules SET stale_notified = 1 WHERE app_id = ? AND revision = ? AND last_protected_at = ?`, r.AppID, r.Revision, protected)
	return err
}

func (s *Store) ClaimVolumeBackupSlot(ctx context.Context, r service.VolumeBackupScheduleRecord, slot domain.VolumeBackupSlot) (bool, error) {
	res, err := s.execDurableBackup(ctx, `INSERT INTO volume_backup_slots (app_id, utc_day, scheduled_at, status, reason, backup_id)
 SELECT app_id, ?, ?, ?, ?, ? FROM volume_backup_schedules WHERE app_id = ? AND revision = ? AND enabled
 ON CONFLICT DO NOTHING`, slot.ScheduledAt.Unix()/86400, slot.ScheduledAt.Unix(), slot.Status, slot.Reason, slot.BackupID, r.AppID, r.Revision)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

const volumeBackupSlotColumns = `app_id, scheduled_at, status, reason, backup_id`

func (s *Store) LatestVolumeBackupSlot(ctx context.Context, app string) (service.VolumeBackupSlotRecord, error) {
	return scanBackupSlot(s.db.QueryRowContext(ctx, `SELECT `+volumeBackupSlotColumns+` FROM volume_backup_slots WHERE app_id = ? ORDER BY utc_day DESC LIMIT 1`, app))
}

func (s *Store) PendingVolumeBackupSlots(ctx context.Context) ([]service.VolumeBackupSlotRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+volumeBackupSlotColumns+` FROM volume_backup_slots WHERE notified = 0 ORDER BY utc_day, app_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slots []service.VolumeBackupSlotRecord
	for rows.Next() {
		slot, err := scanBackupSlot(rows)
		if err != nil {
			return nil, err
		}
		slots = append(slots, slot)
	}
	return slots, rows.Err()
}

func scanBackupSlot(row scanner) (r service.VolumeBackupSlotRecord, err error) {
	var at int64
	err = row.Scan(&r.AppID, &at, &r.Status, &r.Reason, &r.BackupID)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	}
	r.ScheduledAt = time.Unix(at, 0).UTC()
	return r, err
}

func (s *Store) FailInterruptedVolumeBackupSlot(ctx context.Context, r service.VolumeBackupSlotRecord) (bool, error) {
	res, err := s.execDurableBackup(ctx, `UPDATE volume_backup_slots SET status = 'failed', reason = ?, backup_id = ''
		WHERE app_id = ? AND scheduled_at = ? AND status = 'running'`, r.Reason, r.AppID, r.ScheduledAt.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) MarkVolumeBackupSlotNotified(ctx context.Context, r service.VolumeBackupSlotRecord) error {
	_, err := s.execDurableBackup(ctx, `UPDATE volume_backup_slots SET notified = 1 WHERE app_id = ? AND scheduled_at = ?`, r.AppID, r.ScheduledAt.Unix())
	return err
}
