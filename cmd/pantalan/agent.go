package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/health"
	"github.com/pantalan/pantalan/internal/letsencrypt"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/publicip"
	dockerruntime "github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/sshprotection"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

// agentConfigPath is the Node agent's file, which setup writes on an
// added Node, readable by root only.
const agentConfigPath = "/etc/pantalan/agent.conf"

// agentCmd is `pantalan agent`: the Node agent (ADR 0012), which runs on
// an added Node as root and stays connected to Pantalan until stopped.
// It reads where Pantalan is, the Node's secret and the Dashboard
// certificate's key from its file; PANTALAN_AGENT_CONFIG names another.
func agentCmd(ctx context.Context, inv invocation) int {
	path := inv.getenv("PANTALAN_AGENT_CONFIG")
	if path == "" {
		path = agentConfigPath
	}
	a, role, err := readAgentConfig(path)
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan:", err)
		return 1
	}
	a.ProcRoot, a.DockerSocket = inv.world.ProcRoot, inv.world.DockerSocket
	a.Log = slog.New(slog.NewTextHandler(inv.stdio.Out, nil))
	// The Node is read as the first Node is, by its own sampler.
	sampler := nodeinfo.NewSampler(nodeinfo.Host{ProcRoot: a.ProcRoot}, a.Log, time.Now)
	go sampler.Run(ctx, nil)
	docker := nodeinfo.NewDocker(a.DockerSocket, nil, time.Now)
	node := &nodeinfo.AgentReader{
		Host: sampler, Docker: docker, Now: time.Now,
		PublicIP: publicip.New(publicip.Deps{InterfaceAddrs: net.InterfaceAddrs, WhatsMyIPURL: inv.world.WhatsMyIPURL, Now: time.Now}),
	}
	a.Node = node
	a.Firewall = nodeFirewall(docker, firewall.RolePorts(domain.NodeRole(role)))
	a.SSHStatus = sshstatus.System{}
	a.SSHProtection = sshprotection.System{Listeners: sshstatus.StandardListeners}
	a.Version = buildInfo().Version
	a.Log.Info("starting the Node agent", "version", buildInfo().Version, "server", a.Server)
	if role == string(domain.NodeRoleApp) {
		node.RestoreSpace = docker.VolumeRestoreSpaceAt
		a.ProjectStream = nodeinfo.DialProject(docker)
		runtime := dockerruntime.On(a.DockerSocket)
		a.Health = health.NewHTTP(runtime.CheckStartup)
		a.VolumeCapturer = dockerruntime.NewVolumeCapturer(runtime, nodelink.DataDir)
		a.VolumeSets = dockerruntime.NewVolumeSets(runtime).ReceiveVolumeSet
		if err := a.ServePrivateRelays(ctx, nodelink.RelaySocketDir); err != nil {
			fmt.Fprintln(inv.stdio.Err, "pantalan: serve private App endpoints:", err)
			return 1
		}
		serveDomains(ctx, a, inv.world.CloudflareRangesURL)
	}
	a.Run(ctx)
	return 0
}

func privateRelayCmd(ctx context.Context, inv invocation) int {
	var err error
	switch {
	case len(inv.args) == 4 && inv.args[0] == "check":
		err = nodelink.CheckPrivateRelay(ctx, inv.args[1], inv.args[2], inv.args[3])
	case len(inv.args) == 3:
		err = nodelink.RunPrivateRelay(ctx, inv.args[0], inv.args[1], inv.args[2])
	default:
		return 2
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan:", err)
		return 1
	}
	return 0
}

// serveDomains has a, an App Node's Node agent, serve the Domains
// Pantalan sends it on ports 80 and 443 until ctx ends, with Pantalan's
// proxy and Certificates of its own, as serve does on the first Node.
// Never the Dashboard: an unknown hostname fails the TLS handshake. As
// there, without 443 its Domains are served over plain HTTP only.
func serveDomains(ctx context.Context, a *nodelink.Agent, cloudflareRangesURL string) {
	router := proxy.New(a.Log, a.HasCertificate)
	router.PersistAppBans(nodelink.DataDir + "/app-bans")
	authorities := letsencrypt.New(nodelink.DataDir, a)
	a.Proxy, a.Certificates = router, authorities
	go router.RunCloudflareRefresh(ctx, cloudflareRangesURL)
	for _, s := range []struct {
		addr string
		srv  *http.Server
	}{
		{":80", httpServer(router, nil)},
		{":443", httpServer(router, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: authorities.GetCertificate, NextProtos: letsencrypt.NextProtos})},
	} {
		ln, err := net.Listen("tcp", s.addr)
		if err != nil {
			a.Log.Error("not serving Domains: can't listen", "addr", s.addr, "err", err)
			if s.srv.TLSConfig != nil {
				a.NoHTTPS = err
			}
			continue
		}
		context.AfterFunc(ctx, func() { s.srv.Close() })
		go func() {
			serve := s.srv.Serve
			if s.srv.TLSConfig != nil {
				serve = func(ln net.Listener) error { return s.srv.ServeTLS(ln, "", "") }
			}
			if err := serve(ln); err != http.ErrServerClosed {
				a.Log.Error("serving Domains stopped", "addr", s.addr, "err", err)
			}
		}()
	}
}

// readAgentConfig reads the Node agent's file: key=value lines, with
// server (host:port of the Dashboard listener), secret, dashboard-key
// (dashtls.KeyPin) and, optionally, the Node's role. It holds the secret,
// so one others can read is refused.
func readAgentConfig(path string) (_ *nodelink.Agent, role string, _ error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, "", fmt.Errorf("%s is readable by others (mode %v); it holds the Node's secret: chmod 600 it", path, fi.Mode().Perm())
	}
	a := &nodelink.Agent{}
	var pin string
	fields := map[string]*string{"server": &a.Server, "secret": &a.Secret, "dashboard-key": &pin}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		if p, ok := fields[k]; ok {
			*p = v
		}
		if k == "role" {
			role = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, "", err
	}
	for k, p := range fields {
		if *p == "" {
			return nil, "", fmt.Errorf("%s has no %s", path, k)
		}
	}
	a.Trusts = func(cert *x509.Certificate) bool { return dashtls.KeyPin(cert) == pin }
	return a, role, nil
}
