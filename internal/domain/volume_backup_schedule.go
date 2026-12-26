package domain

import "time"

type VolumeBackupScheduleConfig struct {
	Enabled               bool   `json:"enabled"`
	TimeUTC               string `json:"time_utc"`
	CaptureTimeoutMinutes int    `json:"capture_timeout_minutes"`
}

type VolumeBackupSlotStatus string

const (
	VolumeBackupSlotRunning   VolumeBackupSlotStatus = "running"
	VolumeBackupSlotProtected VolumeBackupSlotStatus = "protected"
	VolumeBackupSlotFailed    VolumeBackupSlotStatus = "failed"
	VolumeBackupSlotSkipped   VolumeBackupSlotStatus = "skipped"
	VolumeBackupSlotMissed    VolumeBackupSlotStatus = "missed"
)

// VolumeBackupSlot describes the last daily window, including windows that never stopped the App.
type VolumeBackupSlot struct {
	ScheduledAt time.Time              `json:"scheduled_at"`
	Status      VolumeBackupSlotStatus `json:"status"`
	Reason      string                 `json:"reason,omitempty"`
	BackupID    string                 `json:"backup_id,omitempty"`
}

// VolumeBackupSchedule reports daily downtime consent and protection health independently of backup history.
type VolumeBackupSchedule struct {
	VolumeBackupScheduleConfig `tstype:",extends"`
	NextSlotAt                 *time.Time        `json:"next_slot_at,omitempty"`
	LastSlot                   *VolumeBackupSlot `json:"last_slot,omitempty"`
	BlockedReason              string            `json:"blocked_reason,omitempty"`
	LastProtectedAt            *time.Time        `json:"last_protected_at,omitempty"`
	Stale                      bool              `json:"stale"`
}
