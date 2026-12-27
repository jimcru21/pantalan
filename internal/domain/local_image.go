package domain

import "time"

// LocalImageBlock names what currently prevents deleting a Local image.
type LocalImageBlock string

const (
	LocalImageContainer  LocalImageBlock = "container"
	LocalImageMount      LocalImageBlock = "unresolved-image-mount"
	LocalImageDeployment LocalImageBlock = "deployment"
)

// LocalImage is an image in a single Node's Docker engine. Its size isn't
// an estimate of the space deletion would free.
type LocalImage struct {
	ID            string          `json:"id"`
	Tags          []string        `json:"tags"`
	SizeBytes     int64           `json:"size_bytes"`
	BlockedBy     LocalImageBlock `json:"blocked_by,omitempty"`
	ImageRetained bool            `json:"image_retained,omitempty"`
}

// LocalImageInventory is a successful read of the selected Node's Docker.
type LocalImageInventory struct {
	NodeName string       `json:"node_name"`
	Images   []LocalImage `json:"images"`
}

type ImageCleanupStatus string

const (
	ImageCleanupCompleted ImageCleanupStatus = "completed"
	ImageCleanupSkipped   ImageCleanupStatus = "skipped"
	ImageCleanupFailed    ImageCleanupStatus = "failed"
)

// ImageCleanupOutcome is the latest scheduled attempt on one Node.
type ImageCleanupOutcome struct {
	At      time.Time          `json:"at"`
	Status  ImageCleanupStatus `json:"status"`
	Reason  string             `json:"reason,omitempty"`
	Removed int                `json:"removed"`
}

// ImageCleanup is the shared policy and the latest outcome for each Node.
type ImageCleanup struct {
	Enabled  bool                           `json:"enabled"`
	Outcomes map[string]ImageCleanupOutcome `json:"outcomes"`
}
