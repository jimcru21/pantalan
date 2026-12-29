package service

import "github.com/pantalan/pantalan/internal/domain"

type RecoveryChecklist struct {
	State           domain.RecoveryState `json:"state"`
	Inventory       RecoveryInspection   `json:"inventory"`
	Domains         []RecoveryDomain     `json:"domains"`
	AccessWarning   string               `json:"access_warning"`
	LocalPoint      string               `json:"local_point,omitempty"`
	RestoredRelease string               `json:"restored_release,omitempty"`
}

type RecoveryDomain struct {
	Hostname  string                      `json:"hostname"`
	AppID     string                      `json:"app_id,omitempty"`
	NodeID    string                      `json:"node_id"`
	Authority domain.CertificateAuthority `json:"authority"`
	Dashboard bool                        `json:"dashboard"`
}

const (
	RecoveryReviewAccess        = "review-access"
	RecoveryFenceOriginal       = "fence-original"
	RecoveryConfirmPublicIP     = "confirm-public-ip"
	RecoveryActivate            = "activate"
	RecoveryAcknowledgeNode     = "acknowledge-node"
	RecoveryReconcileNodeAgent  = "reconcile-node-agent"
	RecoveryAcknowledgeApp      = "acknowledge-app"
	RecoveryAcknowledgeDatabase = "acknowledge-database"
	RecoveryAcknowledgeDomain   = "acknowledge-domain"
	RecoveryAdoptApp            = "adopt-app"
	RecoveryDeployStateless     = "deploy-stateless"
	RecoveryRestoreAppData      = "restore-app-data"
	RecoveryAcceptEmptyVolumes  = "accept-empty-volumes"
	RecoveryAdoptDatabase       = "adopt-database"
	RecoveryRecreateEphemeral   = "recreate-ephemeral"
	RecoveryRestoreDatabaseData = "restore-database-data"
	RecoveryAcceptEmptyDatabase = "accept-empty-database"
	RecoveryApplyDNS            = "apply-dns"
	RecoveryUseCertificate      = "use-certificate"
	RecoveryReissueCertificate  = "reissue-certificate"
	RecoveryPublishNodeRoutes   = "publish-node-routes"
	RecoveryComplete            = "complete"
)

const (
	RecoveryAcknowledged     = "acknowledged"
	RecoveryRoutesReviewed   = "reviewed"
	RecoveryAdoptedPrefix    = "adopt:"
	RecoveryEmptyPrefix      = "empty:"
	RecoveryContainerRunning = "running"
	RecoveryContainerExited  = "exited"
)

type RecoveryDecision struct {
	Action              string `json:"action"`
	ID                  string `json:"id,omitempty"`
	PublicIP            string `json:"public_ip,omitempty"`
	Token               string `json:"token,omitempty"`
	CredentialsReviewed bool   `json:"credentials_reviewed,omitempty"`
}
