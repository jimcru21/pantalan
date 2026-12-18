package firewall

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// dockerTimeout is how long the Node's Docker may take to list its
// containers: a hung one mustn't keep the rules from showing.
const dockerTimeout = 10 * time.Second

// Docker is the Node's Docker (nodeinfo.Docker).
type Docker interface {
	Summary(ctx context.Context) (nodeinfo.DockerSummary, error)
}

func (f *Firewall) docker(ctx context.Context) (nodeinfo.DockerSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerTimeout)
	defer cancel()
	return f.Docker.Summary(ctx)
}

// published are the running containers Docker publishes ports of on every
// address, which it forwards ahead of ufw. A port published over both IPv4
// and IPv6 is one.
func published(summary nodeinfo.DockerSummary) []domain.PublishedContainer {
	var containers []domain.PublishedContainer
	for _, c := range summary.Containers {
		if !c.Running() {
			continue
		}
		var ports []domain.PublishedPort
		for _, p := range c.Ports {
			addr, err := netip.ParseAddr(p.IP)
			port := domain.PublishedPort{Port: p.PublicPort, Protocol: p.Type}
			if err == nil && addr.IsUnspecified() && p.PublicPort != 0 && !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
		if len(ports) == 0 {
			continue
		}
		slices.SortFunc(ports, func(a, b domain.PublishedPort) int {
			return cmp.Or(a.Port-b.Port, strings.Compare(a.Protocol, b.Protocol))
		})
		containers = append(containers, domain.PublishedContainer{Name: c.Name(), Ports: ports})
	}
	slices.SortFunc(containers, func(a, b domain.PublishedContainer) int { return strings.Compare(a.Name, b.Name) })
	return containers
}
