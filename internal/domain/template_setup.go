package domain

import "time"

// TemplateReviewIdentity identifies exactly the accepted Template being reviewed.
type TemplateReviewIdentity struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	SHA256     string `json:"sha256"`
	Slug       string `json:"slug"`
	Revision   int64  `json:"revision"`
}

type TemplateSetupStatus string

const (
	TemplateSetupPending   TemplateSetupStatus = "pending"
	TemplateSetupBlocked   TemplateSetupStatus = "blocked"
	TemplateSetupComplete  TemplateSetupStatus = "complete"
	TemplateSetupAbandoned TemplateSetupStatus = "abandoned"
)

// TemplateSetup reports accepted work and the identities of resources it created.
type TemplateSetup struct {
	ID           string                 `json:"id"`
	ProjectID    string                 `json:"project_id"`
	Identity     TemplateReviewIdentity `json:"identity"`
	TemplateName string                 `json:"template_name"`
	AppName      string                 `json:"app_name"`
	VolumePath   string                 `json:"volume_path"`
	Status       TemplateSetupStatus    `json:"status"`
	Blocker      string                 `json:"blocker,omitempty"`
	AppID        string                 `json:"app_id,omitempty"`
	VolumeID     string                 `json:"volume_id,omitempty"`
	DeploymentID string                 `json:"deployment_id,omitempty"`
	CreatedAt    time.Time              `json:"created_at"`
}
