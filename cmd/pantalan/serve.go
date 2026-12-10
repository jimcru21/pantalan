package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/build"
	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/dashboard"
	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/github"
	"github.com/pantalan/pantalan/internal/health"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/letsencrypt"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/publicip"
	"github.com/pantalan/pantalan/internal/queue"
	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/source"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"github.com/pantalan/pantalan/internal/webhook"
	"github.com/pantalan/pantalan/web"
)

// serveCmd runs the service until ctx is cancelled. Logs go to stdout, which
// systemd captures into the journal.
func serveCmd(ctx context.Context, inv invocation) int {
	log := slog.New(slog.NewTextHandler(inv.stdio.Out, nil))
	bin := buildInfo()
	log.Info("starting", "version", bin.Version, "revision", bin.Revision, "go", bin.GoVersion)
	if err := serve(ctx, log, inv.getenv, inv.world, bin); err != nil {
		log.Error("pantalan exited", "err", err)
		return 1
	}
	return 0
}

// certificatesLater is the CertificateService before it is made: it
// needs the authorities, which need it, as does the proxy. Set it before
// anything asks.
type certificatesLater struct{ *service.CertificateService }

// hasCertificate is the proxy's question: is host served over HTTPS?
func (l *certificatesLater) hasCertificate(host string) bool {
	_, ok := l.Lookup(host)
	return ok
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

func serve(ctx context.Context, log *slog.Logger, getenv func(string) string, world World, bin binary) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}

	store, err := sqlite.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer store.Close()

	// HTTPS is optional: without it Apps are served over plain HTTP, and
	// no Domain can get a Certificate, so it is bound before they start.
	httpsListener, noHTTPS := net.Listen("tcp", cfg.ProxyTLSAddr)
	if noHTTPS != nil {
		log.Error("not serving apps over HTTPS: can't listen", "addr", cfg.ProxyTLSAddr, "err", noHTTPS)
	} else {
		defer httpsListener.Close() // in case serve returns before serving it
	}

	// Wiring: this is the only place that knows which adapter backs which port.
	certificates := &certificatesLater{}
	router := proxy.New(log, certificates.hasCertificate)
	jobs := queue.New(100)
	runtime := docker.New()
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("hostname: %w", err)
	}
	githubService := service.NewGitHubService(service.GitHubDeps{
		Connections: store,
		GitHub:      github.New(),
		Hostname:    hostname,
		Now:         world.now,
	})
	authorities := letsencrypt.New(filepath.Join(cfg.DataDir, "certs"), certificates)
	notifications := service.NewNotificationService(service.NotificationDeps{
		Repo:    store,
		Now:     world.now,
		Webhook: webhook.Sender{Client: &http.Client{Timeout: 10 * time.Second}},
		Log:     log,
	})
	domainCerts := service.NewCertificateService(service.CertificateDeps{Apps: store, Certificates: authorities, Log: log, Now: world.now, NoHTTPS: noHTTPS, Projects: store, Notifications: notifications})
	certificates.CertificateService = domainCerts
	deployer := service.NewDeployer(service.DeployerDeps{
		Apps:        store,
		Deployments: store,
		Source:      source.Git{},
		GitHub:      githubService,
		Builders: map[domain.BuildType]service.Builder{
			domain.BuildDockerfile: build.Dockerfile{},
			domain.BuildRailpack:   build.Railpack{},
		},
		Runtime:       runtime,
		Health:        health.NewHTTP(),
		Router:        router,
		Certificates:  domainCerts,
		Scheduler:     jobs,
		Projects:      store,
		Notifications: notifications,
		DataDir:       cfg.DataDir,
		Log:           log,
	})
	// Startup order (spec #35): re-queue, refresh upstreams and restore
	// routes first, before the queue runs, so re-queued deployments keep
	// their order and nothing new starts while interrupted ones are
	// cleaned up. Then the Domains' Certificates (requesting those
	// missing), the Dashboard's certificate, session pruning and the daily
	// maintenance tick; last the sampler, the queue and the listeners.
	if err := deployer.Recover(ctx); err != nil {
		return fmt.Errorf("startup recovery: %w", err)
	}
	if err := domainCerts.Recover(ctx); err != nil {
		return fmt.Errorf("startup recovery of certificates: %w", err)
	}
	dockerAPI := nodeinfo.NewDocker(world.DockerSocket, world.Statfs, world.now)
	adminTools := service.NewAdminToolService(service.AdminToolDeps{Databases: store, Runtime: runtime, Log: log, Now: world.now})
	databases := service.NewDatabaseService(service.DatabaseDeps{Databases: store, Apps: store, Runtime: runtime, Containers: dockerAPI, AdminTools: adminTools, BackupDir: filepath.Join(cfg.DataDir, "backups"), Projects: store, Notifications: notifications, Log: log, Now: world.now})
	if err := databases.Recover(ctx); err != nil {
		return fmt.Errorf("startup recovery of databases: %w", err)
	}

	certs, generated, err := dashtls.Open(tlsDir(cfg.DataDir), time.Now())
	if err != nil {
		return err
	}
	renewCertificate(ctx, log, certs, notifications)
	cert := certs.Current()
	log.Info("tls certificate", "fingerprint", cert.Fingerprint(), "expires", cert.Leaf().NotAfter, "generated", generated)

	admins := service.NewAdminService(service.AdminDeps{
		Credentials: store,
		Hasher:      password.Hasher{},
		Now:         world.now,
	})
	pruneSessions(ctx, log, admins)

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	daily := world.MaintenanceTicks
	if daily == nil {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		daily = ticker.C
	}
	go func() {
		for {
			select {
			case <-daily:
				renewCertificate(ctx, log, certs, notifications)
				domainCerts.CheckExpiry(ctx)
				pruneSessions(ctx, log, admins)
			case <-ctx.Done():
				return
			}
		}
	}()

	// The daily Backups: checked at once, then once a minute.
	backupTicks := time.NewTicker(time.Minute)
	defer backupTicks.Stop()
	// Waited for on the way out, like the sampler: they use the store.
	var workers sync.WaitGroup
	workers.Go(func() { databases.RunSchedule(ctx, backupTicks.C) })
	// Admin tools idle for 30 minutes are stopped: checked once a minute.
	idleTicks := time.NewTicker(time.Minute)
	defer idleTicks.Stop()
	workers.Go(func() { adminTools.RunIdleStop(ctx, idleTicks.C) })
	workers.Go(func() { databases.WatchOutOfMemory(ctx) })
	workers.Go(func() { deployer.WatchOutOfMemory(ctx) })

	sampler := nodeinfo.NewSampler(nodeinfo.Host{ProcRoot: world.ProcRoot, Statfs: world.Statfs}, log)
	samplerDone := make(chan struct{})
	go func() {
		sampler.Run(ctx, world.SampleTicks)
		close(samplerDone)
	}()
	events := nodeinfo.NewEventStream(dockerAPI, log)
	eventsDone := make(chan struct{})
	go func() {
		events.Run(ctx, world.EventsBackoff)
		close(eventsDone)
	}()
	defer func() {
		stop()
		<-samplerDone
		<-eventsDone
		workers.Wait()
	}()

	apps := service.NewAppService(store, store, deployer, domainCerts, runtime.NodeTotals)
	dash := dashboard.New(dashboard.Deps{
		Sessions: admins,
		Files:    web.Dist(),
		Log:      log,
	})
	publicIP := publicip.New(publicip.Deps{
		Override:       cfg.PublicIP,
		InterfaceAddrs: net.InterfaceAddrs,
		WhatsMyIPURL:   world.WhatsMyIPURL,
		Now:            world.now,
	})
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
	deps := httpapi.Deps{
		Apps:           apps,
		Projects:       service.NewProjectService(store, store, store, runtime),
		Databases:      databases,
		Deployer:       deployer,
		AppLogs:        service.NewAppLogs(service.AppLogDeps{Apps: store, Deployments: store, Containers: dockerAPI}),
		GitHub:         githubService,
		Notifications:  notifications,
		Sessions:       admins,
		Hostname:       hostname,
		Host:           sampler,
		PublicIP:       publicIP,
		Docker:         dockerAPI,
		Events:         events,
		Now:            world.now,
		Stopping:       ctx.Done(),
		AdminToken:     cfg.AdminToken,
		WebhookSecret:  cfg.WebhookSecret,
		Dashboard:      dash,
		AdminTools:     adminTools,
		AdminToolsPort: adminToolsPort,
		Log:            log,
	}
	api := httpapi.NewHandler(deps)
	// The Node's status is checked as often as the host is sampled, with
	// Docker read once a minute.
	nodeTicks := time.NewTicker(nodeinfo.SampleInterval)
	defer nodeTicks.Stop()
	nodeWatch := service.NodeWatchDeps{Node: &nodeinfo.StatusReader{Host: sampler, Docker: dockerAPI, Now: world.now}, Notifications: notifications, Hostname: hostname, Log: log}
	workers.Go(func() { service.WatchNodeStatus(ctx, nodeWatch, nodeTicks.C) })
	// One each: serving HTTP/2 writes to it.
	dashboardTLS := func() *tls.Config {
		return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.GetCertificate}
	}
	serveDashboardTLS := func(srv *http.Server, ln net.Listener) error {
		return srv.ServeTLS(dashtls.RedirectPlainHTTP(ln), "", "")
	}

	servers := []struct {
		name  string
		addr  string
		srv   *http.Server
		serve func(*http.Server, net.Listener) error
	}{
		{"dashboard", cfg.DashboardAddr, &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second, TLSConfig: dashboardTLS()}, serveDashboardTLS},
		// The same certificate: the admin tools are on the Dashboard's host.
		{"admin-tools", cfg.AdminToolsAddr, &http.Server{Handler: httpapi.NewAdminToolsHandler(deps), ReadHeaderTimeout: 10 * time.Second, TLSConfig: dashboardTLS()}, serveDashboardTLS},
		{"proxy", cfg.ProxyAddr, &http.Server{Handler: router, ReadHeaderTimeout: 10 * time.Second}, (*http.Server).Serve},
		{"proxy-https", cfg.ProxyTLSAddr, &http.Server{
			Handler:           router,
			ReadHeaderTimeout: 10 * time.Second,
			TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: authorities.GetCertificate, NextProtos: letsencrypt.NextProtos},
		}, func(srv *http.Server, ln net.Listener) error { return srv.ServeTLS(ln, "", "") }},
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

	workersDone := make(chan struct{})
	go func() {
		jobs.Run(ctx, cfg.Workers, deployer.Run, log)
		close(workersDone)
	}()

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
	<-workersDone
	return err
}
