package nodeinfo

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/pantalan/pantalan/internal/dockerengine"
	"github.com/pantalan/pantalan/internal/domain"
)

// PublishedInventory describes the Docker networks and bindings the Node can verify.
type PublishedInventory struct {
	Bridges     map[string]string // network ID to host bridge name
	Containers  []domain.PublishedContainer
	Unsupported string
}

func (d *Docker) PublishedInventory(ctx context.Context) (PublishedInventory, error) {
	summary, err := d.summary(ctx)
	if err != nil {
		return PublishedInventory{}, err
	}
	if summary.Info.FirewallBackend.Driver == "nftables" {
		return PublishedInventory{Unsupported: "Docker uses its native nftables backend"}, nil
	}
	if summary.Info.Swarm.LocalNodeState != "" && summary.Info.Swarm.LocalNodeState != "inactive" {
		return PublishedInventory{Unsupported: "Docker Swarm traffic is not covered"}, nil
	}
	if slices.Contains(summary.Info.SecurityOptions, "name=rootless") {
		return PublishedInventory{Unsupported: "Rootless Docker is not covered"}, nil
	}
	var networks []struct {
		ID      string `json:"Id"`
		Name    string
		Driver  string
		Options map[string]string
	}
	if err := d.engine.Get(ctx, summary.APIVersion, "/networks", nil, &networks); err != nil {
		return PublishedInventory{}, err
	}
	inv := PublishedInventory{Bridges: make(map[string]string), Containers: summary.PublishedPorts()}
	for _, n := range networks {
		switch n.Driver {
		case "host", "null":
			continue
		case "bridge":
		default:
			inv.Unsupported = fmt.Sprintf("Docker network %s uses the %s driver", n.Name, n.Driver)
			return inv, nil
		}
		for _, f := range []string{"ipv4", "ipv6"} {
			if mode := n.Options["com.docker.network.bridge.gateway_mode_"+f]; mode != "" && mode != "nat" {
				inv.Unsupported = fmt.Sprintf("Docker network %s uses %s gateway mode", n.Name, mode)
				return inv, nil
			}
		}
		if n.Options["com.docker.network.bridge.trusted_host_interfaces"] != "" {
			inv.Unsupported = fmt.Sprintf("Docker network %s permits direct routing", n.Name)
			return inv, nil
		}
		bridge := n.Options["com.docker.network.bridge.name"]
		if bridge == "" {
			if n.Name == "bridge" {
				bridge = "docker0"
			} else if validContainerID(n.ID) {
				bridge = "br-" + n.ID[:12]
			} else {
				return inv, fmt.Errorf("Docker did not identify bridge %q", n.Name)
			}
		}
		inv.Bridges[n.ID] = bridge
	}
	return inv, nil
}

// PublishedEndpoint identifies a Docker-assigned address in an exact running container.
type PublishedEndpoint struct {
	Network string
	Address netip.Addr
}

// PublishedEndpoints returns a zero PID if Docker identifies the container but
// has no live binding. Docker's list can retain publishes after live-restore
// even when container inspect no longer reports them.
func (d *Docker) PublishedEndpoints(ctx context.Context, e domain.PublishedPortException) (int, []PublishedEndpoint, error) {
	if !validContainerID(e.ContainerID) {
		return 0, nil, domain.InvalidField("container_id", "use the full running container ID")
	}
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return 0, nil, err
	}
	var c struct {
		ID    string `json:"Id"`
		State struct {
			Running bool
			Pid     int
		}
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string
			}
			Networks map[string]struct {
				NetworkID         string
				IPAddress         string
				GlobalIPv6Address string
			}
		}
	}
	if err := d.engine.Get(ctx, version, "/containers/"+e.ContainerID+"/json", nil, &c); err != nil {
		return 0, nil, err
	}
	if c.ID != e.ContainerID || !c.State.Running || c.State.Pid <= 1 {
		return 0, nil, nil
	}
	binding := e.Binding
	bindings := c.NetworkSettings.Ports[fmt.Sprintf("%d/%s", binding.ContainerPort, binding.Protocol)]
	if !slices.ContainsFunc(bindings, func(p struct {
		HostIP   string `json:"HostIp"`
		HostPort string
	}) bool {
		ip, err := netip.ParseAddr(p.HostIP)
		return err == nil && ip.Unmap().String() == binding.Address && p.HostPort == fmt.Sprint(binding.Port)
	}) {
		return 0, nil, nil
	}
	var endpoints []PublishedEndpoint
	for _, n := range c.NetworkSettings.Networks {
		for _, raw := range []string{n.IPAddress, n.GlobalIPv6Address} {
			if ip, err := netip.ParseAddr(raw); err == nil && ip.IsGlobalUnicast() {
				endpoints = append(endpoints, PublishedEndpoint{Network: n.NetworkID, Address: ip})
			}
		}
	}
	slices.SortFunc(endpoints, func(a, b PublishedEndpoint) int {
		if a.Network != b.Network {
			return strings.Compare(a.Network, b.Network)
		}
		return a.Address.Compare(b.Address)
	})
	return c.State.Pid, endpoints, nil
}

// DialProject binds the dial to the container's own Docker bridge, not
// a published port or an address supplied by the relay.
func DialProject(bridge interface {
	ProjectAddress(context.Context, string, string) (string, netip.Addr, error)
}) func(context.Context, string, string, int) (io.ReadWriteCloser, error) {
	return func(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error) {
		if port < 1 || port > 65535 {
			return nil, domain.ErrNotFound
		}
		device, ip, err := bridge.ProjectAddress(ctx, container, "pantalan-"+project)
		if err != nil {
			return nil, err
		}
		dialer := net.Dialer{Timeout: dockerengine.Timeout, Control: func(_, _ string, raw syscall.RawConn) error {
			var bind error
			if err := raw.Control(func(fd uintptr) {
				bind = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
			}); err != nil {
				return err
			}
			return bind
		}}
		return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	}
}

// ProjectAddress resolves only a running container's endpoint on the
// specified Docker bridge. The caller binds the connection to that bridge.
func (d *Docker) ProjectAddress(ctx context.Context, container, network string) (string, netip.Addr, error) {
	// Databases have a stable name, not a Deployment's persisted container ID.
	db, named := strings.CutPrefix(container, domain.DatabaseContainerPrefix)
	if !validContainerID(container) && (!named || db == "" || strings.IndexFunc(db, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '2' && r <= '7')
	}) >= 0) {
		return "", netip.Addr{}, domain.ErrNotFound
	}
	var c struct {
		Config          struct{ Labels map[string]string }
		State           struct{ Running bool }
		NetworkSettings struct {
			Networks map[string]struct {
				NetworkID string
				IPAddress string
			}
		}
	}
	if err := d.engine.Get(ctx, "", "/containers/"+container+"/json", nil, &c); err != nil {
		return "", netip.Addr{}, err
	}
	if named && c.Config.Labels[domain.DatabaseLabel] != db {
		return "", netip.Addr{}, domain.ErrNotFound
	}
	n := c.NetworkSettings.Networks[network]
	ip, err := netip.ParseAddr(n.IPAddress)
	if err != nil || !c.State.Running || !ip.Is4() || !ip.IsGlobalUnicast() || !validContainerID(n.NetworkID) {
		return "", netip.Addr{}, domain.ErrNotFound
	}
	return "br-" + n.NetworkID[:12], ip, nil
}

func validContainerID(id string) bool {
	if len(id) != 64 {
		return false
	}
	var bytes [32]byte
	_, err := hex.Decode(bytes[:], []byte(id))
	return err == nil
}
