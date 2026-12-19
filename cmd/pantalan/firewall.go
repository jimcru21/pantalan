package main

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// envFile is the service's settings, as the installer writes them.
const envFile = "/etc/pantalan/pantalan.env"

// firewallCmd is the Firewall's root helper (ADR 0021): what systemd runs
// as root for each connection the service makes to firewall.Socket, as its
// stdin and stdout. It takes one request and answers it. The Required
// ports come from pantalan.env, which systemd reads anew each time. It
// stays root: ufw needs it.
func firewallCmd(ctx context.Context, inv invocation) int {
	err := answerFirewall(ctx, inv)
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan firewall:", err)
		return 1
	}
	return 0
}

func answerFirewall(ctx context.Context, inv invocation) error {
	cfg, err := config.Load(inv.getenv)
	if err != nil {
		return err
	}
	required, err := firewall.FirstNodePorts(cfg.ProxyAddr, cfg.ProxyTLSAddr, cfg.DashboardAddr, cfg.AdminToolsAddr)
	if err != nil {
		return err
	}
	fw := nodeFirewall(nodeinfo.NewDocker(inv.world.DockerSocket, nil, nil), required)
	fw.EnvFile = envFile
	return service.AnswerFirewall(ctx, fw, inv.stdio.In, inv.stdio.Out)
}

func nodeFirewall(docker *nodeinfo.Docker, required []domain.RequiredPort) *firewall.Firewall {
	return &firewall.Firewall{UFW: firewall.System{}, Docker: docker, Required: required, Lock: firewall.LockFile}
}
