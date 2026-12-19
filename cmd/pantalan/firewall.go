package main

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/nodeinfo"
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
	required, err := firewall.FirstNodePorts(cfg.DashboardAddr, cfg.AdminToolsAddr)
	if err != nil {
		return err
	}
	fw := firewall.Firewall{UFW: firewall.System{}, Docker: nodeinfo.NewDocker(inv.world.DockerSocket, nil, nil), Required: required, Lock: firewall.LockFile, EnvFile: envFile}
	return fw.Answer(ctx, inv.stdio.In, inv.stdio.Out)
}
