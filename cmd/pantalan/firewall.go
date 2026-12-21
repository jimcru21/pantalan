package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/publishedports"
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
	var err error
	switch {
	case len(inv.args) == 0:
		err = answerFirewall(ctx, inv)
	case inv.args[0] == "required-ports" && len(inv.args) > 1:
		err = printMissingRequiredPorts(ctx, inv)
	case len(inv.args) == 1 && inv.args[0] == "docker-prepare":
		err = dockerProtection(nodeinfo.NewDocker(inv.world.DockerSocket, nil, nil)).PrepareDocker(ctx)
	case len(inv.args) == 1 && inv.args[0] == "docker-reconcile":
		err = dockerProtection(nodeinfo.NewDocker(inv.world.DockerSocket, nil, nil)).Reconcile(ctx)
	case len(inv.args) == 1 && inv.args[0] == "docker-disable":
		off := false
		err = dockerProtection(nodeinfo.NewDocker(inv.world.DockerSocket, nil, nil)).Change(ctx, domain.DockerProtectionChange{Enabled: &off})
	default:
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan firewall [required-ports PORT...]")
		return 2
	}
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan firewall:", err)
		return 1
	}
	return 0
}

// printMissingRequiredPorts is used by the installer, which already holds
// the Firewall lock. It only reads ufw's rules.
func printMissingRequiredPorts(ctx context.Context, inv invocation) error {
	var ports []int
	for _, arg := range inv.args[1:] {
		port, err := strconv.Atoi(arg)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("invalid Required port %q", arg)
		}
		ports = append(ports, port)
	}
	fw := firewall.Firewall{UFW: firewall.System{}}
	missing, err := fw.MissingRequiredPorts(ctx, ports)
	if err != nil {
		return err
	}
	for _, port := range missing {
		fmt.Fprintln(inv.stdio.Out, port)
	}
	return nil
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
	return &firewall.Firewall{
		UFW: firewall.System{}, Docker: docker, Required: required, Lock: firewall.LockFile,
		PublishedProtection: dockerProtection(docker),
	}
}

func dockerProtection(docker *nodeinfo.Docker) publishedports.Controller {
	return publishedports.Controller{Docker: docker, Manager: (firewall.System{}).Manager}
}
