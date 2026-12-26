package domain

import "time"

type VolumeBackupOrigin string

const (
	VolumeBackupManual    VolumeBackupOrigin = "manual"
	VolumeBackupScheduled VolumeBackupOrigin = "scheduled"
)

type VolumeBackupStatus string

const (
	VolumeBackupRunning     VolumeBackupStatus = "running"
	VolumeBackupUnprotected VolumeBackupStatus = "unprotected"
	VolumeBackupProtected   VolumeBackupStatus = "protected"
	VolumeBackupFailed      VolumeBackupStatus = "failed"
	VolumeBackupMissed      VolumeBackupStatus = "missed"
	VolumeBackupSkipped     VolumeBackupStatus = "skipped"
	VolumeBackupDiscarded   VolumeBackupStatus = "discarded"
)

type VolumeBackupPhase string

const (
	VolumeBackupCapturing    VolumeBackupPhase = "capturing"
	VolumeBackupRecovering   VolumeBackupPhase = "recovering"
	VolumeBackupTransferring VolumeBackupPhase = "transferring"
	VolumeBackupUploading    VolumeBackupPhase = "uploading"
	VolumeBackupCleaning     VolumeBackupPhase = "cleaning"
	VolumeBackupDone         VolumeBackupPhase = "done"
)

type VolumeBackupVolume struct {
	ID        string `json:"id"`
	MountPath string `json:"mount_path"`
}

// VolumeBackup is separate from Database and Installation Backup history.
// Only a protected record proves the object was confirmed at these coordinates.
type VolumeBackup struct {
	ID                   string               `json:"id"`
	AppID                string               `json:"app_id"`
	NodeID               string               `json:"node_id"`
	Origin               VolumeBackupOrigin   `json:"origin"`
	Phase                VolumeBackupPhase    `json:"phase"`
	Status               VolumeBackupStatus   `json:"status"`
	Volumes              []VolumeBackupVolume `json:"volumes"`
	Revision             string               `json:"revision"`
	StartedAt            time.Time            `json:"started_at"`
	CapturedAt           *time.Time           `json:"captured_at,omitempty"`
	CompletedAt          *time.Time           `json:"completed_at,omitempty"`
	Size                 int64                `json:"size"`
	StagedBytes          int64                `json:"staged_bytes"`
	Provider             BackupProvider       `json:"provider"`
	Object               BackupObject         `json:"object"`
	Fingerprint          string               `json:"fingerprint,omitempty"`
	SigningFingerprint   string               `json:"signing_fingerprint,omitempty"`
	RecipientFingerprint string               `json:"recipient_fingerprint,omitempty"`
	Error                string               `json:"error,omitempty"`
	RecoveryError        string               `json:"recovery_error,omitempty"`
	CleanupError         string               `json:"cleanup_error,omitempty"`
}

// Outstanding means the capture may still leave bytes to resolve on its Node.
func (b VolumeBackup) Outstanding() bool {
	return b.Status == VolumeBackupRunning || b.StagedBytes > 0
}
