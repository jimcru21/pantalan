package nodeinfo

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// FirewallInfo keeps the backend Docker reported even when its container
// list fails. The Firewall still has to refuse Docker's nftables backend.
func (d *Docker) FirewallInfo(ctx context.Context) (string, []domain.PublishedContainer, error) {
	s, err := d.summary(ctx)
	if err != nil {
		return s.Info.FirewallBackend.Driver, nil, err
	}
	return s.Info.FirewallBackend.Driver, s.PublishedPorts(), nil
}

// PublishedPorts lists every non-loopback binding on running containers.
func (s DockerSummary) PublishedPorts() []domain.PublishedContainer {
	var containers []domain.PublishedContainer
	for _, c := range s.Containers {
		if !c.Running() {
			continue
		}
		var ports []domain.PublishedPort
		for _, p := range c.Ports {
			addr, err := netip.ParseAddr(p.IP)
			if err != nil || addr.Unmap().IsLoopback() || p.PublicPort == 0 {
				continue
			}
			port := domain.PublishedPort{Address: addr.Unmap().String(), Port: p.PublicPort, Protocol: p.Type, ContainerPort: p.PrivatePort}
			if !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
		if len(ports) == 0 {
			continue
		}
		slices.SortFunc(ports, func(a, b domain.PublishedPort) int {
			return cmp.Or(a.Port-b.Port, strings.Compare(a.Protocol, b.Protocol), strings.Compare(a.Address, b.Address), a.ContainerPort-b.ContainerPort)
		})
		containers = append(containers, domain.PublishedContainer{ID: c.ID, Name: c.Name(), Ports: ports})
	}
	slices.SortFunc(containers, func(a, b domain.PublishedContainer) int { return strings.Compare(a.Name, b.Name) })
	return containers
}
