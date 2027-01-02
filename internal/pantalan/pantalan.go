// Package pantalan wires Pantalan's services and HTTP handlers from the
// adapters it is handed, runs startup recovery in order and starts the
// background workers (ADR 0010). cmd/pantalan hands it the real adapters,
// the httpapi test seam fakes; it imports no adapter itself.
package pantalan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/dashboard"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

// Store is every repository the services read and write.
type Store interface {
	service.AppRepository
	service.DeploymentRepository
	service.PrivateAppStore
	service.ProjectRepository
	service.NodeRepository
	service.DatabaseRepository
	service.GitHubConnections
	service.Credentials
	service.NotificationRepository
	service.AdminTokenRotationStore
	service.UsageRepository
	service.UpgradeSettings
	service.CatalogStore
	service.TemplateSetupStore
	service.DashboardDomainSettings
	service.CloudflareConnections
	service.BackupDestinations
	service.InstallationBackupKeyStore
	service.InstallationBackupVerificationStore
	service.InstallationBackupStore
	service.ImageCleanupStore
	service.SSHBanStore
	service.AppBanStore
	service.RecoveryStore
	service.VolumeCaptureStore
	service.VolumeBackupStore
	service.VolumeBackupScheduleStore
	service.VolumeSetStore
}

// Runtime runs the containers, and knows the Node's CPUs and memory.
type Runtime interface {
	service.Runtime
	NodeTotals(ctx context.Context) (cpus int, memory int64, err error)
}

// Queue runs queued Deployments on workers until ctx ends.
type Queue interface {
	service.Scheduler
	Run(ctx context.Context, workers int, run func(context.Context, string) error, log *slog.Logger)
}

// Sampler samples the Node's host on each tick until ctx ends.
type Sampler interface {
	httpapi.NodeHost
	Run(ctx context.Context, ticks <-chan time.Time)
}

// EventStream follows Docker's events until ctx ends, waiting out backoff
// before each reconnect.
type EventStream interface {
	httpapi.NodeEvents
	Run(ctx context.Context, backoff func(time.Duration) <-chan time.Time)
	// Subscribe has f hear each container event, before Run.
	Subscribe(f func(service.ContainerEvent))
}

// Edges are what Pantalan runs on: the adapters behind every port, the
// Node's facts, and the ticks that drive the background workers.
type Edges struct {
	Store             Store
	RecoveryMode      bool
	RecoveryInventory func(context.Context) (domain.RecoveryInventory, error)
	VolumeCapture     service.VolumeCaptureNode
	VolumeSets        service.VolumeSetNode
	Source            service.SourceFetcher
	Builders          map[domain.BuildType]service.Builder
	// BuildNodeBuilders build on the Build Node once it is ready, through
	// the Build Node's Docker, which Pantalan serves on the unix socket
	// BuildNodeSocket; "" serves none.
	BuildNodeBuilders map[domain.BuildType]service.Builder
	BuildNodeSocket   string
	// PinnedContainers are the Build Node's containers on images pinned
	// in Pantalan's code, put back on their pins before a build there;
	// nil checks none.
	PinnedContainers service.PinnedContainers
	// BuildNodeRegistry is the Build Node's registry's address on its
	// loopback, which Pantalan relays through its Node agent's link on
	// BuildNodeRegistryRelay, an address on its own Node's loopback (ADR
	// 0019); "" relays none. Builds on the Build Node push to, and
	// Pantalan's Node pulls from, the relay's address, so it must be the
	// registry's on the Build Node too.
	BuildNodeRegistry, BuildNodeRegistryRelay string
	Runtime                                   Runtime
	// AppNodeDocker is the Docker of added App Node id, which Pantalan
	// serves, through its Node agent's link, on the unix socket socket in
	// the directory AppNodeSockets.
	AppNodeDocker   func(id, socket string) AppNodeDocker
	AppNodeSockets  string
	PrivateRelays   func(context.Context, string, []service.PrivateRelay) error
	PrivateSocket   func(*service.PrivateApps) error
	AdminRelays     func(context.Context, domain.Engine, string, []service.PrivateRelay) error
	AdminSocket     func(*service.AdminToolService) error
	ProjectStream   service.ProjectStream
	Health          service.HealthChecker
	Router          service.Router
	Certificates    service.Certificates // the certificate authorities
	GitHub          service.GitHub
	Releases        service.Releases // Pantalan's own, on GitHub
	CatalogReleases service.CatalogReleases
	Cloudflare      service.Cloudflare
	UpgradeRunner   service.UpgradeRunner
	UpgradeWorkGate func() (func(), error)
	// Firewall is the Firewall of the Node Pantalan is installed on.
	Firewall      service.Firewall
	SSHStatus     service.SSHSignIn
	SSHProtection service.SSHProtection
	Webhook       service.WebhookSender
	Hasher        service.PasswordHasher
	// Containers reads App and Database Logs.
	Containers   service.ContainerLogs
	Docker       httpapi.NodeDocker
	LocalImages  service.ImageDocker
	LinkedImages service.LinkedImageDocker
	PublicIP     httpapi.NodePublicIP
	// NodeStatus reads the Node for its status's background check.
	NodeStatus service.NodeReader
	// Usage reads the containers of Apps and Databases for their Usage.
	Usage   service.UsageReader
	Queue   Queue
	Workers int // how many Deployments run at once
	Sampler Sampler
	Events  EventStream
	// SSH signs in to a server Pantalan adds as a Node, for its setup.
	SSH service.SSH
	// Version is Pantalan's, which every Node agent runs, and Binary opens
	// Pantalan's own binary, which Node setup copies and a Node agent of
	// another version is sent.
	Version string
	Binary  func() (io.ReadCloser, error)
	// NodeAgents makes the Node agents' endpoint (nodelink.Endpoint) on
	// nodes, which closes their links once stopping closes.
	NodeAgents func(nodes *service.NodeService, private *service.PrivateApps, stopping <-chan struct{}) http.Handler
	// PrepareNode is the installer's script that Node setup runs on a
	// server to check it and apply the installer's Docker rules.
	PrepareNode func(arch, role string) string
	// DashboardKey is the Dashboard certificate's key pin, which an added
	// Node's Node agent trusts; DashboardPort the Dashboard listener's
	// port, which it connects to unless the Admin says otherwise.
	DashboardKey  func() string
	DashboardPort string
	// CertificatesMade is handed the CertificateService before anything
	// runs: Router and Certificates ask it, and it needs them.
	CertificatesMade func(*service.CertificateService)

	Log     *slog.Logger
	Now     func() time.Time
	DataDir string // Deployment Logs and build checkouts
	// BackupDir is where Databases' Backups are kept.
	BackupDir                  string
	BackupUpload               service.BackupUploader
	VolumeBackupUpload         service.VersionedBackupUploader
	SealVolumeBackup           service.SealVolumeBackup
	BackupDownload             service.BackupObjectDownload
	VolumeRestoreVerify        service.VolumeRestoreVerify
	VolumeRestoreContainer     func(context.Context, string) (service.VolumeRestoreContainer, error)
	VolumeRestoreSpace         func(context.Context) (service.VolumeRestoreSpace, error)
	InstallationBackupCapture  service.InstallationBackupCapture
	InstallationBackupVerifier service.InstallationBackupVerifier
	InstallationBackupTicks    <-chan time.Time
	VolumeBackupTicks          <-chan time.Time
	Files                      fs.FS // the built SPA

	Hostname          string
	AdminToken        func() string
	AdminTokenJournal service.AdminTokenRotationJournal
	WebhookSecret     string
	AdminToolsPort    string // "" when the admin tools aren't served
	NoHTTPS           error  // why the HTTPS listener isn't up; nil when it is

	// Each tick runs its worker: the daily maintenance (Domains'
	// Certificate expiry check and session pruning), the daily Backups'
	// check, the admin tools' idle check and the Node status check.
	DailyTicks, BackupTicks, IdleTicks, NodeTicks <-chan time.Time
	// RefreshTicks run the added Nodes' Node refresh, daily: on ticks of
	// their own, as a Node refresh waits for the builds running.
	RefreshTicks <-chan time.Time
	// ReleaseTicks check for a newer Release, daily.
	ReleaseTicks <-chan time.Time
	// UpgradePollTicks read Upgrade results and suspensions between Release checks.
	UpgradePollTicks <-chan time.Time
	// UsageTicks record the Usage of the minute each names; they come
	// at each whole minute.
	UsageTicks <-chan time.Time
	// SampleTicks and EventsBackoff are the Sampler's and EventStream's.
	SampleTicks   <-chan time.Time
	EventsBackoff func(time.Duration) <-chan time.Time

	// The timers the services wait on; nil means real time. After is
	// every service's but these two: SettleAfter, the Deployer's settle
	// period, and HashAfter, the AdminService's wait for a hash slot.
	After, SettleAfter, HashAfter func(time.Duration) <-chan time.Time
	AdminSeeds                    service.AdminSeedCipher
	// BuildLimit is how long a Deployment may build; 0 is an hour.
	BuildLimit time.Duration
}

// AppNodeDocker is an added App Node's Docker: the Runtime its
// containers run in, what reads their Logs and Usage, and its event
// stream, which Crashes are heard from.
type AppNodeDocker struct {
	RecoveryInventory func(context.Context) (domain.RecoveryInventory, error)
	RestoreContainer  func(context.Context, string) (service.VolumeRestoreContainer, error)
	Runtime           service.Runtime
	Containers        service.ContainerLogs
	Usage             service.UsageReader
	Events            EventStream
	PrivateRelays     func(context.Context, string, []service.PrivateRelay) error
}

// Running is Pantalan, started. The services are for what runs beside
// the handlers: serve's Dashboard certificate renewal, and tests setting
// a scene up.
type Running struct {
	Deployer      *service.Deployer
	Certificates  *service.CertificateService
	Notifications *service.NotificationService
	Admins        *service.AdminService
	Apps          *service.AppService
	Nodes         *service.NodeService
	VolumeRestore *service.VolumeRestorePreparer

	// BuildNodeRegistryRelay is the bound address, or empty if disabled.
	BuildNodeRegistryRelay string

	handler, adminTools http.Handler
	workers             sync.WaitGroup
	mu                  sync.Mutex
	stopping            bool // Wait has begun: no worker starts
}

// Handler serves the Dashboard and its API.
func (r *Running) Handler() http.Handler { return r.handler }

// AdminToolsHandler serves the admin tools.
func (r *Running) AdminToolsHandler() http.Handler { return r.adminTools }

// Wait returns once every worker has stopped, after ctx ends.
func (r *Running) Wait() {
	r.mu.Lock()
	r.stopping = true
	r.mu.Unlock()
	r.workers.Wait()
}

// spawn starts f as a worker, unless Wait has begun: a Node agent can
// connect while Pantalan stops, and a WaitGroup must not grow from zero
// during its Wait. It reports whether f started.
func (r *Running) spawn(f func()) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return false
	}
	r.workers.Go(f)
	return true
}

// Start builds the services and handlers from e, recovers what a stop
// cut off and starts the workers, which run until ctx ends.
func Start(ctx context.Context, e Edges) (*Running, error) {
	store, log := e.Store, e.Log
	r := &Running{}
	// On real time, not e.Now and e.After: a build takes as long as it takes.
	turns := service.NewTurns(time.Now, time.After)
	turns.UseUpgradeWorkGate(e.UpgradeWorkGate)
	pinned := e.PinnedContainers
	if e.RecoveryMode {
		pinned = nil // an approved build can use the existing registry, not replace it
	}
	nodes := service.NewNodeService(store, service.NodeAgentVersion{Version: e.Version, Binary: e.Binary, After: e.After}, pinned, turns)
	if e.RecoveryMode {
		nodes.PreserveRecoveryLinks()
	}
	sshBans, err := service.NewSSHBans(ctx, nodes, e.SSHProtection, store, e.Now)
	if err != nil {
		return nil, fmt.Errorf("open shared SSH bans: %w", err)
	}
	var point string
	if e.RecoveryMode {
		reason, err := e.UpgradeRunner.Suspension()
		if err != nil {
			return nil, fmt.Errorf("identify the Local recovery point: %w", err)
		}
		if id, ok := strings.CutPrefix(reason, "local-recovery: "); ok {
			point = id
		}
	}
	webhook := e.Webhook
	if point != "" {
		webhook = nil // Local rollback can revive a previously revoked destination.
	}
	notifications := service.NewNotificationService(service.NotificationDeps{Repo: store, Now: e.Now, Webhook: webhook, After: e.After, Log: log})
	installationBackups := service.NewInstallationBackupService(service.InstallationBackupDeps{
		Store: store, Keys: store, Destinations: store, Capture: e.InstallationBackupCapture,
		Upload: e.BackupUpload, Notifications: notifications, DataDir: e.DataDir, Now: e.Now, Log: log,
	})
	usage := service.NewUsageService(service.UsageDeps{Points: store, Reader: e.Usage, Nodes: nodes, Apps: store, Deployments: store, Databases: store, Projects: store, Notifications: notifications, Log: log, Now: e.Now})
	e.Events.Subscribe(func(ev service.ContainerEvent) { usage.ObserveContainer(ctx, ev) })
	// Every stop the services make is expected: its die is no Crash.
	runtime := usage.ExpectingStops(e.Runtime)
	var eventsMu sync.Mutex
	appNodeEvents := map[string]EventStream{} // by Node ID
	firstDocker := service.NodeDocker{
		Runtime: runtime, Containers: e.Containers, Usage: e.Usage, SyncPrivateRelays: e.PrivateRelays,
		RecoveryInventory: e.RecoveryInventory, RestoreContainer: e.VolumeRestoreContainer, RestoreSpace: e.VolumeRestoreSpace,
	}
	if e.LocalImages != nil {
		firstDocker.ImageDocker = func() (service.ImageDocker, error) { return e.LocalImages, nil }
	}
	appNodes := service.NewAppNodes(service.AppNodeDeps{
		Nodes: nodes, Log: log, Docker: firstDocker, Health: e.Health, Router: e.Router, PublicIP: e.PublicIP,
		Certificates: e.Certificates, ProjectStream: e.ProjectStream, VolumeCapture: e.VolumeCapture, VolumeSets: e.VolumeSets, AddedDocker: func(id string) (service.NodeDocker, error) {
			socket := filepath.Join(e.AppNodeSockets, id+".sock")
			ln, err := listenOwnerOnly(socket)
			if err != nil {
				return service.NodeDocker{}, err
			}
			if !r.spawn(func() { nodes.ServeDocker(ctx, id, ln, log) }) {
				ln.Close()
				return service.NodeDocker{}, ctx.Err()
			}
			d := e.AppNodeDocker(id, socket)
			d.Events.Subscribe(func(ev service.ContainerEvent) { usage.ObserveContainer(ctx, ev) })
			eventsMu.Lock()
			appNodeEvents[id] = d.Events
			eventsMu.Unlock()
			return service.NodeDocker{
				Runtime: usage.ExpectingStops(d.Runtime), Containers: d.Containers, Usage: d.Usage, SyncPrivateRelays: d.PrivateRelays,
				RecoveryInventory: d.RecoveryInventory, RestoreContainer: d.RestoreContainer,
				RestoreSpace: func(ctx context.Context) (service.VolumeRestoreSpace, error) {
					return nodes.ReadVolumeRestoreSpace(ctx, id)
				},
				ImageDocker: func() (service.ImageDocker, error) {
					return nodes.ImageDockerOnLink(id, e.LinkedImages)
				},
			}, nil
		},
	})
	var private *service.PrivateApps
	if !e.RecoveryMode && e.PrivateRelays != nil {
		private = service.NewPrivateApps(store, appNodes, log)
		if err := e.PrivateSocket(private); err != nil {
			return nil, fmt.Errorf("serve private App endpoints: %w", err)
		}
	}
	usage.UseAppNodes(appNodes)
	if e.BackupDownload != nil && e.VolumeRestoreVerify != nil {
		r.VolumeRestore = service.NewVolumeRestorePreparer(service.VolumeRestoreDeps{
			Store: store, Download: e.BackupDownload, Verify: e.VolumeRestoreVerify,
			Inspect: appNodes.InspectVolumeRestore, ReplacementNodes: appNodes, ScratchDir: e.DataDir,
		})
	}
	serving := service.NewServing(service.ServingDeps{Apps: store, Deployments: store, AppNodes: appNodes, BanStore: store, Log: log, RecoveryMode: e.RecoveryMode})
	if err := serving.LoadAppBans(ctx); err != nil {
		return nil, fmt.Errorf("open shared App IP bans: %w", err)
	}
	dns := service.NewDNSService(service.DNSDeps{Apps: store, Projects: store, Connections: store, Cloudflare: e.Cloudflare, AppNodes: appNodes, Serving: serving, Notifications: notifications, After: e.After, Stopping: ctx.Done(), Log: log, RecoveryMode: e.RecoveryMode})
	certificates := service.NewCertificateService(service.CertificateDeps{Apps: store, AppNodes: appNodes, Log: log, Now: e.Now, After: e.After, Stopping: ctx.Done(), NoHTTPS: e.NoHTTPS, Serving: serving, Projects: store, Notifications: notifications, Connections: store, Cloudflare: e.Cloudflare, DNS: dns, RecoveryMode: e.RecoveryMode})
	serving.Follow(certificates, dns)
	github := service.NewGitHubService(service.GitHubDeps{Connections: store, GitHub: e.GitHub, Hostname: e.Hostname, Trusted: certificates.DashboardServed, Now: e.Now})
	if e.CertificatesMade != nil {
		e.CertificatesMade(certificates)
	}
	backupVerification := service.NewInstallationBackupVerificationService(store, e.InstallationBackupVerifier, e.Version, e.Now)
	upgrades := service.NewUpgradeService(service.UpgradeDeps{Releases: e.Releases, Settings: store, Runner: e.UpgradeRunner, Notifications: notifications, Verification: backupVerification, Turns: turns, Version: e.Version, Now: e.Now, After: e.After, Log: log, DataDir: e.DataDir, RecoveryMode: e.RecoveryMode})
	// Listened on first: builds on the Build Node name images by the
	// address it got.
	var buildNodeRegistry net.Listener
	if e.BuildNodeRegistryRelay != "" {
		var err error
		if buildNodeRegistry, err = net.Listen("tcp", e.BuildNodeRegistryRelay); err != nil {
			return nil, fmt.Errorf("relay the Build Node's registry: %w", err)
		}
		r.BuildNodeRegistryRelay = buildNodeRegistry.Addr().String()
	}
	started := false
	defer func() {
		if !started && buildNodeRegistry != nil {
			buildNodeRegistry.Close()
		}
	}()
	imageCleanup := service.NewImageCleanupService(store, nodes, appNodes, e.LinkedImages, notifications, log, e.Now)
	adminTools := service.NewAdminToolService(service.AdminToolDeps{Databases: store, Projects: store, AppNodes: appNodes, Relays: e.AdminRelays, Log: log, Now: e.Now})
	if !e.RecoveryMode && e.AdminSocket != nil {
		if err := e.AdminSocket(adminTools); err != nil {
			return nil, fmt.Errorf("serve private admin endpoints: %w", err)
		}
	}
	notificationSender := notifications
	var recovery *service.RecoveryMode
	var recoveryBackup func(context.Context, string, domain.BackupKind) error
	if e.RecoveryMode {
		notificationSender = nil
		recoveryBackup = func(ctx context.Context, id string, kind domain.BackupKind) error {
			return recovery.CheckBackup(ctx, id, kind)
		}
	}
	databases := service.NewDatabaseService(service.DatabaseDeps{Databases: store, Apps: store, Runtime: runtime, AppNodes: appNodes, Private: private, AdminTools: adminTools, BackupDir: e.BackupDir, BackupDestinations: store, BackupUpload: e.BackupUpload, BackupDownload: e.BackupDownload, RecoveryBackup: recoveryBackup, Projects: store, Notifications: notificationSender, Nodes: nodes, Turns: turns, Log: log, Now: e.Now, After: e.After})
	if e.RecoveryMode {
		recovery = service.NewRecoveryMode(store, appNodes, serving, databases, point)
	}
	builders := nodes.Builders(e.Builders, e.BuildNodeBuilders, e.BuildNodeRegistry, r.BuildNodeRegistryRelay)
	backupKeys := service.NewInstallationBackupKeyService(store, store)
	deployer := service.NewDeployer(service.DeployerDeps{
		Recovery:              recovery,
		VolumeCaptures:        store,
		VolumeSets:            store,
		VolumeBackupKeys:      backupKeys,
		VolumeBackups:         store,
		VolumeBackupSchedules: store,
		Now:                   e.Now,
		BackupDestinations:    store,
		VolumeBackupUpload:    e.VolumeBackupUpload,
		SealVolumeBackup:      e.SealVolumeBackup,
		VolumeBackupWorker: func(run func(context.Context)) bool {
			return ctx.Err() == nil && r.spawn(func() { run(ctx) })
		},
		ExpectVolumeCaptureStop: usage.ExpectVolumeCaptureStop,
		Apps:                    store,
		Deployments:             store,
		RecordLocalImage:        imageCleanup.RecordStarted,
		RecoverGitImage:         nodes.GitImageRecovery(e.BuildNodeRegistry, r.BuildNodeRegistryRelay),
		Source:                  e.Source,
		GitHub:                  github,
		Builders:                builders,
		Runtime:                 runtime,
		AppNodes:                appNodes,
		Private:                 private,
		Nodes:                   nodes,
		Turns:                   turns,
		Serving:                 serving,
		Scheduler:               e.Queue,
		Projects:                store,
		Notifications:           notificationSender,
		DataDir:                 e.DataDir,
		Log:                     log,
		After:                   e.SettleAfter,
		BuildLimit:              e.BuildLimit,
	})
	admins := service.NewAdminService(service.AdminDeps{Credentials: store, Hasher: e.Hasher, Seeds: e.AdminSeeds, Now: e.Now, After: e.HashAfter})
	// Each time an added App Node's Node agent connects: it keeps its
	// Domains in memory only, so it is sent them, and its Certificates and
	// DNS records are taken up; and while it is connected, its Docker's events are heard
	// for Crashes, and its out-of-memory kills watched.
	nodes.OnConnect(func(linked context.Context, id string) {
		if recovery != nil {
			r.spawn(func() {
				if err := recovery.Refresh(linked, id); err != nil && linked.Err() == nil {
					log.Warn("review a reconnected Node in Recovery Mode", "node", id, "err", err)
				}
			})
			return
		}
		sshBans.Wake()
		deployer.Reached(ctx, id)
		certificates.Reached(ctx, id)
		r.spawn(func() { dns.Reached(ctx, id) }) // it waits on Cloudflare
		if n, err := nodes.Get(linked, id); err != nil || n.Role != domain.NodeRoleApp {
			return
		}
		_, d, err := appNodes.Docker(linked, id)
		if err != nil {
			log.Warn("watch an App Node's containers", "node", id, "err", err)
			return
		}
		eventsMu.Lock()
		events := appNodeEvents[id]
		eventsMu.Unlock()
		r.spawn(func() {
			watch, cancel := context.WithCancel(linked)
			defer cancel()
			defer context.AfterFunc(ctx, cancel)() // or once Pantalan stops
			var w sync.WaitGroup
			w.Go(func() { events.Run(watch, e.EventsBackoff) })
			w.Go(func() { deployer.WatchOutOfMemoryOn(watch, d.Runtime) })
			w.Go(func() { databases.WatchOutOfMemoryOn(watch, d.Runtime) })
			w.Go(func() { adminTools.RetireRemoteTools(watch, id, d.Runtime) })
			w.Wait()
		})
	})

	// Startup order (spec #35): re-queue, refresh upstreams and restore
	// routes first, before the queue runs, so re-queued deployments keep
	// their order and nothing new starts while interrupted ones are
	// cleaned up; that rebuilds where each App's Domains are served
	// (Serving), which they follow. Then the Domains' Certificates (requesting those
	// missing) and DNS records, the Databases and session pruning; last the workers.
	dashboardDomain := service.NewDashboardDomainService(store, store, certificates, e.Router)
	nodeSetup := service.NewNodeSetupService(ctx, service.NodeSetupDeps{Nodes: nodes, Repo: store, SSH: e.SSH, Binary: e.Binary, PrepareNode: e.PrepareNode, DashboardKey: e.DashboardKey, TestBuild: e.BuildNodeBuilders[domain.BuildDockerfile], DataDir: e.DataDir, Notifications: notifications, Log: log, After: e.After})
	if err := databases.RecoverRestoreFences(ctx); err != nil {
		return nil, fmt.Errorf("startup recovery of Database restores: %w", err)
	}
	if recovery != nil {
		if err := recovery.Refresh(ctx, domain.FirstNodeID); err != nil {
			return nil, fmt.Errorf("open Recovery Mode: %w", err)
		}
	} else {
		if err := store.NameFirstNode(ctx, e.Hostname); err != nil {
			return nil, fmt.Errorf("name the Node Pantalan is installed on: %w", err)
		}
		if err := deployer.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery: %w", err)
		}
		if err := certificates.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of certificates: %w", err)
		}
		if err := dns.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of DNS records: %w", err)
		}
		if err := dashboardDomain.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of the Dashboard Domain: %w", err)
		}
		if err := databases.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of databases: %w", err)
		}
		if err := installationBackups.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of Installation Backups: %w", err)
		}
		pruneSessions(ctx, log, admins)
		if err := nodeSetup.Recover(ctx); err != nil {
			return nil, fmt.Errorf("startup recovery of Node setups: %w", err)
		}
	}

	upgrades.ReadAutomaticUpgrade(ctx)

	var buildNodeDocker net.Listener
	if e.BuildNodeSocket != "" {
		var err error
		if buildNodeDocker, err = listenOwnerOnly(e.BuildNodeSocket); err != nil {
			return nil, fmt.Errorf("serve the Build Node's Docker: %w", err)
		}
	}

	r.Deployer, r.Certificates, r.Notifications, r.Admins, r.Nodes = deployer, certificates, notifications, admins, nodes
	r.Apps = service.NewAppService(store, store, nodes, deployer, serving, certificates, dns, func(ctx context.Context, node string) (int, int64, error) {
		_, d, err := appNodes.Docker(ctx, node)
		if err != nil {
			return 0, 0, err
		}
		return d.Runtime.NodeTotals(ctx)
	})
	if recovery == nil {
		r.spawn(func() { sshBans.Run(ctx, log) })
		r.spawn(func() { serving.RunAppBans(ctx) })
	}
	catalog := service.NewCatalogService(store, e.CatalogReleases)
	templateSetups := service.NewTemplateSetupService(store, catalog, r.Apps, databases, deployer, log)
	deps := httpapi.Deps{
		Recovery:               recovery,
		Apps:                   r.Apps,
		Projects:               service.NewProjectService(store, store, store, appNodes, adminTools),
		Nodes:                  r.Nodes,
		ImageCleanup:           imageCleanup,
		Security:               service.NewNodeSecurity(nodes, e.Firewall, e.SSHStatus, e.SSHProtection),
		SSHBans:                sshBans,
		NodeSetup:              nodeSetup,
		NodeAgents:             e.NodeAgents(nodes, private, ctx.Done()),
		DashboardPort:          e.DashboardPort,
		Databases:              databases,
		InstallationBackupKeys: backupKeys,
		BackupVerification:     backupVerification,
		InstallationBackups:    installationBackups,
		VolumeRestore:          r.VolumeRestore,
		Deployer:               deployer,
		AppNodes:               appNodes,
		Serving:                serving,
		AppLogs:                service.NewAppLogs(service.AppLogDeps{Apps: store, Deployments: store, AppNodes: appNodes}),
		GitHub:                 github,
		Cloudflare:             service.NewCloudflareService(store, store, e.Cloudflare, dns),
		Notifications:          notifications,
		Usage:                  usage,
		Sessions:               admins,
		Hostname:               e.Hostname,
		Host:                   e.Sampler,
		PublicIP:               e.PublicIP,
		Docker:                 e.Docker,
		Events:                 e.Events,
		Now:                    e.Now,
		After:                  e.After,
		Stopping:               ctx.Done(),
		AdminToken:             e.AdminToken,
		WebhookSecret:          e.WebhookSecret,
		Dashboard:              dashboard.New(dashboard.Deps{Sessions: admins, Files: e.Files, Log: log}),
		AdminTools:             adminTools,
		AdminToolsPort:         e.AdminToolsPort,
		Upgrades:               upgrades,
		Catalog:                catalog,
		TemplateSetups:         templateSetups,
		DashboardDomain:        dashboardDomain,
		Log:                    log,
	}
	r.handler, r.adminTools = httpapi.NewHandler(deps), httpapi.NewAdminToolsHandler(deps)
	if buildNodeDocker != nil {
		r.workers.Go(func() { nodes.ServeBuildNodeDocker(ctx, buildNodeDocker, log) })
	}
	if buildNodeRegistry != nil {
		r.workers.Go(func() { nodes.ServeBuildNodeRegistry(ctx, buildNodeRegistry, e.BuildNodeRegistry, log) })
	}
	started = true
	if e.AdminTokenJournal != nil {
		r.spawn(func() { importAdminTokenRotations(ctx, log, store, e.AdminTokenJournal) })
	}
	r.spawn(func() { notifications.WatchAdminNotifications(ctx) })
	if webhook != nil && recovery == nil {
		r.spawn(func() { notifications.DeliverAdminNotifications(ctx) })
	}
	if recovery != nil {
		r.adminTools = http.NotFoundHandler()
		r.spawn(func() { e.Sampler.Run(ctx, e.SampleTicks) })
		r.spawn(func() { databases.RunSchedule(ctx, e.BackupTicks) })
		r.spawn(func() { upgrades.RunChecks(ctx, e.ReleaseTicks, e.UpgradePollTicks) })
		r.spawn(func() { e.Queue.Run(ctx, e.Workers, deployer.Run, log) })
		return r, nil
	}

	nodeWatch := service.NodeWatchDeps{Node: e.NodeStatus, Nodes: nodes, Notifications: notifications, Log: log, Now: e.Now}
	for _, run := range []func(){
		func() { daily(ctx, e.DailyTicks, log, certificates, admins, imageCleanup) },
		func() { nodes.RunRefreshes(ctx, e.RefreshTicks, e.Now, log) },
		func() { upgrades.RunChecks(ctx, e.ReleaseTicks, e.UpgradePollTicks) },
		func() { databases.RunSchedule(ctx, e.BackupTicks) },
		func() { installationBackups.RunSchedule(ctx, e.InstallationBackupTicks) },
		func() { deployer.RunVolumeBackupSchedules(ctx, e.VolumeBackupTicks) },
		func() { adminTools.RunIdleStop(ctx, e.IdleTicks) },
		func() { databases.WatchOutOfMemory(ctx) },
		func() { deployer.WatchOutOfMemory(ctx) },
		func() { deployer.RunMoveRetirements(ctx) },
		func() { serving.RunRouteRetries(ctx) },
		func() { service.WatchNodeStatus(ctx, nodeWatch, e.NodeTicks) },
		func() { usage.Run(ctx, e.UsageTicks) },
		func() { e.Sampler.Run(ctx, e.SampleTicks) },
		func() { e.Events.Run(ctx, e.EventsBackoff) },
		func() { e.Queue.Run(ctx, e.Workers, deployer.Run, log) },
		func() { templateSetups.Run(ctx) },
		func() { <-ctx.Done(); nodeSetup.Wait() },
	} {
		r.workers.Go(run)
	}
	if private != nil {
		r.workers.Go(func() { private.Run(ctx) })
	}
	return r, nil
}

// listenOwnerOnly listens on the unix socket at path, in a directory only
// Pantalan's user can open: whoever opens the socket has the Build Node's
// Docker, which is root on it.
func listenOwnerOnly(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Left behind on close: the next start removes it, and so never loses
	// its own socket to the one before it stopping late.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	return ln, os.Chmod(path, 0o600)
}

// daily runs the daily maintenance on each tick until ctx ends.
func daily(ctx context.Context, ticks <-chan time.Time, log *slog.Logger, certificates *service.CertificateService, admins *service.AdminService, imageCleanup *service.ImageCleanupService) {
	for {
		select {
		case _, ok := <-ticks:
			if !ok {
				return
			}
			var work sync.WaitGroup
			work.Go(func() { imageCleanup.Run(ctx) })
			certificates.CheckExpiry(ctx)
			pruneSessions(ctx, log, admins)
			work.Wait()
		case <-ctx.Done():
			return
		}
	}
}

func importAdminTokenRotations(ctx context.Context, log *slog.Logger, store service.AdminTokenRotationStore, journal service.AdminTokenRotationJournal) {
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	for ctx.Err() == nil {
		events, ack, err := journal.Pending()
		if err == nil && len(events) != 0 {
			err = store.ImportAdminTokenRotations(ctx, events)
		}
		if err == nil && ack != nil {
			err = ack()
		}
		if err != nil && ctx.Err() == nil {
			log.Error("import Admin Token rotation notifications", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
	}
}

// pruneSessions deletes expired Dashboard sessions. A failure is logged
// and left for the next run: an expired session is refused either way.
func pruneSessions(ctx context.Context, log *slog.Logger, admins *service.AdminService) {
	n, err := admins.PruneSessions(ctx)
	if err != nil {
		log.Error("pruning expired sessions failed", "err", err)
		return
	}
	log.Info("pruned expired sessions", "deleted", n)
}
