package main

import (
	"bufio"
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/publicip"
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
	a, err := readAgentConfig(path)
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan:", err)
		return 1
	}
	a.ProcRoot, a.DockerSocket = inv.world.ProcRoot, inv.world.DockerSocket
	a.Log = slog.New(slog.NewTextHandler(inv.stdio.Out, nil))
	// The Node is read as the first Node is, by its own sampler.
	sampler := nodeinfo.NewSampler(nodeinfo.Host{ProcRoot: a.ProcRoot}, a.Log, time.Now)
	go sampler.Run(ctx, nil)
	a.Node = &nodeinfo.AgentReader{Host: sampler, Docker: nodeinfo.NewDocker(a.DockerSocket, nil, time.Now), Now: time.Now,
		PublicIP: publicip.New(publicip.Deps{InterfaceAddrs: net.InterfaceAddrs, WhatsMyIPURL: inv.world.WhatsMyIPURL, Now: time.Now})}
	a.Version = buildInfo().Version
	a.Log.Info("starting the Node agent", "version", buildInfo().Version, "server", a.Server)
	a.Run(ctx)
	return 0
}

// readAgentConfig reads the Node agent's file: key=value lines, with
// server (host:port of the Dashboard listener), secret and dashboard-key
// (dashtls.KeyPin). It holds the secret, so one others can read is
// refused.
func readAgentConfig(path string) (*nodelink.Agent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is readable by others (mode %v); it holds the Node's secret: chmod 600 it", path, fi.Mode().Perm())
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
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for k, p := range fields {
		if *p == "" {
			return nil, fmt.Errorf("%s has no %s", path, k)
		}
	}
	a.Trusts = func(cert *x509.Certificate) bool { return dashtls.KeyPin(cert) == pin }
	return a, nil
}
