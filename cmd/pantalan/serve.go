package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pantalan/pantalan/deploy"
	"github.com/pantalan/pantalan/internal/adminmfa"
	"github.com/pantalan/pantalan/internal/backupstorage"
	"github.com/pantalan/pantalan/internal/build"
	"github.com/pantalan/pantalan/internal/cloudflare"
	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/github"
	"github.com/pantalan/pantalan/internal/health"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/letsencrypt"
	"github.com/pantalan/pantalan/internal/localrecovery"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/pantalan"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/publicip"
	"github.com/pantalan/pantalan/internal/queue"
	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/source"
	"github.com/pantalan/pantalan/internal/sshclient"
	"github.com/pantalan/pantalan/internal/sshprotection"
	"github.com/pantalan/pantalan/internal/sshstatus"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"github.com/pantalan/pantalan/internal/upgrader"
	"github.com/pantalan/pantalan/internal/webhook"
	"github.com/pantalan/pantalan/web"
)

// serveCmd runs the service until ctx is cancelled. Logs go to stdout, which
// systemd captures into the journal.
func serveCmd(ctx context.Context, inv invocation) int {
	output := slog.NewTextHandler(inv.stdio.Out, nil)
	cfg, err := config.Load(inv.getenv)
	if err != nil {
		slog.New(output).Error("pantalan exited", "err", err)
		return 1
	}
	store, err := openNormalStore(ctx, cfg.DataDir)
	if err != nil {
		slog.New(output).Error("pantalan exited", "err", err)
		return 1
	}
	defer store.Close()

	logs, flush := startSentry(inv.getenv, output)
	defer flush()
	log := slog.New(logs)
	bin := buildInfo()
	log.Info("starting", "version", bin.Version, "revision", bin.Revision, "go", bin.GoVersion)
	if err := serve(ctx, log, cfg, store, inv.getenv, inv.world, bin, false, ""); err != nil {
		log.Error("pantalan exited", "err", err)
		return 1
	}
	return 0
}

// certificatesLater is the CertificateService before it is made: it
// needs the authorities, which need it, as does the proxy. Start sets it
// before anything asks.
type certificatesLater struct{ *service.CertificateService }

// hasCertificate is the proxy's question: is host served over HTTPS?
func (l *certificatesLater) hasCertificate(host string) bool {
	_, ok := l.Lookup(host)
	return ok
}

func serve(ctx context.Context, log *slog.Logger, cfg config.Config, store *sqlite.Store, getenv func(string) string, world World, bin binary, recovering bool, recoveryNotify string) error {
	adminToken, err := liveAdminToken(ctx, cfg.AdminToken, getenv, world)
	if err != nil {
		return err
	}
	var upgradeWorkGate func() (func(), error)
	_, installedSettings := os.Stat(envFile)
	if cfg.DataDir == localrecovery.DataDir || installedSettings == nil && getenv("INVOCATION_ID") != "" {
		upgradeWorkGate = installationstate.TryUpgradeWork
	}
	// HTTPS is optional: without it Apps are served over plain HTTP, and
	// no Domain can get a Certificate, so it is bound before they start.
	httpsListener, noHTTPS := net.Listen("tcp", cfg.ProxyTLSAddr)
	if noHTTPS != nil {
		log.Error("not serving apps over HTTPS: can't listen", "addr", cfg.ProxyTLSAddr, "err", noHTTPS)
	} else {
		defer httpsListener.Close() // in case serve returns before serving it
	}
	// The admin tools' port is part of the Dashboard's answers, so it is
	// bound before them. Everything but the admin tools works without it.
	adminToolsListener, err := net.Listen("tcp", cfg.AdminToolsAddr)
	var adminToolsPort string
	if err != nil {
		log.Error("not serving the admin tools: can't listen", "addr", cfg.AdminToolsAddr, "err", err)
	} else {
		defer adminToolsListener.Close() // in case serve returns before serving it
		_, adminToolsPort, _ = net.SplitHostPort(adminToolsListener.Addr().String())
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("hostname: %w", err)
	}

	// Wiring: this is the only place that knows which adapter backs which port.
	certificates := &certificatesLater{}
	router := proxy.New(log, certificates.hasCertificate)
	router.PersistAppBans(filepath.Join(cfg.DataDir, "app-bans"))
	authorities := letsencrypt.New(cfg.DataDir, certificates)
	runtime := docker.New()
	dockerAPI := nodeinfo.NewDocker(world.DockerSocket, world.Statfs, world.now)
	sampler := nodeinfo.NewSampler(nodeinfo.Host{ProcRoot: world.ProcRoot, CgroupRoot: world.CgroupRoot, Statfs: world.Statfs}, log, world.now)
	// The daily maintenance: serve renews the Dashboard's certificate,
	// then hands the tick on to the rest.
	daily, maintenance := world.MaintenanceTicks, make(chan time.Time)
	if daily == nil {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		daily = ticker.C
	}
	// The daily Backups and the admin tools' idle stop (after 30 minutes)
	// are checked once a minute; the Node's status as often as the host is
	// sampled, with Docker read once a minute.
	backupTicks, idleTicks, nodeTicks := time.NewTicker(time.Minute), time.NewTicker(time.Minute), time.NewTicker(nodeinfo.SampleInterval)
	defer backupTicks.Stop()
	installationBackupTicks := time.NewTicker(time.Minute)
	defer installationBackupTicks.Stop()
	volumeBackupTicks := time.NewTicker(time.Minute)
	defer volumeBackupTicks.Stop()
	defer idleTicks.Stop()
	defer nodeTicks.Stop()
	// The Node refresh of added Nodes may wait for builds, so it has a
	// daily ticker of its own rather than hold the maintenance up.
	refreshes := time.NewTicker(24 * time.Hour)
	defer refreshes.Stop()
	releaseInterval := 24 * time.Hour

	_, dashboardPort, err := net.SplitHostPort(cfg.DashboardAddr)
	if err != nil {
		return fmt.Errorf("PANTALAN_DASHBOARD_ADDR: %w", err)
	}
	var adminTokenJournal service.AdminTokenRotationJournal
	if world.installedEnv != "" && getenv("INVOCATION_ID") != "" {
		adminTokenJournal = &config.AdminTokenJournal{Path: world.installedEnv, DataDir: cfg.DataDir}
	}
	// The first scheduled Installation Backup can run as soon as Start returns.
	var certs *dashtls.Manager
	var generated bool
	if recovering {
		certs, err = dashtls.OpenRestored(cfg.DataDir)
	} else {
		certs, generated, err = dashtls.Open(ctx, cfg.DataDir, time.Now())
	}
	if err != nil {
		return err
	}

	releases := github.New()
	// Test-only: the GitHub API the latest Release is asked from. The
	// installer harness points it at its fake release.
	if api := getenv("PANTALAN_RELEASES_API_URL"); api != "" {
		releases.API = api
		// Exact-asset qualification drives the daily scheduler without
		// waiting a day; the production release endpoint uses 24 hours.
		if interval, err := time.ParseDuration(getenv("PANTALAN_RELEASE_CHECK_TEST_INTERVAL")); err == nil && interval > 0 {
			releaseInterval = interval
		}
	}
	releaseChecks := time.NewTicker(releaseInterval)
	defer releaseChecks.Stop()
	upgradePoll := time.NewTicker(10 * time.Second)
	defer upgradePoll.Stop()

	buildNode := &build.BuildNode{Socket: filepath.Join(cfg.DataDir, "build-node", "docker.sock")}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	relayDir := filepath.Join(cfg.DataDir, "private-relay", "socket")
	mariaDBRelayDir := filepath.Join(cfg.DataDir, "mariadb-relay", "socket")
	// An added App Node's Docker, which Pantalan serves on socket.
	appNodeDocker := func(_, socket string) pantalan.AppNodeDocker {
		api := nodeinfo.NewDocker(socket, world.Statfs, world.now)
		rt := docker.On(socket)
		return pantalan.AppNodeDocker{
			Runtime: rt, Containers: api, Usage: nodeinfo.UsageReader{Docker: api}, Events: nodeinfo.NewEventStream(api, log),
			RecoveryInventory: rt.RecoveryInventory,
			RestoreContainer:  rt.VolumeRestoreContainer,
			PrivateRelays: func(ctx context.Context, project string, desired []service.PrivateRelay) error {
				return rt.PrivateRelays(ctx, "/usr/local/bin/pantalan", nodelink.RelaySocketDir, project, desired)
			},
		}
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	volumeSets := docker.LocalVolumeSets(runtime)
	running, err := pantalan.Start(ctx, pantalan.Edges{
		Store: store, RecoveryMode: recovering, RecoveryInventory: runtime.RecoveryInventory,
		VolumeCapture: docker.LocalVolumeCapturer(runtime, cfg.DataDir),
		AdminSeeds:    adminmfa.Key{Dir: cfg.DataDir},
		VolumeSets:    volumeSets,
		Source:        source.Git{},
		Builders: map[domain.BuildType]service.Builder{
			domain.BuildDockerfile: build.Dockerfile{},
			domain.BuildRailpack:   build.Railpack{},
		},
		PinnedContainers: buildNode,
		BuildNodeBuilders: map[domain.BuildType]service.Builder{
			domain.BuildDockerfile: build.Dockerfile{On: buildNode},
			domain.BuildRailpack:   build.Railpack{On: buildNode},
		},
		BuildNodeSocket: buildNode.Socket,
		// The same address on both Nodes, so an image's name in the
		// registry is the same on both.
		BuildNodeRegistry:      build.Registry,
		BuildNodeRegistryRelay: world.BuildNodeRegistry,
		Runtime:                runtime,
		AppNodeDocker:          appNodeDocker,
		AppNodeSockets:         filepath.Join(cfg.DataDir, "app-nodes"),
		ProjectStream:          nodeinfo.DialProject(dockerAPI),
		PrivateRelays: func(ctx context.Context, project string, desired []service.PrivateRelay) error {
			return runtime.PrivateRelays(ctx, exe, relayDir, project, desired)
		},
		PrivateSocket: func(private *service.PrivateApps) error {
			return nodelink.ServePrivateSocket(ctx, relayDir, func(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error) {
				return private.Dial(ctx, domain.FirstNodeID, project, endpoint, port)
			})
		},
		AdminRelays: func(ctx context.Context, engine domain.Engine, project string, desired []service.PrivateRelay) error {
			return runtime.AdminRelays(ctx, exe, mariaDBRelayDir, engine, project, desired)
		},
		AdminSocket: func(tools *service.AdminToolService) error {
			return nodelink.ServePrivateSocket(ctx, mariaDBRelayDir, tools.DialDatabase)
		},
		Health:          health.NewHTTP(runtime.CheckStartup),
		Router:          router,
		Certificates:    authorities,
		GitHub:          github.New(),
		Releases:        releases,
		CatalogReleases: github.NewCatalogReleases(filepath.Join(cfg.DataDir, "catalog-trust")),
		Cloudflare:      cloudflare.New(),
		UpgradeRunner:   upgrader.Files{Dir: cfg.DataDir, PathUnit: "/etc/systemd/system/pantalan-upgrade.path"},
		UpgradeWorkGate: upgradeWorkGate,
		Firewall:        firewall.Helper{Socket: firewall.Socket},
		SSHStatus:       sshstatus.Helper{Socket: sshstatus.Socket},
		SSHProtection:   sshprotection.Helper{Socket: sshprotection.Socket},
		Webhook:         webhook.Sender{Client: &http.Client{Timeout: 10 * time.Second}},
		Hasher:          password.Hasher{},
		Containers:      dockerAPI,
		Docker:          dockerAPI,
		LocalImages:     docker.LocalImages(world.DockerSocket),
		LinkedImages:    docker.OpenLinkedImageDocker,
		PublicIP:        publicip.New(publicip.Deps{Override: cfg.PublicIP, InterfaceAddrs: net.InterfaceAddrs, WhatsMyIPURL: world.WhatsMyIPURL, Now: world.now}),
		NodeStatus:      &nodeinfo.StatusReader{Host: sampler, Docker: dockerAPI, Now: world.now},
		Usage:           nodeinfo.UsageReader{Docker: dockerAPI, Host: sampler},
		Queue:           queue.New(100),
		Workers:         cfg.Workers,
		Sampler:         sampler,
		Events:          nodeinfo.NewEventStream(dockerAPI, log),
		SSH:             sshclient.Client{},
		Version:         bin.Version,
		Binary:          openOwnBinary,
		PrepareNode:     deploy.PrepareNode,
		NodeAgents: func(nodes *service.NodeService, private *service.PrivateApps, stopping <-chan struct{}) http.Handler {
			return nodelink.Endpoint{Nodes: nodes, Stopping: stopping, Log: log, Private: private.Dial}
		},
		DashboardKey:           func() string { return dashtls.KeyPin(certs.Current().Leaf()) },
		DashboardPort:          dashboardPort,
		CertificatesMade:       func(c *service.CertificateService) { certificates.CertificateService = c },
		Log:                    log,
		Now:                    world.now,
		DataDir:                cfg.DataDir,
		BackupDir:              filepath.Join(cfg.DataDir, "backups"),
		BackupUpload:           backupstorage.Upload,
		VolumeBackupUpload:     backupstorage.UploadVersion,
		SealVolumeBackup:       sealVolumeBackup,
		BackupDownload:         backupstorage.Download,
		VolumeRestoreVerify:    verifyVolumeRestore,
		VolumeRestoreContainer: runtime.VolumeRestoreContainer,
		VolumeRestoreSpace: func(ctx context.Context) (service.VolumeRestoreSpace, error) {
			return docker.LocalVolumeSetSpace(ctx, volumeSets)
		},
		InstallationBackupCapture: installationbackup.Capture{
			DataDir: cfg.DataDir, Release: bin.Version, State: installationBackupState(),
			Settings: func() (map[string]string, error) {
				token := adminToken()
				if token == "" {
					return nil, errors.New("cannot read the current Admin Token for the Installation Backup")
				}
				settings := config.InstallationSettings(getenv)
				settings["PANTALAN_ADMIN_TOKEN"] = token
				return settings, nil
			},
		},
		InstallationBackupVerifier: installationBackupState(),
		InstallationBackupTicks:    installationBackupTicks.C,
		VolumeBackupTicks:          volumeBackupTicks.C,
		Files:                      web.Dist(),
		Hostname:                   hostname,
		AdminToken:                 adminToken,
		AdminTokenJournal:          adminTokenJournal,
		WebhookSecret:              cfg.WebhookSecret,
		AdminToolsPort:             adminToolsPort,
		NoHTTPS:                    noHTTPS,
		DailyTicks:                 maintenance,
		BackupTicks:                backupTicks.C,
		IdleTicks:                  idleTicks.C,
		NodeTicks:                  nodeTicks.C,
		RefreshTicks:               refreshes.C,
		ReleaseTicks:               releaseChecks.C,
		UpgradePollTicks:           upgradePoll.C,
		UsageTicks:                 minuteTicks(ctx),
		SampleTicks:                world.SampleTicks,
		EventsBackoff:              world.EventsBackoff,
	})
	if err != nil {
		return err
	}
	// Waited for on the way out, before the store closes: they use it.
	var renewals sync.WaitGroup
	defer func() {
		stop()
		renewals.Wait()
		running.Wait()
	}()

	if !recovering {
		renewCertificate(ctx, log, certs, running.Notifications)
		renewals.Go(func() {
			for {
				select {
				case t := <-daily:
					renewCertificate(ctx, log, certs, running.Notifications)
					select {
					case maintenance <- t:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		})
	}
	cert := certs.Current()
	log.Info("tls certificate", "fingerprint", cert.Fingerprint(), "expires", cert.Leaf().NotAfter, "generated", generated)

	// One each: serving HTTP/2 writes to it.
	dashboardTLS := func() *tls.Config {
		return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.GetCertificate}
	}
	// The admin tools are on the Dashboard's host: the Dashboard Domain's
	// Certificate for it, once served, and the Dashboard certificate for
	// any other.
	adminToolsTLS := dashboardTLS()
	adminToolsTLS.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if certificates.DashboardServed(hello.ServerName) {
			return authorities.GetCertificate(hello)
		}
		return certs.GetCertificate(hello)
	}
	dashboard := instrument(running.Handler())
	router.Dashboard = dashboard // on the Dashboard Domain
	serveDashboardTLS := func(srv *http.Server, ln net.Listener) error {
		return srv.ServeTLS(dashtls.RedirectPlainHTTP(ln), "", "")
	}

	servers := []struct {
		name  string
		addr  string
		srv   *http.Server
		serve func(*http.Server, net.Listener) error
	}{
		{"dashboard", cfg.DashboardAddr, httpServer(dashboard, dashboardTLS()), serveDashboardTLS},
		{"admin-tools", cfg.AdminToolsAddr, httpServer(instrument(running.AdminToolsHandler()), adminToolsTLS), serveDashboardTLS},
		{"proxy", cfg.ProxyAddr, httpServer(router, nil), (*http.Server).Serve},
		{"proxy-https", cfg.ProxyTLSAddr, httpServer(router,
			&tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: authorities.GetCertificate, NextProtos: letsencrypt.NextProtos},
		), func(srv *http.Server, ln net.Listener) error { return srv.ServeTLS(ln, "", "") }},
	}
	listeners := make([]net.Listener, len(servers))
	for i, s := range servers {
		if s.name == "proxy-https" {
			listeners[i] = httpsListener // nil without HTTPS
			continue
		}
		if s.name == "admin-tools" {
			listeners[i] = adminToolsListener // nil without the admin tools
			continue
		}
		ln, err := net.Listen("tcp", s.addr)
		if err != nil {
			for _, open := range listeners[:i] {
				if open != nil {
					open.Close()
				}
			}
			return err
		}
		listeners[i] = ln
	}
	renewals.Go(func() { router.RunCloudflareRefresh(ctx, world.CloudflareRangesURL) })
	serveErr := make(chan error, len(servers))
	for i, s := range servers {
		ln := listeners[i]
		if ln == nil {
			continue
		}
		log.Info("listening", "server", s.name, "addr", ln.Addr().String())
		go func() {
			if err := s.serve(s.srv, ln); !errors.Is(err, http.ErrServerClosed) {
				serveErr <- err
			}
		}()
	}

	if recoveryNotify != "" {
		if err := notifyRecoveryReady(recoveryNotify, recovering); err != nil {
			for _, ln := range listeners {
				if ln != nil {
					ln.Close()
				}
			}
			return err
		}
	}
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err = <-serveErr:
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		if shutErr := s.srv.Shutdown(shutdownCtx); shutErr != nil {
			err = errors.Join(err, shutErr)
		}
	}
	return err
}

// idleTimeout closes a keep-alive connection waiting for its next request.
var idleTimeout = 2 * time.Minute

// httpServer is every server Pantalan listens with. No ReadTimeout or
// WriteTimeout: a long upload, download, stream or WebSocket isn't idle
// and must not be cut.
func httpServer(h http.Handler, tlsConfig *tls.Config) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: idleTimeout, TLSConfig: tlsConfig}
}

// openOwnBinary opens the running pantalan binary, which Node setup
// copies to the Node as its Node agent and a Node agent of another
// version is sent. /proc/self/exe is the running one even once an
// upgrade has replaced the file: a Node agent sent it runs Pantalan's
// version.
func openOwnBinary() (io.ReadCloser, error) {
	return os.Open("/proc/self/exe")
}

// minuteTicks sends each whole minute as it comes, until ctx ends: the
// Usage collector's points are aligned to the minute.
func minuteTicks(ctx context.Context) <-chan time.Time {
	ticks := make(chan time.Time)
	go func() {
		for {
			next := time.Now().Truncate(time.Minute).Add(time.Minute)
			select {
			case <-time.After(time.Until(next)):
			case <-ctx.Done():
				return
			}
			select {
			case ticks <- next:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ticks
}
