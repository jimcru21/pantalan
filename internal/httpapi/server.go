// Package httpapi exposes the REST API, the GitHub webhook and /healthz on
// the Dashboard listener, and mounts the Dashboard's own handler next to
// them. /api/v1 accepts either the Admin Token or the Dashboard's session
// cookie (ADR 0003), so the Dashboard and automation share one API.
package httpapi

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// NodeAgentPath is where the Node agents connect: nodelink.Path, which
// the seam's tests, whose Node agents dial it, keep the same.
const NodeAgentPath = "/node-agent"

type Deps struct {
	Recovery *service.RecoveryMode
	Apps     *service.AppService
	Projects *service.ProjectService
	// Nodes are the servers Pantalan manages.
	Nodes        *service.NodeService
	ImageCleanup *service.ImageCleanupService
	// Security reads and changes each Node's Firewall and SSH settings.
	Security *service.NodeSecurity
	SSHBans  *service.SSHBans
	// NodeSetup adds Build Nodes over SSH.
	NodeSetup *service.NodeSetupService
	// NodeAgents is the Node agents' endpoint (nodelink.Endpoint), served
	// at NodeAgentPath, and under its /registry/ for an App Node's pulls.
	NodeAgents http.Handler
	// DashboardPort is the Dashboard listener's port: an added Node's
	// Node agent connects to it unless the Admin says otherwise.
	DashboardPort string
	// Databases runs the Projects' Databases.
	Databases              *service.DatabaseService
	InstallationBackupKeys *service.InstallationBackupKeyService
	BackupVerification     *service.InstallationBackupVerificationService
	InstallationBackups    *service.InstallationBackupService
	VolumeRestore          *service.VolumeRestorePreparer
	Deployer               *service.Deployer
	// AppNodes reach the App Nodes' Docker, for their containers' stats,
	// and give each one's Public IP, for its Apps' A records.
	AppNodes *service.AppNodes
	Serving  *service.Serving
	AppLogs  *service.AppLogs
	GitHub   *service.GitHubService
	// Cloudflare is the Cloudflare Connection.
	Cloudflare *service.CloudflareService
	// Notifications are the Admin's Notifications.
	Notifications *service.NotificationService
	// Usage answers the Usage history of Apps, Databases and the Node.
	Usage    *service.UsageService
	Sessions Sessions // signs in and out, and checks the session cookie on /api/v1
	Hostname string   // the Node's, for the sign-in screen
	// Host, Docker and Events are what the Node overview reads; nil
	// shows that source as unavailable.
	Host   NodeHost
	Docker NodeDocker
	Events NodeEvents
	// PublicIP is the Node's Public IP for the overview; nil means
	// unknown.
	PublicIP NodePublicIP
	// Now is the clock disk usage is shared by; nil means time.Now.
	Now func() time.Time
	// After times an open stream's session re-checks; nil means
	// time.After.
	After func(time.Duration) <-chan time.Time
	// Stopping closes when the service shuts down, which ends every open
	// stream (the browser reconnects to the next run); nil never closes.
	Stopping      <-chan struct{}
	AdminToken    func() string
	WebhookSecret string
	Dashboard     http.Handler // everything outside /api, /webhooks and /healthz
	// AdminTools runs the Projects' admin tools, which
	// NewAdminToolsHandler serves on the Dashboard's second port,
	// AdminToolsPort.
	AdminTools     *service.AdminToolService
	AdminToolsPort string
	Upgrades       *service.UpgradeService
	Catalog        *service.CatalogService
	TemplateSetups *service.TemplateSetupService
	// DashboardDomain is the Dashboard's own public hostname.
	DashboardDomain *service.DashboardDomainService
	Log             *slog.Logger
}

type handler struct {
	deps            Deps
	diskUsage       sharedDiskUsage
	dockerSummary   sharedDockerSummary
	restoreMu       sync.Mutex
	restorePreviews map[string]*restorePreparation
}

func NewHandler(deps Deps) http.Handler {
	return newHandler(deps, nil)
}

// observedMux reports registrations to the contract test while still using
// ServeMux's parser and routing in both production and tests.
type observedMux struct {
	*http.ServeMux
	observe func(string)
}

func (m observedMux) Handle(pattern string, handler http.Handler) {
	m.ServeMux.Handle(pattern, handler)
	if m.observe != nil {
		m.observe(pattern)
	}
}

func (m observedMux) HandleFunc(pattern string, handler http.HandlerFunc) {
	m.Handle(pattern, handler)
}

func newHandler(deps Deps, observe func(string)) http.Handler {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.After == nil {
		deps.After = time.After
	}
	h := &handler{deps: deps, diskUsage: sharedDiskUsage{now: deps.Now}, restorePreviews: make(map[string]*restorePreparation)}

	api := observedMux{http.NewServeMux(), observe}
	api.HandleFunc("GET /api/v1/recovery", h.recoveryChecklist)
	api.HandleFunc("GET /api/v1/recovery/domains/{hostname}", h.reviewRecoveryDomain)
	api.HandleFunc("POST /api/v1/recovery/actions", h.recoveryAction)
	api.HandleFunc("POST /api/v1/recovery/nodes/{id}/reenroll", h.reenrollNode)
	api.HandleFunc("GET /api/v1/bans", h.listBans)
	api.HandleFunc("GET /api/v1/nodes/{id}/bans", h.nodeBans)
	api.HandleFunc("DELETE /api/v1/bans/ssh/{ip}", h.liftSharedSSHBan)
	api.HandleFunc("DELETE /api/v1/nodes/{id}/bans/ssh/{ip}", h.liftSharedSSHBan)
	api.HandleFunc("DELETE /api/v1/bans/apps/{app}/{ip}", h.liftAppBan)
	api.HandleFunc("DELETE /api/v1/nodes/{id}/bans/apps/{app}/{ip}", h.liftAppBan)
	api.HandleFunc("GET /api/v1/nodes", h.listNodes)
	api.HandleFunc("POST /api/v1/nodes", h.addNode)
	api.HandleFunc("GET /api/v1/nodes/new", h.newNode)
	api.HandleFunc("GET /api/v1/nodes/image-cleanup", h.imageCleanup)
	api.HandleFunc("PUT /api/v1/nodes/image-cleanup", h.setImageCleanup)
	api.HandleFunc("POST /api/v1/nodes/{id}/setup", h.setUpNodeAgain)
	api.HandleFunc("GET /api/v1/nodes/{id}/setup/stream", h.streamNodeSetup)
	api.HandleFunc("DELETE /api/v1/nodes/{id}", h.removeNode)
	api.HandleFunc("GET /api/v1/nodes/{id}", h.getNode)
	api.HandleFunc("GET /api/v1/nodes/{id}/images", h.localImages)
	api.HandleFunc("DELETE /api/v1/nodes/{id}/images/{image}", h.deleteLocalImage)
	api.HandleFunc("PUT /api/v1/nodes/{id}", h.renameNode)
	api.HandleFunc("GET /api/v1/nodes/{id}/usage", h.nodeUsage)
	api.HandleFunc("GET /api/v1/nodes/{id}/capacity", h.nodeCapacity)
	api.HandleFunc("GET /api/v1/nodes/{id}/ssh/protection", h.nodeSSHProtection(domain.SSHProtectionRead))
	api.HandleFunc("POST /api/v1/nodes/{id}/ssh/protection/"+string(domain.SSHProtectionEnable), h.nodeSSHProtection(domain.SSHProtectionEnable))
	api.HandleFunc("POST /api/v1/nodes/{id}/ssh/protection/"+string(domain.SSHProtectionDisable), h.nodeSSHProtection(domain.SSHProtectionDisable))
	api.HandleFunc("POST /api/v1/nodes/{id}/ssh/protection/"+string(domain.SSHProtectionUnban)+"/{ip}", h.nodeSSHProtection(domain.SSHProtectionUnban))
	api.HandleFunc("GET /api/v1/nodes/{id}/firewall", h.nodeFirewall)
	api.HandleFunc("GET /api/v1/nodes/{id}/ssh", h.nodeSSHStatus)
	for _, action := range []domain.SSHChangeAction{domain.SSHApply, domain.SSHConfirm, domain.SSHRevert} {
		api.HandleFunc("POST /api/v1/nodes/{id}/ssh/"+string(action), h.changeNodeSSH(action))
	}
	api.HandleFunc("PUT /api/v1/nodes/{id}/firewall", h.turnFirewall)
	api.HandleFunc("PUT /api/v1/nodes/{id}/firewall/docker-protection", h.changeDockerProtection)
	api.HandleFunc("POST /api/v1/nodes/{id}/firewall/rules", h.openPort)
	api.HandleFunc("PUT /api/v1/nodes/{id}/firewall/rules/{rule}", h.editRule)
	api.HandleFunc("DELETE /api/v1/nodes/{id}/firewall/rules/{rule}", h.closeRule)
	api.HandleFunc("PUT /api/v1/nodes/{id}/public-ip", h.setNodePublicIP)
	api.HandleFunc("POST /api/v1/nodes/{id}/refresh", h.refreshNode)
	api.HandleFunc("GET /api/v1/ssh-keys", h.listSSHKeys)
	api.HandleFunc("POST /api/v1/ssh-keys", h.saveSSHKey)
	api.HandleFunc("DELETE /api/v1/ssh-keys/{id}", h.deleteSSHKey)
	api.HandleFunc("GET /api/v1/projects", h.listProjects)
	api.HandleFunc("POST /api/v1/projects", h.createProject)
	api.HandleFunc("GET /api/v1/projects/{id}", h.getProject)
	api.HandleFunc("PUT /api/v1/projects/{id}", h.saveProjectSettings)
	api.HandleFunc("DELETE /api/v1/projects/{id}", h.deleteProject)
	// POST gives this read-only Dashboard action the session's same-origin check.
	api.HandleFunc("POST /api/v1/projects/{id}/templates/{slug}/review", h.reviewTemplate)
	api.HandleFunc("POST /api/v1/internal-name-preview", h.previewInternalName)
	api.HandleFunc("GET /api/v1/projects/{id}/template-setups", h.listTemplateSetups)
	api.HandleFunc("GET /api/v1/projects/{id}/template-setups/{setup}", h.getTemplateSetup)
	api.HandleFunc("PUT /api/v1/projects/{id}/template-setups/{setup}", h.confirmTemplateSetup)
	api.HandleFunc("POST /api/v1/projects/{id}/template-setups/{setup}/resume", h.resumeTemplateSetup)
	api.HandleFunc("POST /api/v1/projects/{id}/template-setups/{setup}/abandon", h.abandonTemplateSetup)
	api.HandleFunc("GET /api/v1/apps", h.listApps)
	api.HandleFunc("POST /api/v1/apps", h.createApp)
	api.HandleFunc("GET /api/v1/apps/{id}", h.getApp)
	api.HandleFunc("PUT /api/v1/apps/{id}", h.updateApp)
	api.HandleFunc("DELETE /api/v1/apps/{id}", h.deleteApp)
	api.HandleFunc("GET /api/v1/apps/{id}/env", h.getEnv)
	api.HandleFunc("PUT /api/v1/apps/{id}/env", h.putEnv)
	api.HandleFunc("POST /api/v1/apps/{id}/domains", h.addDomain)
	api.HandleFunc("PATCH /api/v1/apps/{id}/domains/{hostname}", h.updateDomain)
	api.HandleFunc("DELETE /api/v1/apps/{id}/domains/{hostname}", h.removeDomain)
	api.HandleFunc("POST /api/v1/apps/{id}/domains/{hostname}/certificate/retry", h.retryCertificate)
	api.HandleFunc("POST /api/v1/apps/{id}/domains/{hostname}/dns-record/replace", h.replaceDNSRecord)
	api.HandleFunc("GET /api/v1/apps/{id}/volumes", h.listVolumes)
	api.HandleFunc("POST /api/v1/apps/{id}/volumes", h.addVolume)
	api.HandleFunc("PATCH /api/v1/apps/{id}/volumes/{volumeID}", h.updateVolume)
	api.HandleFunc("DELETE /api/v1/apps/{id}/volumes/{volumeID}", h.removeVolume)
	api.HandleFunc("GET /api/v1/apps/{id}/volume-backup-schedule", h.getVolumeBackupSchedule)
	api.HandleFunc("PUT /api/v1/apps/{id}/volume-backup-schedule", h.setVolumeBackupSchedule)
	api.HandleFunc("GET /api/v1/apps/{id}/volume-backups", h.listVolumeBackups)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-backups", h.startVolumeBackup)
	api.HandleFunc("GET /api/v1/apps/{id}/volume-backups/{backupID}", h.getVolumeBackup)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-backups/{backupID}/retry", h.retryVolumeBackup)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-backups/{backupID}/discard", h.discardVolumeBackup)
	api.HandleFunc("DELETE /api/v1/apps/{id}/volume-backups/{backupID}", h.removeVolumeBackup)
	api.HandleFunc("GET /api/v1/apps/{id}/volume-restore", h.getVolumeRestore)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-restore/preview", h.prepareVolumeRestore)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-restore/preview/cancel", h.cancelVolumeRestore)
	api.HandleFunc("POST /api/v1/apps/{id}/volume-restore", h.applyVolumeRestore)
	for _, action := range []string{"rollback", "discard", "reconcile", "abandon"} {
		api.HandleFunc("POST /api/v1/apps/{id}/volume-restore/{setID}/"+action, h.changeVolumeSet(action))
	}
	api.HandleFunc("GET /api/v1/apps/{id}/deployments", h.listDeployments)
	api.HandleFunc("POST /api/v1/apps/{id}/deployments", h.deploy)
	api.HandleFunc("GET /api/v1/apps/{id}/deployments/{deploymentID}", h.getDeployment)
	api.HandleFunc("POST /api/v1/apps/{id}/deployments/{deploymentID}/redeploy", h.redeploy)
	api.HandleFunc("POST /api/v1/apps/{id}/deployments/{deploymentID}/rollback", h.rollbackDeployment)
	api.HandleFunc("POST /api/v1/apps/{id}/deployments/{deploymentID}/cancel", h.cancelDeployment)
	api.HandleFunc("GET /api/v1/apps/{id}/deployments/{deploymentID}/log", h.deploymentLog)
	api.HandleFunc("GET /api/v1/apps/{id}/deployments/{deploymentID}/log/stream", h.streamDeploymentLog)
	api.HandleFunc("GET /api/v1/apps/{id}/log/stream", h.streamAppLog)
	api.HandleFunc("GET /api/v1/apps/{id}/http-access-log", h.getHTTPAccessLog)
	api.HandleFunc("PUT /api/v1/apps/{id}/http-access-log", h.putHTTPAccessLog)
	api.HandleFunc("GET /api/v1/apps/{id}/stats", h.appStats)
	api.HandleFunc("GET /api/v1/apps/{id}/usage", h.appUsage)
	api.HandleFunc("POST /api/v1/apps/{id}/move", h.moveApp)
	api.HandleFunc("POST /api/v1/apps/{id}/stop", h.appAction(h.deps.Deployer.StopApp))
	api.HandleFunc("POST /api/v1/apps/{id}/start", h.appAction(h.deps.Deployer.StartApp))
	api.HandleFunc("POST /api/v1/apps/{id}/restart", h.appAction(h.deps.Deployer.RestartApp))
	api.HandleFunc("DELETE /api/v1/apps/{id}/out-of-memory", h.noContent(h.deps.Apps.DismissOutOfMemory))
	api.HandleFunc("GET /api/v1/deployments/{id}/logs", h.deploymentLogs)
	api.HandleFunc("GET /api/v1/databases", h.listDatabases)
	api.HandleFunc("POST /api/v1/databases", h.createDatabase)
	api.HandleFunc("GET /api/v1/databases/{id}", h.getDatabase)
	api.HandleFunc("GET /api/v1/databases/{id}/connection", h.databaseConnection)
	api.HandleFunc("GET /api/v1/databases/{id}/storage", h.databaseStorage)
	api.HandleFunc("GET /api/v1/databases/{id}/stats", h.databaseStats)
	api.HandleFunc("GET /api/v1/databases/{id}/usage", h.databaseUsage)
	api.HandleFunc("DELETE /api/v1/databases/{id}/out-of-memory", h.noContent(h.deps.Databases.DismissOutOfMemory))
	api.HandleFunc("DELETE /api/v1/databases/{id}/restore-error", h.noContent(h.deps.Databases.DismissRestoreError))
	api.HandleFunc("GET /api/v1/databases/{id}/log/stream", h.streamDatabaseLog)
	api.HandleFunc("GET /api/v1/databases/{id}/admin-tool", h.openAdminTool)
	api.HandleFunc("DELETE /api/v1/databases/{id}", h.noContent(h.deps.Databases.Delete))
	api.HandleFunc("POST /api/v1/databases/{id}/stop", h.databaseAction(h.deps.Databases.Stop))
	api.HandleFunc("POST /api/v1/databases/{id}/start", h.databaseAction(h.deps.Databases.Start))
	api.HandleFunc("POST /api/v1/databases/{id}/restart", h.databaseAction(h.deps.Databases.Restart))
	api.HandleFunc("POST /api/v1/databases/{id}/password", h.changeDatabasePassword)
	api.HandleFunc("PUT /api/v1/databases/{id}/size", h.changeDatabaseSize)
	api.HandleFunc("PUT /api/v1/databases/{id}/backup-schedule", h.setBackupSchedule)
	api.HandleFunc("GET /api/v1/databases/{id}/backups", h.listBackups)
	api.HandleFunc("POST /api/v1/databases/{id}/backups", h.backUp)
	api.HandleFunc("GET /api/v1/databases/{id}/backups/{backupID}/download", h.downloadBackup)
	api.HandleFunc("DELETE /api/v1/databases/{id}/backups/{backupID}", h.deleteBackup)
	api.HandleFunc("POST /api/v1/databases/{id}/backups/{backupID}/restore", h.restoreBackup)
	api.HandleFunc("POST /api/v1/databases/{id}/backups/restore-s3", h.restoreS3Backup)
	api.HandleFunc("GET /api/v1/github-connections", h.listGitHubConnections)
	api.HandleFunc("POST /api/v1/github-connections", h.connectGitHub)
	api.HandleFunc("POST /api/v1/github-connections/manifests", h.gitHubManifest)
	api.HandleFunc("PUT /api/v1/github-connections/{id}/webhook-url", h.setGitHubWebhookURL)
	api.HandleFunc("DELETE /api/v1/github-connections/{id}", h.deleteGitHubConnection)
	api.HandleFunc("GET /api/v1/github-connections/{id}/repositories", h.listGitHubRepositories)
	api.HandleFunc("GET /api/v1/github-connections/{id}/repositories/{owner}/{repo}/branches", h.listGitHubBranches)
	api.HandleFunc("GET /api/v1/notifications", h.listNotifications)
	api.HandleFunc("GET /api/v1/notifications/unseen", h.unseenNotifications)
	api.HandleFunc("POST /api/v1/notifications/seen", h.markNotificationsSeen)
	api.HandleFunc("POST /api/v1/notifications/clear", h.clearNotifications)
	api.HandleFunc("GET /api/v1/notifications/stream", h.streamNotifications)
	api.HandleFunc("GET /api/v1/notifications/webhook", h.notificationWebhook)
	api.HandleFunc("PUT /api/v1/notifications/webhook", h.setNotificationWebhook)
	api.HandleFunc("POST /api/v1/notifications/webhook/test", h.testNotificationWebhook)
	api.HandleFunc("GET /api/v1/upgrade", h.upgrade)
	api.HandleFunc("POST /api/v1/upgrade/check", h.checkReleases)
	api.HandleFunc("POST /api/v1/upgrade", h.requestUpgrade)
	api.HandleFunc("GET /api/v1/catalog", h.readCatalog)
	api.HandleFunc("POST /api/v1/catalog/refresh", h.refreshCatalog)
	api.HandleFunc("PUT /api/v1/upgrade/automatic", h.setAutomaticUpgrades)
	api.HandleFunc("POST /api/v1/upgrade/automatic/resume", h.resumeAutomaticUpgrades)
	api.HandleFunc("GET /api/v1/dashboard-domain", h.dashboardDomain)
	api.HandleFunc("PUT /api/v1/dashboard-domain", h.setDashboardDomain)
	api.HandleFunc("DELETE /api/v1/dashboard-domain", h.removeDashboardDomain)
	api.HandleFunc("POST /api/v1/dashboard-domain/certificate/retry", h.retryDashboardCertificate)
	api.HandleFunc("GET /api/v1/backup-destination", h.backupDestination)
	api.HandleFunc("PUT /api/v1/backup-destination", h.saveBackupDestination)
	api.HandleFunc("DELETE /api/v1/backup-destination", h.removeBackupDestination)
	api.HandleFunc("GET /api/v1/installation-backup-keys", h.installationBackupKeys)
	api.HandleFunc("POST /api/v1/installation-backup-keys", h.generateRecoveryKit)
	api.HandleFunc("POST /api/v1/installation-backup-keys/confirm", h.confirmRecoveryKit)
	api.HandleFunc("GET /api/v1/installation-backup-verification", h.installationBackupVerification)
	api.HandleFunc("POST /api/v1/installation-backup-verification", h.importInstallationBackupReceipt)
	api.HandleFunc("POST /api/v1/installation-backup-verification/copy", h.verifyInstallationBackupCopy)
	api.HandleFunc("PUT /api/v1/installation-backup-verification/verifier", h.setInstallationBackupVerifier)
	api.HandleFunc("GET /api/v1/installation-backups", h.installationBackupStatus)
	api.HandleFunc("POST /api/v1/installation-backups", h.createInstallationBackup)
	api.HandleFunc("PUT /api/v1/installation-backups/schedule", h.setInstallationBackupSchedule)
	api.HandleFunc("GET /api/v1/installation-backups/{id}/download", h.downloadInstallationBackup)
	api.HandleFunc("DELETE /api/v1/installation-backups/{id}", h.deleteInstallationBackup)
	api.HandleFunc("GET /api/v1/cloudflare-connection", h.cloudflareConnection)
	api.HandleFunc("PUT /api/v1/cloudflare-connection", h.saveCloudflareConnection)
	api.HandleFunc("DELETE /api/v1/cloudflare-connection", h.removeCloudflareConnection)
	api.HandleFunc("POST /api/v1/cloudflare-connection/check", h.checkCloudflareToken)
	api.HandleFunc("POST /api/v1/cloudflare-connection/refresh", h.refreshCloudflareConnection)
	api.HandleFunc("GET /api/v1/zones/{zone}/records", h.zoneRecords)
	api.HandleFunc("POST /api/v1/zones/{zone}/records", h.createZoneRecord)
	api.HandleFunc("PUT /api/v1/zones/{zone}/records/{id}", h.updateZoneRecord)
	api.HandleFunc("DELETE /api/v1/zones/{zone}/records/{id}", h.deleteZoneRecord)
	api.HandleFunc("GET /api/v1/node", h.node)
	api.HandleFunc("GET /api/v1/node/containers", h.nodeContainers)
	api.HandleFunc("GET /api/v1/node/images", h.nodeImages)
	api.HandleFunc("GET /api/v1/node/docker", h.nodeDocker)
	api.HandleFunc("GET /api/v1/node/events", h.nodeEvents)
	api.HandleFunc("GET /api/v1/node/usage", h.nodeUsage)

	mux := observedMux{http.NewServeMux(), observe}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	// Signing in takes no credential. The session routes set and clear the
	// cookie, so only a same-origin request may call them, whatever
	// credential it carries.
	sameOrigin := http.NewCrossOriginProtection()
	mux.HandleFunc("GET /api/v1/login-info", h.loginInfo)
	mux.Handle("DELETE /api/v1/sessions/current", sameOrigin.Handler(http.HandlerFunc(h.signOut)))
	for route, handle := range map[string]http.HandlerFunc{
		"POST /api/v1/sessions":                         h.signIn,
		"POST /api/v1/sessions/authorize":               h.authorizeSetup,
		"POST /api/v1/sessions/verify":                  h.verifyAuthenticator,
		"POST /api/v1/sessions/confirm":                 h.confirmAuthenticator,
		"PUT /api/v1/sessions/current/password":         h.changePassword,
		"POST /api/v1/sessions/current/authenticator":   h.setupAuthenticator,
		"DELETE /api/v1/sessions/current/authenticator": h.disableAuthenticator,
		"POST /api/v1/sessions/current/recovery-codes":  h.regenerateRecoveryCodes,
	} {
		mux.Handle(route, sameOrigin.Handler(dashboardOnly(handle)))
	}
	// Checking the session must not extend it, as requireCredential's
	// Authenticate would, so it is out here too.
	mux.HandleFunc("GET /api/v1/sessions/current", h.checkSession)
	// Everything else under /api: the Admin Token or a live session cookie.
	var authenticated http.Handler = api.ServeMux
	if deps.Recovery != nil {
		authenticated = h.restrictRecoveryAPI(api.ServeMux)
	}
	mux.Handle("/api/", requireCredential(deps.AdminToken, deps.Sessions, deps.Log, authenticated))
	// Authenticated by a Node's secret, and by nothing else; a Node's
	// secret opens nothing else.
	mux.Handle("GET "+NodeAgentPath, deps.NodeAgents)
	// Registry access needs an in-flight authorized build on either boot path.
	mux.Handle(NodeAgentPath+"/registry/", deps.NodeAgents)
	if deps.Recovery == nil {
		mux.Handle("OPTIONS "+NodeAgentPath+"/private", deps.NodeAgents)
		mux.Handle("POST "+NodeAgentPath+"/private", deps.NodeAgents)
		// Authenticated by HMAC signature, not the admin token.
		mux.HandleFunc("POST /webhooks/github", h.githubWebhook)
	} else {
		mux.Handle(NodeAgentPath+"/", http.NotFoundHandler())
		mux.HandleFunc("POST /webhooks/github", h.blockRecovery)
	}
	// No other path under /webhooks/ is a Dashboard page.
	mux.Handle("/webhooks/", http.NotFoundHandler())
	// Every other path is the Dashboard's: a page, or a hashed asset.
	mux.Handle("/", deps.Dashboard)

	return logRequests(deps.Log, noStoreAPI(mux.ServeMux))
}
