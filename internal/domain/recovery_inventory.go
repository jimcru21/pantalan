package domain

// RecoveryInventory is read-only Docker evidence from one App Node. Volume
// names establish existence, not contents or provenance.
type RecoveryInventory struct {
	Containers []RecoveryContainer `json:"containers"`
	Volumes    []string            `json:"volumes"`
}

// RecoveryContainer identifies a container, including one that isn't running.
// AppID, DeploymentID and DatabaseID are observed labels, not saved identities.
type RecoveryContainer struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AppID        string `json:"app_id,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	DatabaseID   string `json:"database_id,omitempty"`
	State        string `json:"state"`
}
