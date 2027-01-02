// Package service holds Pantalan's use cases. It defines the interfaces
// (ports) it needs; packages under internal/ provide them (adapters). The
// service package never imports an adapter.
package service

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// VolumeCaptureStore durably checkpoints the latest operation per App.
type VolumeCaptureStore interface {
	SaveVolumeCapture(context.Context, VolumeCaptureStatus) error
	GetVolumeCapture(context.Context, string) (VolumeCaptureStatus, error)
	VolumeCapturePending(context.Context, string) (bool, error)
	PendingVolumeCaptures(ctx context.Context, node string) ([]VolumeCaptureStatus, error)
}

// VolumeCaptureNode stages ciphertext on the Node that owns the Volumes.
type VolumeCaptureNode interface {
	VolumeCapture(context.Context, VolumeCaptureRequest) (VolumeCaptureReply, error)
}

// VolumeSetNode stages data and selects the complete set on its App Node.
type VolumeSetNode interface {
	VolumeSet(context.Context, VolumeSetRequest, VolumeRestoreArchive) (VolumeSetReply, error)
}

// VolumeSetStore checkpoints the selection and gates work until it is safe.
type VolumeSetStore interface {
	GetVolumeSet(context.Context, string) (VolumeSetStatus, error)
	SaveVolumeSet(context.Context, VolumeSetStatus) error
	DeleteVolumeSet(context.Context, string) error
	AbandonVolumeSet(context.Context, VolumeSetStatus) error
}

type VolumeCaptureArtifacts interface {
	OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error)
	DiscardVolumeCapture(ctx context.Context, app, id string) error
}

type VolumeBackupStore interface {
	SaveVolumeBackup(context.Context, domain.VolumeBackup) error
	GetVolumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error)
	OutstandingVolumeBackup(ctx context.Context, app string) (domain.VolumeBackup, error)
	OutstandingVolumeBackups(context.Context) ([]domain.VolumeBackup, error)
	ListVolumeBackups(ctx context.Context, app string) ([]domain.VolumeBackup, error)
	DeleteVolumeBackup(ctx context.Context, app, id string) error
}

type VolumeBackupScheduleStore interface {
	GetVolumeBackupSchedule(ctx context.Context, app string) (VolumeBackupScheduleRecord, error)
	ListVolumeBackupSchedules(context.Context) ([]VolumeBackupScheduleRecord, error)
	SaveVolumeBackupSchedule(context.Context, string, domain.VolumeBackupScheduleConfig, time.Time) error
	MarkVolumeBackupStaleNotified(context.Context, VolumeBackupScheduleRecord) error
	SetVolumeBackupScheduleHold(ctx context.Context, app string, awaitingService bool) error
	ClaimVolumeBackupSlot(context.Context, VolumeBackupScheduleRecord, domain.VolumeBackupSlot) (bool, error)
	LatestVolumeBackupSlot(ctx context.Context, app string) (VolumeBackupSlotRecord, error)
	PendingVolumeBackupSlots(context.Context) ([]VolumeBackupSlotRecord, error)
	FailInterruptedVolumeBackupSlot(context.Context, VolumeBackupSlotRecord) (bool, error)
	MarkVolumeBackupSlotNotified(context.Context, VolumeBackupSlotRecord) error
}

type SealVolumeBackup func(context.Context, io.Writer, io.Reader, VolumeCaptureStatus, *InstallationBackupKeyService) (fingerprint string, err error)

// VolumeRestoreStore supplies the current target definition and saved S3
// destination, not Volume Backup history.
type VolumeRestoreStore interface {
	GetApp(context.Context, string) (domain.App, error)
	CurrentDeployments(context.Context, string) (domain.AppDeployments, error)
	BackupDestination(context.Context) (domain.BackupDestinationConfig, error)
}

var (
	ErrBackupObjectNotFound   = errors.New("S3 object not found")
	ErrBackupObjectDenied     = errors.New("S3 denied read access")
	ErrBackupObjectIncomplete = errors.New("incomplete S3 object")
	ErrBackupDownloadSpace    = errors.New("not enough space to download the S3 object")
)

type BackupObjectDownload func(context.Context, domain.BackupObject, BackupReadCredentials, io.Writer) error

type BackupReadCredentials struct {
	AccessKey    string `json:"-"`
	SecretKey    string `json:"-"`
	SessionToken string `json:"-"`
}

type VolumeRestoreVerify func(context.Context, io.ReaderAt, int64, domain.InstallationBackupTrust) (VolumeRestoreArtifact, error)

type VolumeRestoreArtifact struct {
	AppID, Revision, Fingerprint string
	CapturedAt                   time.Time
	Volumes                      []VolumeRestoreVolume
	DataBytes                    int64
	Entries, Inodes              uint64
	Archive                      VolumeRestoreArchive
}

type VolumeRestoreNodeState struct {
	NodeName string
	Space    VolumeRestoreSpace
	VolumeRestoreContainer
}

type VolumeRestoreContainer struct {
	ContainerPresent bool
	Running          bool
	Mounts           []Mount
}

// VolumeRestoreSpace measures the filesystem where Volume sets are staged.
type VolumeRestoreSpace struct {
	Root                              string
	Filesystem                        [2]int32
	FreeBytes, BlockBytes, FreeInodes uint64
	InodesKnown                       bool
}

// VolumeRestoreInspect reads the assigned App Node's storage and the current
// container's mounts/status, if the container still exists.
type VolumeRestoreInspect func(ctx context.Context, nodeID, containerID string) (VolumeRestoreNodeState, error)

type VolumeRestoreDeps struct {
	Store            VolumeRestoreStore
	Download         BackupObjectDownload
	Verify           VolumeRestoreVerify
	Inspect          VolumeRestoreInspect
	ReplacementNodes *AppNodes
	ScratchDir       string // existing, private directory on Pantalan's Node
}

type RecoveryInventoryStore interface {
	ListNodes(context.Context) ([]domain.Node, error)
	ListApps(context.Context) ([]domain.App, error)
	ListDeployments(context.Context, string) ([]domain.Deployment, error)
	ListDatabases(context.Context) ([]domain.Database, error)
}

// RecoveryStore keeps durable decisions separate from live observations.
type RecoveryStore interface {
	RecoveryInventoryStore
	DashboardDomain(context.Context) (string, error)
	RecoveryState(context.Context) (domain.RecoveryState, error)
	SaveRecoveryState(context.Context, domain.RecoveryState) error
	GetApp(context.Context, string) (domain.App, error)
	GetDatabase(context.Context, string) (domain.Database, error)
	GetNode(context.Context, string) (domain.Node, error)
	LiveDeployment(context.Context, string) (domain.Deployment, error)
	GetVolumeSet(context.Context, string) (VolumeSetStatus, error)
}

type AppRepository interface {
	// CreateApp returns a domain.ErrInvalid about project_id when no
	// Project has app.ProjectID, and a domain.ErrConflict about name
	// when another App or a Database of the Project has its Internal
	// name. It stores no Domains.
	CreateApp(ctx context.Context, app domain.App) error
	// UpdateApp replaces the settings (Project, name, repository, branch,
	// build type, Image, registry username and password, port,
	// Dockerfile settings) of the App with app.ID, keeping its env vars,
	// Domains and creation time. It returns domain.ErrNotFound when there is
	// no such App, and the errors CreateApp does.
	UpdateApp(ctx context.Context, app domain.App) error
	SetAppNode(ctx context.Context, appID, nodeID string) error
	SetHTTPAccessCapture(ctx context.Context, appID string, enabled bool) error
	// SetAppEnv replaces the env vars of the App with ID id. It returns
	// domain.ErrNotFound when there is no such App.
	SetAppEnv(ctx context.Context, id string, env map[string]string) error
	// AddDomain adds d to the App with ID appID. It returns
	// domain.ErrNotFound when there is no such App, and a
	// domain.ErrConflict about hostname naming the App that has it when
	// an App already has the hostname, whatever its case, or saying it
	// is the Dashboard Domain when it is.
	AddDomain(ctx context.Context, appID string, d domain.Domain) error
	// UpdateDomain writes d's redirect target, whether it's on and its
	// Certificate authority to the Domain of the App with ID appID that
	// has d's hostname. It returns domain.ErrNotFound
	// when the App has no such Domain.
	UpdateDomain(ctx context.Context, appID string, d domain.Domain) error
	// RemoveDomain removes hostname, whatever its case, from the App with
	// ID appID. It returns domain.ErrNotFound when the App has no such
	// Domain.
	RemoveDomain(ctx context.Context, appID, hostname string) error
	// SetManualDNSRecord sets whether the Admin sets Domain hostname's DNS
	// record by hand (domain.Domain.ManualDNSRecord). It returns
	// domain.ErrNotFound when no App has that Domain.
	SetManualDNSRecord(ctx context.Context, hostname string, manual bool) error
	// AddVolume adds v to the App with ID appID. It returns
	// domain.ErrNotFound when there is no such App.
	AddVolume(ctx context.Context, appID string, v domain.Volume) error
	// UpdateVolume writes v's path and whether it's removed to the Volume
	// of the App with ID appID that has v's ID. It returns
	// domain.ErrNotFound when the App has no such Volume.
	UpdateVolume(ctx context.Context, appID string, v domain.Volume) error
	// DeleteVolume deletes the Volume with ID id of the App with ID appID.
	// It returns domain.ErrNotFound when the App has no such Volume.
	DeleteVolume(ctx context.Context, appID, id string) error
	// DeleteApp deletes the App with ID id, its Deployments, its Domains,
	// its Volumes, its Usage points and its Crashes, all at once. It returns domain.ErrNotFound when there is no such App.
	DeleteApp(ctx context.Context, id string) error
	// SetAppOutOfMemory records when the App was last killed for running
	// out of memory, or clears it with nil. It returns domain.ErrNotFound
	// when there is no such App.
	SetAppOutOfMemory(ctx context.Context, id string, at *time.Time) error
	// SetAppRunState records the App's run state. A non-empty whileLive
	// records it only while the Deployment with that ID is the App's live
	// one, and returns domain.ErrConflict when it isn't. It returns
	// domain.ErrNotFound when there is no such App.
	SetAppRunState(ctx context.Context, id string, state domain.AppRunState, whileLive string) error
	GetApp(ctx context.Context, id string) (domain.App, error)
	ListApps(ctx context.Context) ([]domain.App, error)
	FindAppsByRepo(ctx context.Context, repoURL, branch string) ([]domain.App, error)
}

type ProjectRepository interface {
	// CreateProject returns a domain.ErrConflict about the name when
	// another Project has it, whatever its case.
	CreateProject(ctx context.Context, p domain.Project) error
	// SaveProjectSettings sets the Project's name and Upload limit,
	// reporting whether the Upload limit changed, compared and written
	// at once. It returns domain.ErrNotFound when there is no such
	// Project, and a domain.ErrConflict as CreateProject does.
	SaveProjectSettings(ctx context.Context, id, name string, uploadLimitMB int) (limitChanged bool, err error)
	// DeleteProject returns domain.ErrNotFound when there is no such
	// Project, and domain.ErrConflict while it still has Apps.
	DeleteProject(ctx context.Context, id string) error
	GetProject(ctx context.Context, id string) (domain.Project, error)
	ListProjects(ctx context.Context) ([]domain.Project, error)
}

type NodeRepository interface {
	// ListNodes lists the Nodes, the Node Pantalan is installed on first.
	ListNodes(ctx context.Context) ([]domain.Node, error)
	// GetNode returns domain.ErrNotFound when there is no such Node.
	GetNode(ctx context.Context, id string) (domain.Node, error)
	// AddNode stores n with the SHA-256 of its Node agent's secret, in hex.
	AddNode(ctx context.Context, n domain.Node, secretSHA256 string) error
	// NodeBySecret returns domain.ErrNotFound when no Node's secret has
	// the SHA-256 secretSHA256.
	NodeBySecret(ctx context.Context, secretSHA256 string) (domain.Node, error)
	// SetNodeHostname records the hostname Node id reports; the first
	// one it reports names it, unless it was renamed or the name is taken.
	SetNodeHostname(ctx context.Context, id, hostname string) error
	// SetNodePublicIP records the Public IP the Admin set for added Node
	// id, "" for none.
	SetNodePublicIP(ctx context.Context, id, ip string) error
	// NameFirstNode names the Node Pantalan is installed on hostname,
	// unless it has a name already.
	NameFirstNode(ctx context.Context, hostname string) error
	// RenameNode answers a *domain.FieldError conflict when another Node
	// has the name, domain.ErrNotFound when there is no Node id.
	RenameNode(ctx context.Context, id, name string) error
	SetNodeState(ctx context.Context, id string, state domain.NodeState) error
	// SetUpNode records that added Node n, set up again, is ready at its
	// addresses with a new secret, kept as its SHA-256 in hex.
	SetUpNode(ctx context.Context, n domain.Node, secretSHA256 string) error
	// SetNodeRefresh records the Node refresh of added Node id that ran at
	// at: the version Docker then reported, and why it failed ("" when it
	// didn't; a failed one keeps the version from before).
	SetNodeRefresh(ctx context.Context, id string, at time.Time, version, refreshErr string) error
	// DeleteNode deletes an added Node, its secret and its Usage; it does nothing to
	// the Node Pantalan is installed on, or to no Node.
	DeleteNode(ctx context.Context, id string) error
	// SSHKey returns domain.ErrNotFound until AddSSHKey has kept one.
	SSHKey(ctx context.Context) ([]byte, error)
	// AddSSHKey keeps key as Pantalan's SSH private key unless it has one.
	AddSSHKey(ctx context.Context, key []byte) error
	// SavedSSHKeys lists the keys the Admin saved, by name.
	SavedSSHKeys(ctx context.Context) ([]domain.SSHKey, error)
	// SavedSSHKey returns domain.ErrNotFound when no saved key has id.
	SavedSSHKey(ctx context.Context, id string) (domain.SSHKey, error)
	// SaveSSHKey refuses a name another saved key has, as a conflict
	// about "name".
	SaveSSHKey(ctx context.Context, k domain.SSHKey) error
	// DeleteSavedSSHKey returns domain.ErrNotFound when no saved key has id.
	DeleteSavedSSHKey(ctx context.Context, id string) error
}

// SSH signs in to a server Pantalan adds as a Node, for its setup only.
type SSH interface {
	// NewKey makes a private key, in OpenSSH PEM form.
	NewKey() ([]byte, error)
	// PublicKey is key's public half, as a line of authorized_keys.
	PublicKey(key []byte) (string, error)
	// Dial signs in to addr (host:port) as user with key, accepting the
	// server's host key.
	Dial(ctx context.Context, addr, user string, key []byte) (SSHSession, error)
}

// The SSH port's errors: PublicKey's for a key with a passphrase, and
// Dial's when the server refuses the key.
var (
	ErrSSHKeyPassphrase = errors.New("the key is protected by a passphrase")
	ErrSSHKeyRefused    = errors.New("the server refused the key")
)

// SSHSession is a server Pantalan has signed in to.
type SSHSession interface {
	// HostKey is the server's SSH host key fingerprint, as ssh-keygen -l
	// shows it ("SHA256:...").
	HostKey() string
	// Run runs cmd with stdin (nil for none), its output and errors to
	// out, until it exits or ctx ends; an exit other than 0 is an error.
	// Once ctx ends, the session is closed: sign in again to run more.
	Run(ctx context.Context, cmd string, stdin io.Reader, out io.Writer) error
	Close() error
}

// NodeLink is an added Node's Node agent, connected (nodelink.Link).
type NodeLink interface {
	// Done is closed once the link has dropped or been closed.
	Done() <-chan struct{}
	Close() error
	// DialDocker opens a connection to the Node's Docker Engine API,
	// which implements CloseWrite; ending ctx ends it.
	DialDocker(ctx context.Context) (io.ReadWriteCloser, error)
	// DialLoopback opens a connection to port on the Node's loopback, as
	// DialDocker does.
	DialLoopback(ctx context.Context, port string) (io.ReadWriteCloser, error)
	StreamProject(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error)
	// RelayRegistry has an added App Node's Node agent listen at addr, a
	// free port of its Node's loopback, until ctx ends, and pass each
	// request there on to Pantalan, for the Build Node's registry (see
	// NodeService.AuthorizePull).
	RelayRegistry(ctx context.Context) (addr string, err error)
	// Read is what the Node agent reads of its Node now.
	Read(ctx context.Context) (NodeAgentReading, error)
	// Remove tells the Node agent its Node is removed: it takes itself
	// off the Node once the builds it carries have ended.
	Remove(ctx context.Context) error
	// Replace sends the Node agent binary, Pantalan's, of size bytes and
	// SHA-256 sum (hex), to replace itself with; once it has, it drops the
	// link and the Node agent restarts into it.
	Replace(ctx context.Context, binary io.Reader, size int64, sum string) error
	// Refresh has the Node agent do its part of a Node refresh, upgrading
	// its Node's Docker packages, and returns the version Docker reports
	// after.
	Refresh(ctx context.Context) (version string, err error)
	// ServeDomains has an added App Node's proxy serve table, all the
	// Domains it serves, in place of what it served before.
	ServeDomains(ctx context.Context, table []NodeDomain) error
	WithdrawAppDomains(ctx context.Context, appID string) error
	// TakeTraffic takes what the App Node's proxy counted (TrafficCounter).
	TakeTraffic(ctx context.Context) (map[string]Traffic, error)
	// WaitHealthy runs the replacement's HTTP check on the App Node.
	WaitHealthy(ctx context.Context, probe HTTPProbe) error
	// Certificates are the App Node's own (ADR 0006): requested, held and
	// forgotten there, so their private keys never cross the link; for
	// Cloudflare Origin CA, only the CSR made there and the Certificate
	// signed for it do.
	Certificates
	// Firewall is the Node's own, whatever its role.
	Firewall
	SSHSignIn
	SSHProtection
}

// NodeDomain is one Domain an App Node serves: it routes to
// Upstream, or redirects to RedirectTo, or neither while its App isn't
// live there or it is off; and gets its Certificate from Authority,
// AuthorityNone when it gets none.
type NodeDomain struct {
	Hostname          string
	AppID             string
	Upstream          string
	RedirectTo        string
	Authority         domain.CertificateAuthority
	RateLimit         *domain.AppRateLimit  `json:",omitempty"`
	RateLimitRevision int64                 `json:",omitempty"`
	IPBanRevision     domain.AppBanRevision `json:",omitempty"`
}

// NodeAgentReading is what a Node agent reads of its Node: its Usage over
// the last minute by the Node's clock, nil when its host has no sample
// of it, its Docker's version, "" while Docker can't be read, the Node
// as its status is judged, and its latest sample's CPU.
type NodeAgentReading struct {
	Usage         *NodeUsage
	DockerVersion string
	Node          NodeReading
	// RestoreSpace is fresh capacity for the App Node's Docker Volume storage.
	RestoreSpace *VolumeRestoreSpace `json:",omitempty"`
	// CPU is the busy share of all its CPUs (1 is all of them); nil
	// until the host has two samples.
	CPU *float64
	// PublicIP is the Node's Public IP as the first Node's is found, ""
	// while it is unknown.
	PublicIP string
}

type DatabaseRepository interface {
	// CreateDatabase returns a domain.ErrInvalid about project_id when no
	// Project has db.ProjectID, and a domain.ErrConflict about name when
	// an App or another Database of the Project has its Internal name.
	CreateDatabase(ctx context.Context, db domain.Database) error
	// SetDatabaseState records the Database's state and, for failed, why;
	// running also marks it as having run. It returns domain.ErrNotFound
	// when there is no such Database.
	SetDatabaseState(ctx context.Context, id string, state domain.DatabaseState, reason string) error
	// SetDatabaseSize returns domain.ErrNotFound when there is no such
	// Database.
	SetDatabaseSize(ctx context.Context, id string, size domain.Size) error
	// SetDatabasePassword returns domain.ErrNotFound when there is no
	// such Database.
	SetDatabasePassword(ctx context.Context, id, password string) error
	// SetDatabaseRestoreError records why the Database's last restore
	// failed, or "" for none. It returns domain.ErrNotFound when there is
	// no such Database.
	SetDatabaseRestoreError(ctx context.Context, id, reason string) error
	BeginDatabaseRestore(ctx context.Context, id string, fence domain.DatabaseRestoreFence, reason string) error
	FinishDatabaseRestore(ctx context.Context, id, operation, reason string) error
	// SetDatabaseOutOfMemory records when the Database was last killed
	// for running out of memory, or nil for its notice cleared. It
	// returns domain.ErrNotFound when there is no such Database.
	SetDatabaseOutOfMemory(ctx context.Context, id string, at *time.Time) error
	// SetDatabaseBackupSchedule records whether the Database is backed up
	// daily and how many scheduled Backups it keeps. It returns
	// domain.ErrNotFound when there is no such Database.
	SetDatabaseBackupSchedule(ctx context.Context, id string, daily bool, keep int) error
	// DeleteDatabase deletes the Database, its Usage points and its
	// Crashes at once.
	// It returns domain.ErrNotFound when there is no such Database.
	DeleteDatabase(ctx context.Context, id string) error
	GetDatabase(ctx context.Context, id string) (domain.Database, error)
	ListDatabases(ctx context.Context) ([]domain.Database, error)
	// CreateBackup returns domain.ErrNotFound when there is no Database
	// with b.DatabaseID. DeleteDatabase deletes the Database's Backups.
	CreateBackup(ctx context.Context, b domain.Backup) error
	// ConfirmBackupUpload persists the successful upload before local cleanup.
	ConfirmBackupUpload(ctx context.Context, id, key string, size int64) error
	// FinishBackup persists the outcome, including any staging file kept.
	FinishBackup(ctx context.Context, b domain.Backup) error
	RunningBackups(ctx context.Context) ([]domain.Backup, error)
	// DeleteBackup returns domain.ErrNotFound when there is no such
	// Backup.
	DeleteBackup(ctx context.Context, id string) error
	GetBackup(ctx context.Context, id string) (domain.Backup, error)
	// ListBackups returns the Database's Backups, newest first.
	ListBackups(ctx context.Context, databaseID string) ([]domain.Backup, error)
}

type NotificationRepository interface {
	// AddNotification stores n unless one of its kind counted under limit
	// (its subject's ID, or one failure of it) was created after since,
	// whether or not that one is still kept, then deletes all but the
	// newest keep. It reports whether it stored n.
	AddNotification(ctx context.Context, n domain.Notification, limit string, since time.Time, keep int) (bool, error)
	// ListNotifications returns them newest first.
	ListNotifications(ctx context.Context) ([]domain.Notification, error)
	CountUnseenNotifications(ctx context.Context) (int, error)
	MarkNotificationsSeen(ctx context.Context, ids []string) error
	ClearNotifications(ctx context.Context, ids []string) error
	// NotificationWebhook returns the Notification Webhook's URL, "" when
	// none is set; SetNotificationWebhook saves it, "" removing it.
	NotificationWebhook(ctx context.Context) (string, error)
	SetNotificationWebhook(ctx context.Context, url string) error
	LatestAdminNotification(ctx context.Context) (string, error)
	NextAdminWebhookDelivery(ctx context.Context, now time.Time) (domain.Notification, string, error)
	// A zero retryAt acknowledges delivery; a nonzero time defers another attempt.
	FinishAdminWebhookDelivery(ctx context.Context, id string, retryAt time.Time) error
}

// AdminTokenRotationJournal holds the secret-free events published alongside the Admin Token.
type AdminTokenRotationJournal interface {
	// Acknowledge the batch only after its events have been stored.
	Pending() (events []domain.Notification, acknowledge func() error, err error)
}

type AdminTokenRotationStore interface {
	ImportAdminTokenRotations(context.Context, []domain.Notification) error
}

// NodeReader reads the Node for its status.
type NodeReader interface {
	ReadNode(ctx context.Context) NodeReading
}

// ErrWebhook is a Notification Webhook that couldn't be reached or didn't
// answer 2xx.
var ErrWebhook = errors.New("the Notification Webhook failed")

// WebhookSender sends to a Notification Webhook.
type WebhookSender interface {
	// Send POSTs n to u once, shaped for u's host: a Discord message for
	// a Discord webhook, a Slack message for a Slack incoming webhook,
	// plain JSON for anything else. Its error wraps ErrWebhook and names
	// u's host, never u: Discord's and Slack's URLs carry a token.
	Send(ctx context.Context, u *url.URL, n domain.Notification) error
}

type DeploymentRepository interface {
	// SaveDeployment inserts or replaces a deployment by ID.
	SaveDeployment(ctx context.Context, dep domain.Deployment) error
	// RememberDeploymentImage records an image ID established from the original
	// container only if the Deployment doesn't already have one.
	RememberDeploymentImage(ctx context.Context, id, imageID string, at time.Time) error
	// GitImageRegistryRefs lists distinct registry tags recorded by successful
	// Git Deployments of this App for the exact image, newest first.
	GitImageRegistryRefs(ctx context.Context, appID, imageID string) ([]string, error)
	// SetDeploymentUpstream updates only the address, never lifecycle state.
	SetDeploymentUpstream(ctx context.Context, id, upstream string) error
	// CommitAppMove makes the destination live and assigned in the same write.
	CommitAppMove(ctx context.Context, dep domain.Deployment, previousID string, hostnames []string) error
	MoveRetirements(ctx context.Context) (map[string][]string, error)
	// SaveMoveRetirement records the remaining Domains; nil deletes the retirement.
	SaveMoveRetirement(ctx context.Context, depID string, hostnames []string) error
	GetDeployment(ctx context.Context, id string) (domain.Deployment, error)
	ListDeployments(ctx context.Context, appID string) ([]domain.Deployment, error)
	CurrentDeployments(ctx context.Context, appID string) (domain.AppDeployments, error)
	// DeploymentState returns the latest attempt's status and whether any
	// deployment is live. It returns domain.ErrNotFound for an empty history.
	DeploymentState(ctx context.Context, appID string) (newest domain.DeploymentStatus, live bool, err error)
	// LatestDeployments returns the newest attempt and live presence for each
	// App with Deployments, along with its run state, in one snapshot.
	LatestDeployments(ctx context.Context) (map[string]domain.AppDeploymentFacts, error)
	// DeploymentsLiveSince lists current and former live revisions that went live since from.
	DeploymentsLiveSince(ctx context.Context, appID string, from time.Time) ([]domain.Deployment, error)
	// LiveDeployments returns the live deployment of each app that has
	// one, all at once.
	LiveDeployments(ctx context.Context) ([]domain.Deployment, error)
	// LiveDeployment returns domain.ErrNotFound when the app has nothing live.
	LiveDeployment(ctx context.Context, appID string) (domain.Deployment, error)
}

// SourceFetcher checks out ref of a repository into dir and returns the
// commit. A non-empty token is a GitHub installation token to read a
// github.com repository with.
type SourceFetcher interface {
	Fetch(ctx context.Context, repoURL, ref, dir, token string) (commit string, err error)
}

// BuildRequest is one build of the checkout in Dir into Image, of the
// App AppID (empty for the test build of a Node's setup). The Dockerfile
// fields are the App's, relative to Dir (see domain.App). Env is the
// App's env vars, for either build type; a Railpack build sees them as
// build secrets.
type BuildRequest struct {
	AppID          string
	Dir            string
	Image          string
	Logs           io.Writer
	DockerfilePath string
	DockerContext  string
	BuildStage     string
	Env            map[string]string
	NoCache        bool
	// Node is the App Node the image is for, and Runtime its Docker: a
	// build on the Build Node has it pulled there.
	Node    domain.Node
	Runtime Runtime
	// turns are the Deployment's: a build on the Build Node takes its own
	// there, and the Deployment's on Node before it uses Node's Docker. The
	// test build of a Node's setup has none.
	turns *DeploymentTurns
	// pulled records the registry reference once Node has pulled the image.
	pulled func(registryImage string)
}

type Builder interface {
	Build(ctx context.Context, req BuildRequest) error
}

// PinnedContainers are the containers Pantalan keeps on the Build Node
// on images pinned in its code, BuildKit's among them.
type PinnedContainers interface {
	// Stale says whether one of them runs another image than its pin.
	Stale(ctx context.Context) (bool, error)
	// Replace puts each that does on its pin, keeping its state. Nothing
	// may build on the Build Node meanwhile.
	Replace(ctx context.Context) error
}

type ContainerSpec struct {
	Name  string
	Image string
	// AutoRemove discards a one-shot container and its anonymous volumes on exit.
	AutoRemove bool
	// Port is published on the Node's loopback for the proxy; 0 publishes
	// nothing.
	Port   int
	Env    map[string]string
	Labels map[string]string
	// Network is the Docker network the container joins, answering there
	// to Alias as well as to its name.
	Network string
	Alias   string
	// AlsoNetwork, if set, is a second network it joins, answering there
	// to Alias too.
	AlsoNetwork string
	// Entrypoint, if set, replaces the image's; Args are then its
	// arguments.
	Entrypoint string
	// Mounts are the named volumes the container mounts, each made when
	// missing.
	Mounts []Mount
	// Args are appended to the image's command.
	Args []string
	// StopTimeout is how long a stop waits for the container to exit
	// before killing it; 0 is Docker's default, 10 seconds.
	StopTimeout time.Duration
	// CPUs and Memory (in bytes) limit the container; 0 is no limit.
	// Under a memory limit it gets no swap.
	CPUs   float64
	Memory int64
	// ShmSize is the size of its /dev/shm in bytes; 0 is Docker's
	// default, 64 MB.
	ShmSize int64
}

// Mount is a named volume mounted at Path.
type Mount struct {
	Volume, Path string
	NoCopy       bool
}

type Container struct {
	ID       string
	Upstream string // host:port reachable from the proxy; "" with no Port
}

// RegistryLogin is the username and password a pull logs in to its
// registry with; the zero RegistryLogin pulls anonymously.
type RegistryLogin struct {
	Username, Password string
}

type Runtime interface {
	Start(ctx context.Context, spec ContainerSpec) (Container, error)
	// SetNetworkAlias replaces this container's alias on its Project bridge.
	SetNetworkAlias(ctx context.Context, network, containerID, alias string) error
	// Remove force-removes a container, given its ID or its name.
	Remove(ctx context.Context, containerID string) error
	// Stop stops a container, given its ID or its name, waiting its
	// StopTimeout for it to exit. A stopped container stays stopped, also
	// when the Node restarts. It succeeds when there is no such container.
	Stop(ctx context.Context, containerID string) error
	// Resume starts a stopped container (given its ID or its name) again,
	// as it was.
	Resume(ctx context.Context, containerID string) error
	// RemoveVolume removes a named volume and its data. It succeeds when
	// there is none.
	RemoveVolume(ctx context.Context, name string) error
	// VolumeSize returns how many bytes the named volume holds; 0 when
	// there is none.
	VolumeSize(ctx context.Context, name string) (int64, error)
	// ExposedPorts returns the TCP ports image declares it listens on
	// (EXPOSE), sorted; none is an empty list.
	ExposedPorts(ctx context.Context, image string) ([]int, error)
	// Running answers whether the container is running now: false once
	// it has exited, ErrNotFound if it does not exist.
	Running(ctx context.Context, containerID string) (bool, error)
	// ContainerStatus distinguishes a created container from one that exited.
	// ErrNotFound means there is no container with this name or ID.
	ContainerStatus(ctx context.Context, containerID string) (string, error)
	// ContainerImageID returns the immutable image ID of the recorded container.
	ContainerImageID(ctx context.Context, containerID string) (string, error)
	// ImageID resolves a local image's immutable ID, or ErrNotFound.
	ImageID(ctx context.Context, ref string) (string, error)
	// Upstream returns the host:port the container's port is published on
	// now. It changes when Docker restarts the container.
	Upstream(ctx context.Context, containerID string, port int) (string, error)
	// RemoveLabelled force-removes every container labelled key=value. It
	// succeeds when there is none.
	RemoveLabelled(ctx context.Context, key, value string) error
	// Pull pulls the image reference ref from its registry, logged in
	// with login (anonymously when it is the zero RegistryLogin), writing
	// its progress to logs, gives the image the local tag tag, and returns
	// the digest it pulled. The error carries the registry's message.
	Pull(ctx context.Context, ref string, login RegistryLogin, tag string, logs io.Writer) (digest string, err error)
	// RemoveImages removes every tag of repository, and so each image
	// that has no other tag. It succeeds when there is none.
	RemoveImages(ctx context.Context, repository string) error
	// SaveImage writes image, a tar archive with its tag, to w; LoadImage
	// loads the images of such an archive, with their tags.
	SaveImage(ctx context.Context, image string, w io.Writer) error
	LoadImage(ctx context.Context, archive io.Reader) error
	// RemoveImage removes the tag image, and so the image if it has no
	// other tag.
	RemoveImage(ctx context.Context, image string) error
	// EnsureNetwork creates the bridge network name with labels, and
	// succeeds when it exists already. Its errors read well on their own.
	EnsureNetwork(ctx context.Context, name string, labels map[string]string) error
	// RemoveNetwork removes the network name. It succeeds when there is none.
	RemoveNetwork(ctx context.Context, name string) error
	// Connect joins a running container to network, answering there to
	// alias as well as to its name; Disconnect takes it off. Neither
	// restarts it.
	Connect(ctx context.Context, network, containerID, alias string) error
	Disconnect(ctx context.Context, network, containerID string) error
	// Exec runs cmd inside the running container (given its ID or its
	// name) and returns its exit code and what it wrote to stdout and
	// stderr. Docker refusing (no such container, say) is a non-zero exit
	// with Docker's message as the output; err is for docker not running
	// at all.
	Exec(ctx context.Context, containerID string, cmd []string) (exitCode int, output string, err error)
	// ExecStream runs cmd as Exec does, feeding it stdin when not nil,
	// copying what it writes to stdout to stdout as it comes, and returns
	// its exit code and what it wrote to stderr. err is for docker not
	// running at all, or stdin or stdout failing.
	ExecStream(ctx context.Context, containerID string, cmd []string, stdin io.Reader, stdout io.Writer) (exitCode int, stderr string, err error)
	// ContainerGeneration identifies a container and its last engine start.
	// It returns domain.ErrNotFound only if the container does not exist.
	ContainerGeneration(ctx context.Context, idOrName string) (id, startedAt string, err error)
	// Logs returns the last tail lines the container (given its ID or its
	// name) wrote to stdout and stderr.
	Logs(ctx context.Context, containerID string, tail int) (string, error)
	// NodeTotals returns how many CPUs and how much memory, in bytes,
	// the Node running the containers has.
	NodeTotals(ctx context.Context) (cpus int, memory int64, err error)
	// OutOfMemoryKills calls report for each out-of-memory kill in a
	// container labelled key, with its label's value and when it was, as
	// they happen, until ctx ends (its error) or it can't follow them.
	// Asking a container afterwards won't do: its restart clears it.
	OutOfMemoryKills(ctx context.Context, key string, report func(value string, at time.Time)) error
}

// LogLine is one piece of what a container wrote: normally a whole line,
// its line end included. A line too long for Docker to log at once comes
// in pieces, each with its own time, and only the last has the line end.
type LogLine struct {
	Time   time.Time // when the container wrote it, as Docker recorded it
	Stderr bool      // written to stderr, not stdout
	Text   string
}

// LogStart is where following a container's output starts: at the first
// line written at or after Since when it is set, or else at its last
// Tail lines.
type LogStart struct {
	Tail  int
	Since time.Time
}

// ContainerLogs reads what containers write to stdout and stderr.
type ContainerLogs interface {
	// FollowLogs sends the container's output from start on, oldest
	// first, then each line as the container writes it. It returns nil
	// once the container has stopped and everything it wrote is sent, an
	// error wrapping domain.ErrNotFound when there is no such container,
	// ctx's error when ctx ends, or send's error.
	FollowLogs(ctx context.Context, containerID string, start LogStart, send func(LogLine) error) error
}

type HTTPProbe struct {
	Upstream    string                 `json:"upstream"`
	ContainerID string                 `json:"container_id"`
	Policy      domain.HTTPHealthCheck `json:"policy"`
}

type HealthChecker interface {
	// Wait checks the replacement directly until it answers HTTP, stops, or
	// exhausts the grace period plus the readiness timeout.
	Wait(ctx context.Context, probe HTTPProbe) error
}

type Router interface {
	// SetAppRoutes replaces the public App routes without changing the Dashboard.
	SetAppRoutes(table []NodeDomain)
	// RemoveRoute removes the Dashboard Domain's route.
	RemoveRoute(host string)
	// ServeDashboard serves the Dashboard at host, the Dashboard Domain:
	// over HTTPS, and plain HTTP with a 308 to HTTPS. RemoveRoute stops it.
	ServeDashboard(host string)
	TrafficCounter
}

// Scheduler hands a queued deployment to whatever runs it.
type Scheduler interface {
	Enqueue(deploymentID string) error
}

// Credentials stores the one Admin and their Dashboard sessions. Each
// method is one atomic operation, so the CLI and a running service that
// share the file (ADR 0001) never see half of one.
type Credentials interface {
	// CreateAdmin returns domain.ErrConflict when an Admin already exists.
	CreateAdmin(ctx context.Context, admin domain.Admin) error
	// GetAdmin returns domain.ErrNotFound when there is no Admin.
	GetAdmin(ctx context.Context) (domain.Admin, error)
	// AdminIdentity returns non-secret account details or domain.ErrNotFound.
	AdminIdentity(ctx context.Context) (username string, authenticatorEnabled bool, err error)
	// ResetPassword replaces the Admin's password hash, ends every session
	// and clears the failure count. It returns domain.ErrNotFound when
	// there is no Admin.
	ResetPassword(ctx context.Context, hash string, at time.Time) error
	// UpdateAdminAuth commits the credential and session changes together.
	// The callback reads the session named by sessionHash (zero if absent).
	// A callback error rolls back all changes. Password hashing must happen
	// outside this write lock.
	UpdateAdminAuth(ctx context.Context, sessionHash string, update func(*domain.Admin, *domain.AdminAuth, domain.Session) (domain.AdminSessionChange, error)) error
	// GetSession returns domain.ErrNotFound when there is no such session.
	GetSession(ctx context.Context, tokenHash string) (domain.Session, error)
	TouchSession(ctx context.Context, tokenHash string, at time.Time) error
	// EndSession succeeds when the session is already gone.
	EndSession(ctx context.Context, tokenHash string) error
	// EndExpiredSessions ends the sessions last seen at or before seenBy
	// or created at or before createdBy, returning how many.
	EndExpiredSessions(ctx context.Context, seenBy, createdBy time.Time) (int, error)
}

// AdminSeedCipher seals authenticator seeds with the dedicated Node key.
// Provision is allowed only when no authenticator is active.
type AdminSeedCipher interface {
	Seal(seed []byte, provision bool) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// GitHubApp is a GitHub App as GitHub created it from a manifest.
type GitHubApp struct {
	ID            int64
	URL           string // its page on GitHub
	AccountName   string // the account or organization that owns it
	AccountType   string // "User" or "Organization"
	PrivateKey    string // PEM
	WebhookSecret string
}

// GitHubInstallation is where a GitHub App is installed.
type GitHubInstallation struct {
	ID  int64
	URL string // its settings page on GitHub
}

// ErrGitHub wraps every error GitHub answers with. The message says only
// the method, the path, the status and GitHub's own message.
var ErrGitHub = errors.New("github")

// GitHub is every call Pantalan makes to GitHub.
type GitHub interface {
	// ConvertManifest fetches the App GitHub created from a manifest,
	// given the code GitHub returned with the browser.
	ConvertManifest(ctx context.Context, code string) (GitHubApp, error)
	// FindInstallation asks GitHub, as the App, where it is installed. A
	// private App installs only on its own account, so there is at most
	// one. It returns domain.ErrNotFound when there is none.
	FindInstallation(ctx context.Context, appID int64, privateKey string) (GitHubInstallation, error)
	// InstallationToken mints, as the App, a new one-hour token that reads
	// what installation installationID may read. It returns
	// domain.ErrNotFound when GitHub has no such installation.
	InstallationToken(ctx context.Context, appID int64, privateKey string, installationID int64) (string, error)
	// SetWebhook points the App's webhook at url, verifying TLS only
	// when verifyTLS: the Dashboard certificate is self-signed.
	SetWebhook(ctx context.Context, appID int64, privateKey, url string, verifyTLS bool) error
	// ListRepositories returns, every page of it, what the installation
	// whose token is token can read.
	ListRepositories(ctx context.Context, token string) ([]domain.GitHubRepository, error)
	// ListBranches returns, every page of it, the branches of owner/repo,
	// read with an installation's token.
	ListBranches(ctx context.Context, token, owner, repo string) ([]domain.GitHubBranch, error)
}

// ErrCloudflare wraps every error Cloudflare answers with. The message
// says only the method, the path, the status and Cloudflare's own
// message: never the token.
var ErrCloudflare = errors.New("cloudflare")

// Cloudflare is every call Pantalan makes to Cloudflare's API, each with
// the Cloudflare Connection's token.
type Cloudflare interface {
	// CheckToken asks Cloudflare what token can do: its account, the
	// zones it sees and which of the permissions Pantalan uses it lacks.
	// It writes nothing. A token Cloudflare refuses is a
	// domain.InvalidField of "token".
	CheckToken(ctx context.Context, token string) (domain.CloudflareConnection, error)
	// Records are hostname's A, AAAA and CNAME records in zone zoneID,
	// every page of them.
	Records(ctx context.Context, token, zoneID, hostname string) ([]CloudflareRecord, error)
	// WriteRecord points hostname's A record at ip, proxied or not,
	// marked as managed by Pantalan: it overwrites the record with ID id,
	// or creates one when id is "".
	WriteRecord(ctx context.Context, token, zoneID, id, hostname, ip string, proxied bool) error
	// DeleteRecord deletes the record with ID id.
	DeleteRecord(ctx context.Context, token, zoneID, id string) error
	// ZoneRecords are every DNS record of zone zoneID, every page of them.
	ZoneRecords(ctx context.Context, token, zoneID string) ([]domain.ZoneRecord, error)
	// ZoneRecord is the record of zone zoneID with ID id; domain.ErrNotFound
	// when there is none.
	ZoneRecord(ctx context.Context, token, zoneID, id string) (domain.ZoneRecord, error)
	// CreateZoneRecord creates r in zone zoneID, unmarked, and answers it as
	// Cloudflare holds it. A record Cloudflare refuses is a
	// domain.InvalidField of "content".
	CreateZoneRecord(ctx context.Context, token, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error)
	// UpdateZoneRecord changes the record of zone zoneID with ID r.ID to r,
	// leaving its comment and tags, but taking Pantalan's marker off it
	// when r.Kept, and answers it as CreateZoneRecord does.
	UpdateZoneRecord(ctx context.Context, token, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error)
	// SSLMode reads zone zoneID's SSL mode.
	SSLMode(ctx context.Context, token, zoneID string) (domain.CloudflareSSLMode, error)
	// SetSSLMode sets zone zoneID's SSL mode, which covers the whole zone.
	SetSSLMode(ctx context.Context, token, zoneID string, mode domain.CloudflareSSLMode) error
	// SignOriginCertificate has Cloudflare sign csr, in PEM, as a
	// Cloudflare Origin CA certificate for hostname valid for 15 years,
	// and returns it in PEM.
	SignOriginCertificate(ctx context.Context, token, hostname string, csr []byte) ([]byte, error)
	// RevokeOriginCertificate revokes the Cloudflare Origin CA
	// certificate whose serial number, in decimal, is serial: Cloudflare's
	// ID for it.
	RevokeOriginCertificate(ctx context.Context, token, serial string) error
}

// CloudflareRecord is a DNS record of a hostname in a Cloudflare zone.
type CloudflareRecord struct {
	ID         string
	Type       string // A, AAAA or CNAME
	Content    string // the address or hostname it points at
	Proxied    bool
	ModifiedOn string // Cloudflare's revision timestamp for the record.
	// Managed is true when it carries Pantalan's marker: Pantalan
	// created or adopted it, and may change or delete it.
	Managed bool
}

// Releases tells Pantalan's own Releases.
type Releases interface {
	// PublishedReleases lists stable Releases and their declared sources for
	// targets newer than running. A Release without policy accepts no sources.
	PublishedReleases(ctx context.Context, running string) ([]Release, error)
}

// Release is a published Pantalan Release and its supported starting Releases.
type Release struct {
	Tag               string
	From              []string
	Bootstrap         bool // this target is the designated bootstrap Release
	PolicyUnavailable bool // a missing or invalid policy supplies no edges
}

// UpgradeRunner is the handoff to the root runner (ADR 0013).
type UpgradeRunner interface {
	Available() bool
	Suspension() (string, error)
	RequestResume(reason string) error
	ResumePending() bool
	// Request publishes a Release without replacing a pending request.
	Request(release string, automatic bool) error
	PendingSince() (time.Time, bool)
	// DropRequest clears a stale request and returns its Release, if readable.
	DropRequest() (string, error)
	// Result returns nil before an Upgrade has ended.
	Result() (*UpgradeResult, error)
	WriteResult(UpgradeResult) error
}

// DashboardDomainSettings stores the Dashboard Domain, which shares one
// hostname space with the Apps' Domains, case aside.
type DashboardDomainSettings interface {
	// DashboardDomain is the Dashboard Domain, "" when none is set.
	DashboardDomain(ctx context.Context) (string, error)
	// SetDashboardDomain sets the Dashboard Domain to hostname, or
	// removes it when hostname is "". The hostname it had becomes a
	// former one, and hostname is a former one no longer. A hostname an
	// App has is refused with a conflict naming the App.
	SetDashboardDomain(ctx context.Context, hostname string) error
	// FormerDashboardDomains are the hostnames the Dashboard Domain had
	// and has no longer.
	FormerDashboardDomains(ctx context.Context) ([]string, error)
}

// InstallationBackupKeyStore persists the signing identity and current recipient.
type InstallationBackupKeyStore interface {
	InstallationBackupKeyRecord(context.Context) (domain.InstallationBackupKeyRecord, error)
	ReplaceInstallationBackupRecipient(ctx context.Context, previous string, keys domain.InstallationBackupKeyRecord) error
	ConfirmInstallationBackupRecipient(ctx context.Context, revision string) error
}

// InstallationBackupVerificationStore reads trust and the Recovery Kit identity together.
// Updates compare both revisions so a concurrent rotation cannot accept evidence.
type InstallationBackupVerificationStore interface {
	InstallationBackupVerification(context.Context) (InstallationBackupVerificationRecord, error)
	ReplaceInstallationBackupVerifier(ctx context.Context, previous int, keyRevision string, public []byte) error
	SaveInstallationBackupReceipt(ctx context.Context, verifierRevision int, keyRevision string, receipt domain.VerificationReceipt) error
}

// InstallationBackupVerifier fully verifies a copy with its Recovery Kit,
// keeping neither. The payload it returns has no VerifiedAt.
type InstallationBackupVerifier interface {
	VerifyCopy(ctx context.Context, kit string, backup io.Reader, release string, now time.Time) (domain.VerificationReceiptPayload, error)
}

// InstallationBackupCapture creates only encrypted, signed artifacts.
type InstallationBackupCapture interface {
	Create(ctx context.Context, destination string, now time.Time, beforePublish func(domain.InstallationBackupArtifact) error) (domain.InstallationBackupArtifact, error)
	// Stage returns an open artifact for upload. A nonempty revision must
	// match the confirmed recipient in the captured state.
	Stage(ctx context.Context, dir string, now time.Time, confirmedRevision string) (domain.InstallationBackupArtifact, *os.File, error)
}

type InstallationBackupStore interface {
	InstallationBackupDaily(context.Context) (bool, error)
	SetInstallationBackupDaily(ctx context.Context, daily bool, revision string) error
	SaveInstallationBackup(context.Context, domain.InstallationBackup) error
	InstallationBackup(context.Context, string) (domain.InstallationBackup, error)
	LatestScheduledInstallationBackup(context.Context) (domain.InstallationBackup, error)
	ListInstallationBackups(context.Context) ([]domain.InstallationBackup, error)
	DeleteInstallationBackup(context.Context, string) error
}

// UpgradeSettings stores whether Pantalan Upgrades itself.
type UpgradeSettings interface {
	// AutomaticUpgrades is false until SetAutomaticUpgrades turns them on.
	AutomaticUpgrades(ctx context.Context) (bool, error)
	SetAutomaticUpgrades(ctx context.Context, on bool) error
}

// GitHubConnections stores the GitHub Connections.
type GitHubConnections interface {
	// SaveGitHubConnection stores c, replacing any Connection of the same
	// account (case aside).
	SaveGitHubConnection(ctx context.Context, c domain.GitHubConnection) error
	ListGitHubConnections(ctx context.Context) ([]domain.GitHubConnection, error)
	// GetGitHubConnection returns domain.ErrNotFound when there is no
	// such Connection.
	GetGitHubConnection(ctx context.Context, id string) (domain.GitHubConnection, error)
	// GitHubConnectionOfApp returns the Connection whose GitHub App is
	// appID, or domain.ErrNotFound when there is none.
	GitHubConnectionOfApp(ctx context.Context, appID int64) (domain.GitHubConnection, error)
	// SetGitHubInstallation replaces the Connection's installation; ID 0
	// means none. It returns domain.ErrNotFound when there is no such
	// Connection.
	SetGitHubInstallation(ctx context.Context, id string, inst GitHubInstallation) error
	// SetGitHubWebhookURL returns domain.ErrNotFound when there is no such
	// Connection.
	SetGitHubWebhookURL(ctx context.Context, id, url string) error
	// DeleteGitHubConnection returns domain.ErrNotFound when there is no
	// such Connection.
	DeleteGitHubConnection(ctx context.Context, id string) error
}

// CloudflareConnections stores the Cloudflare Connection: one, or none.
type CloudflareConnections interface {
	// CloudflareConnection returns domain.ErrNotFound when there is none.
	CloudflareConnection(ctx context.Context) (domain.CloudflareConnection, error)
	// SaveCloudflareConnection stores c, replacing the one there was.
	SaveCloudflareConnection(ctx context.Context, c domain.CloudflareConnection) error
	// DeleteCloudflareConnection removes the Connection, if there is one.
	DeleteCloudflareConnection(ctx context.Context) error
}

type TemplateSetupStore interface {
	CreateTemplateSetup(context.Context, TemplateSetupRecord) error
	GetTemplateSetup(ctx context.Context, project, id string) (TemplateSetupRecord, error)
	ListTemplateSetups(ctx context.Context, project string) ([]TemplateSetupRecord, error)
	PendingTemplateSetups(context.Context) ([]TemplateSetupRecord, error)
	UpdateTemplateSetup(context.Context, TemplateSetupRecord, domain.TemplateSetupStatus) error
	CheckTemplateInternalName(ctx context.Context, project, name string) error
	CheckTemplateHostname(ctx context.Context, hostname string) error
	CreateTemplateDomain(ctx context.Context, project, setup, app string, d domain.Domain) error
	// CreateTemplateWorkloads writes the Apps, Databases and checkpoint, clearing
	// credentials from the accepted plan in the same transaction.
	CreateTemplateWorkloads(context.Context, TemplateSetupRecord) error
	ResumeFixedTemplateDatabases(context.Context) error
}

type CatalogStore interface {
	ReadCatalog(context.Context) (domain.CatalogSnapshot, error)
	SaveCatalog(context.Context, domain.CatalogSnapshot) error
}

type CatalogReleases interface {
	// FetchCatalog discovers the stable release and verifies its asset. For an
	// already accepted immutable tag it may return that tag without new bytes.
	FetchCatalog(ctx context.Context, cachedTag string) (domain.CatalogSnapshot, error)
}

// PasswordHasher turns a password into a self-describing hash string and
// checks a password against one.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, hash string) (bool, error)
	// NeedsRehash reports whether hash was made with other parameters
	// than Hash uses now.
	NeedsRehash(hash string) bool
}
