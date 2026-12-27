package domain

import (
	"strings"
	"time"
)

// DeploymentStatus is a deployment's position in its lifecycle:
//
//	queued → building → starting → live → superseded
//	   ↘         ↘   ↘          ↘
//	 cancelled cancelled failed  failed
//
// The Admin cancels a Deployment while it is queued or building.
type DeploymentStatus string

const (
	DeploymentQueued     DeploymentStatus = "queued"
	DeploymentBuilding   DeploymentStatus = "building"
	DeploymentStarting   DeploymentStatus = "starting"
	DeploymentLive       DeploymentStatus = "live"
	DeploymentFailed     DeploymentStatus = "failed"
	DeploymentSuperseded DeploymentStatus = "superseded"
	DeploymentCancelled  DeploymentStatus = "cancelled"
)

// Deployment is one attempt to put a specific revision of an App live.
type Deployment struct {
	ID          string           `json:"id"`
	AppID       string           `json:"app_id"`
	Ref         string           `json:"ref"`    // branch, tag or commit requested; for an Image App, the image reference
	Commit      string           `json:"commit"` // commit actually built; for an Image App, the digest pulled
	Image       string           `json:"image"`
	ContainerID string           `json:"container_id,omitempty"`
	Upstream    string           `json:"upstream,omitempty"` // host:port the proxy forwards to
	Port        int              `json:"port,omitempty"`     // port the container listens on, once known
	Status      DeploymentStatus `json:"status"`
	Error       string           `json:"error,omitempty"`
	CreatedAt   time.Time        `json:"created_at"`
	StartedAt   *time.Time       `json:"started_at,omitempty"` // when it left queued; empty until then
	FinishedAt  *time.Time       `json:"finished_at,omitempty"`

	// The Source the Deployment runs, as its App had it when it was asked
	// for, so a redeploy uses the original Source even after an App edit.
	// An Image Deployment's image reference is its Ref.
	BuildType      BuildType `json:"build_type"`
	RepoURL        string    `json:"repo_url,omitempty"`
	DockerfilePath string    `json:"dockerfile_path,omitempty"`
	DockerContext  string    `json:"docker_context,omitempty"`
	BuildStage     string    `json:"build_stage,omitempty"`
	NoCache        bool      `json:"-"` // bypass cached build layers on this attempt only

	// The App's HTTP policy when this Deployment was queued.
	HTTPHealthCheck HTTPHealthCheck `json:"-"`

	// NodeID is the App Node it runs on, "" until it starts running.
	NodeID     string `json:"node_id,omitempty"`
	MoveNodeID string `json:"-"`

	ImageID           string `json:"image_id,omitempty"` // immutable Docker image ID
	RegistryImage     string `json:"-"`                  // transport reference relative to the Build Node registry
	RollbackOf        string `json:"rollback_of,omitempty"`
	ImageRetained     bool   `json:"image_retained,omitempty"`     // covered by automatic cleanup protection
	RollbackAvailable bool   `json:"rollback_available,omitempty"` // eligible to try; the artifact might be gone
}

// AppDeploymentFacts holds the newest attempt, live presence and run state from one snapshot.
type AppDeploymentFacts struct {
	Newest   *Deployment
	HasLive  bool
	RunState AppRunState `json:"-"`
}

// ValidateRef rejects refs that git would parse as a flag.
func ValidateRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return invalid("ref is invalid")
	}
	return nil
}

// AppDeployments is the current view of an App's Deployments, without its history.
type AppDeployments struct {
	Recent   []Deployment `json:"recent"` // At most three, newest first; first is the newest attempt.
	Live     *Deployment  `json:"live,omitempty"`
	Active   []Deployment `json:"active"` // Every queued, building or starting attempt, newest first.
	Total    int          `json:"total"`
	RunState AppRunState  `json:"-"`
}
