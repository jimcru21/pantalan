package service

import (
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type VolumeRestoreTarget struct {
	AppID        string `json:"app_id"`
	AppName      string `json:"app_name"`
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name"`
	DeploymentID string `json:"deployment_id,omitempty"`
	ContainerID  string `json:"container_id,omitempty"`
	Revision     string `json:"revision,omitempty"`
}

type VolumeRestoreVolume struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type VolumeRestorePreview struct {
	Confirmation        string                `json:"confirmation"`
	ArtifactFingerprint string                `json:"artifact_fingerprint"`
	Object              domain.BackupObject   `json:"object"`
	Target              VolumeRestoreTarget   `json:"target"`
	SourceNodeID        string                `json:"source_node_id,omitempty"`
	CapturedAt          time.Time             `json:"captured_at"`
	CapturedRevision    string                `json:"captured_revision,omitempty"`
	RevisionDiffers     bool                  `json:"revision_differs"`
	Volumes             []VolumeRestoreVolume `json:"volumes"`
	DownloadBytes       int64                 `json:"download_bytes"`
	DataBytes           int64                 `json:"data_bytes"`
	// RequiredBytes is an estimate on the target filesystem, excluding data
	// already there. Existing data, if present, is kept separately for rollback.
	RequiredBytes     uint64 `json:"required_bytes"`
	RequiredInodes    uint64 `json:"required_inodes"`
	TargetFreeBytes   uint64 `json:"target_free_bytes"`
	KeepsExistingData bool   `json:"keeps_existing_data"`
	DowntimeRequired  bool   `json:"downtime_required"`
	LeavesAppStopped  bool   `json:"leaves_app_stopped"`
}

type VolumeSetPhase string

const (
	VolumeSetStaging    VolumeSetPhase = "staging"
	VolumeSetSwitching  VolumeSetPhase = "switching"
	VolumeSetRetained   VolumeSetPhase = "retained"
	VolumeSetDiscarding VolumeSetPhase = "discarding"
)

// VolumeSetStatus is the durable checkpoint for an App's restore and retained set.
// A non-retained checkpoint needs explicit reconciliation; it never auto-resumes.
// Restored identifies the selected set (false selects the pre-restore set).
type VolumeSetStatus struct {
	ID           string `json:"id"`
	AppID        string `json:"app_id"`
	NodeID       string `json:"node_id"`
	SourceNodeID string `json:"source_node_id,omitempty"`
	// FencedSourceNodeIDs require explicit operator reconciliation, not cleanup.
	FencedSourceNodeIDs []string              `json:"fenced_source_node_ids,omitempty"`
	ActivationRequired  bool                  `json:"activation_required,omitempty"`
	Phase               VolumeSetPhase        `json:"phase"`
	Restored            bool                  `json:"restored"`
	Sequence            uint64                `json:"sequence"`
	Volumes             []VolumeRestoreVolume `json:"volumes"`
	RetainedBytes       int64                 `json:"retained_bytes"`
	Root                string                `json:"root,omitempty"`
	Filesystem          [2]int32              `json:"filesystem"`
}
