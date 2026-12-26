package domain

import "time"

// InstallationBackupArtifact is the signed public metadata in the artifact.
type InstallationBackupArtifact struct {
	Format               int       `json:"format"`
	InstallationID       string    `json:"installation_id"`
	Release              string    `json:"release"`
	CreatedAt            time.Time `json:"created_at"`
	RecipientFingerprint string    `json:"recipient_fingerprint"`
}

type InstallationBackupTarget string

const (
	InstallationBackupLocal InstallationBackupTarget = "local"
	InstallationBackupS3    InstallationBackupTarget = "s3"
)

// InstallationBackup records an attempt without storing destination credentials.
// A remote location records a confirmed upload, not current object availability.
type InstallationBackup struct {
	ID                   string                   `json:"id"`
	Destination          InstallationBackupTarget `json:"destination"`
	Scheduled            bool                     `json:"scheduled"`
	StartedAt            time.Time                `json:"started_at"`
	CompletedAt          *time.Time               `json:"completed_at,omitempty"`
	Error                string                   `json:"error,omitempty"`
	Release              string                   `json:"release,omitempty"`
	RecipientFingerprint string                   `json:"recipient_fingerprint,omitempty"`
	Bucket               string                   `json:"bucket,omitempty"`
	ObjectKey            string                   `json:"object_key,omitempty"`
	Endpoint             string                   `json:"endpoint,omitempty"`
	Region               string                   `json:"region,omitempty"`
	Available            bool                     `json:"available,omitempty"`
}

type InstallationBackupStatus struct {
	Daily                 bool                 `json:"daily"`
	HasRecipient          bool                 `json:"has_recipient"`
	DestinationConfigured bool                 `json:"destination_configured"`
	ScheduleBlocked       string               `json:"schedule_blocked,omitempty"`
	Overdue               bool                 `json:"overdue"`
	LastScheduledAttempt  *InstallationBackup  `json:"last_scheduled_attempt,omitempty"`
	LastOffNodeCopy       *InstallationBackup  `json:"last_off_node_copy,omitempty"`
	Backups               []InstallationBackup `json:"backups"`
}
