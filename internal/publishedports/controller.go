package publishedports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

const stateDir = "/var/lib/pantalan-docker-protection"
const proxyMarkBase = 0x52000000

// Controller runs on the Node that owns the policy, as root.
type Controller struct {
	Docker  *nodeinfo.Docker
	Manager func(context.Context) (string, error)
}

type approval struct {
	Exception domain.PublishedPortException
	Mark      uint32
}

type state struct {
	Enabled, Managed, Activated bool
	State                       domain.DockerProtectionState
	Reason, Fingerprint, Digest string
	Sequence                    uint32
	Approvals                   []approval
	BootID                      string
	Sockets                     map[uint64]uint32 // listener cookie to Pantalan-assigned mark
}

func (c Controller) Status(ctx context.Context) domain.DockerPortProtection {
	out := domain.DockerPortProtection{State: domain.DockerProtectionOff, Exceptions: []domain.PublishedPortException{}}
	err := c.locked(ctx, false, func(s *state) error {
		out.Enabled = s.Enabled
		out.State = s.State
		out.Reason = s.Reason
		for _, a := range s.Approvals {
			out.Exceptions = append(out.Exceptions, a.Exception)
		}
		if s.State == domain.DockerProtectionActive {
			if err := Verify(ctx, s.Digest); err != nil {
				out.State, out.Reason = domain.DockerProtectionFailed, err.Error()
			}
		}
		return nil
	})
	if err != nil {
		out.State, out.Reason = domain.DockerProtectionFailed, err.Error()
	}
	return out
}

func (c Controller) Change(ctx context.Context, req domain.DockerProtectionChange) error {
	if err := req.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return c.locked(ctx, true, func(s *state) error {
		if req.Enabled != nil {
			s.Enabled = *req.Enabled
			if !s.Enabled {
				return c.disable(ctx, s)
			}
		} else {
			if !s.Enabled {
				return fmt.Errorf("%w: turn on Docker published port protection first", domain.ErrConflict)
			}
			e := *req.Exception
			i := slices.IndexFunc(s.Approvals, func(a approval) bool { return a.Exception == e })
			if !*req.Allow {
				if i >= 0 {
					s.Approvals = slices.Delete(s.Approvals, i, i+1)
				}
			} else if i < 0 {
				if e.Binding.Protocol != "tcp" && e.Binding.Protocol != "udp" {
					return domain.InvalidField("protocol", "exceptions support TCP and UDP")
				}
				pid, _, err := c.Docker.PublishedEndpoints(ctx, e)
				if err != nil {
					return fmt.Errorf("%w: %v", domain.ErrConflict, err)
				}
				if pid == 0 {
					return fmt.Errorf("%w: Docker has no live binding for this exception", domain.ErrConflict)
				}
				if s.Sequence == 0xffffff {
					return fmt.Errorf("%w: all Docker exception identifiers have been used", domain.ErrConflict)
				}
				s.Sequence++
				s.Approvals = append(s.Approvals, approval{Exception: e, Mark: proxyMarkBase | s.Sequence})
			}
		}
		// Store intent before scheduling recovery; the boot hook may run next.
		if err := save(s); err != nil {
			return err
		}
		return c.reconcile(ctx, s, true)
	})
}

func (c Controller) Reconcile(ctx context.Context) error {
	return c.locked(ctx, false, func(s *state) error {
		if !s.Enabled || !s.Managed {
			return nil
		}
		return c.reconcile(ctx, s, false)
	})
}

// PrepareDocker is run in Docker's new cgroup, before dockerd can bind sockets.
func (c Controller) PrepareDocker(ctx context.Context) error {
	return c.locked(ctx, false, func(s *state) error {
		if !s.Enabled || !s.Managed {
			return nil
		}
		raw, err := os.ReadFile("/proc/self/cgroup")
		if err == nil && strings.TrimSpace(string(raw)) != "0::/"+dockerServiceGroup {
			err = fmt.Errorf("cannot verify Docker's startup cgroup")
		}
		if err == nil {
			err = Prepare(ctx, Policy{Group: dockerServiceGroup})
		}
		s.Digest, s.Fingerprint = "", ""
		s.State, s.Reason = domain.DockerProtectionFailed, "Waiting to verify Docker after startup"
		if err != nil {
			s.Reason = errors.Join(err, Revoke(ctx)).Error()
		}
		return errors.Join(save(s), err)
	})
}

func (c Controller) disable(ctx context.Context, s *state) error {
	if s.Managed {
		if err := errors.Join(Revoke(ctx), s.clearSockets(ctx, nil), Clear(ctx), removeUnits(ctx)); err != nil {
			s.State, s.Reason = domain.DockerProtectionFailed, err.Error()
			return errors.Join(save(s), err)
		}
	}
	s.Managed, s.Activated = false, false
	s.State, s.Reason, s.Digest, s.Fingerprint = domain.DockerProtectionOff, "", "", ""
	return save(s)
}

func (c Controller) reconcile(ctx context.Context, s *state, install bool) error {
	verified := s.State == domain.DockerProtectionActive && Verify(ctx, s.Digest) == nil
	if s.State == domain.DockerProtectionActive && !verified {
		if err := Revoke(ctx); err != nil {
			return c.failed(ctx, s, "", err)
		}
		s.Digest, s.Fingerprint = "", ""
	}
	p, inv, reason, err := c.policy(ctx)
	if reason != "" || err != nil {
		return c.failed(ctx, s, reason, err)
	}
	if install {
		s.Managed = true
		if err := save(s); err != nil {
			return err
		}
		if err := installUnits(ctx); err != nil {
			return c.failed(ctx, s, "", err)
		}
	}
	var liveSockets map[uint64]bool
	if len(s.Approvals) > 0 {
		liveSockets = make(map[uint64]bool)
	}
	for _, a := range s.Approvals {
		if !hasBinding(inv.Containers, a.Exception) {
			continue
		}
		if err := c.addException(ctx, inv, &p, s, a, liveSockets); err != nil {
			return c.failed(ctx, s, "", err)
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return c.failed(ctx, s, "", err)
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(raw))
	if !verified || s.Fingerprint != fingerprint {
		digest, err := Apply(ctx, p)
		if err == nil {
			err = Verify(ctx, digest)
		}
		if err != nil {
			return c.failed(ctx, s, "", err)
		}
		s.Digest, s.Fingerprint = digest, fingerprint
	}
	if err := s.clearSockets(ctx, liveSockets); err != nil {
		return c.failed(ctx, s, "", err)
	}
	s.Activated, s.State, s.Reason = true, domain.DockerProtectionActive, ""
	return save(s)
}

func (c Controller) failed(ctx context.Context, s *state, reason string, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	s.Digest, s.Fingerprint = "", ""
	var cleanup error
	if s.Managed {
		cleanup = errors.Join(Revoke(ctx), s.clearSockets(ctx, nil))
		if !s.Activated {
			cleanup = errors.Join(cleanup, Clear(ctx), removeUnits(ctx))
			s.Managed = cleanup != nil
		}
	}
	if err := errors.Join(cause, cleanup); err != nil {
		s.State, s.Reason = domain.DockerProtectionFailed, err.Error()
	} else {
		s.State, s.Reason = domain.DockerProtectionUnsupported, reason
	}
	return save(s)
}

func (c Controller) policy(ctx context.Context) (Policy, nodeinfo.PublishedInventory, string, error) {
	var p Policy
	var inv nodeinfo.PublishedInventory
	manager, err := c.Manager(ctx)
	if err != nil {
		return p, inv, "", err
	}
	if manager != "" {
		return p, inv, "The Node's firewall is managed by " + manager, nil
	}
	inv, err = c.Docker.PublishedInventory(ctx)
	if err != nil || inv.Unsupported != "" {
		return p, inv, inv.Unsupported, err
	}
	if reason, err := externalFirewall(ctx); reason != "" || err != nil {
		return p, inv, reason, err
	}
	group, err := DockerGroup(ctx)
	if errors.Is(err, errUnsupportedDockerGroup) {
		return p, inv, err.Error(), nil
	}
	if err != nil {
		return p, inv, "", err
	}
	p.Group = group
	for _, bridge := range inv.Bridges {
		p.Bridges = append(p.Bridges, bridge)
	}
	slices.Sort(p.Bridges)
	p.Bridges = slices.Compact(p.Bridges)
	return p, inv, "", nil
}

func hasBinding(containers []domain.PublishedContainer, e domain.PublishedPortException) bool {
	return slices.ContainsFunc(containers, func(container domain.PublishedContainer) bool {
		return container.ID == e.ContainerID && slices.Contains(container.Ports, e.Binding)
	})
}

func (c Controller) addException(ctx context.Context, inv nodeinfo.PublishedInventory, p *Policy, s *state, a approval, liveSockets map[uint64]bool) error {
	e := a.Exception
	pid, endpoints, err := c.Docker.PublishedEndpoints(ctx, e)
	if err != nil {
		return fmt.Errorf("cannot verify the endpoint for published port %d: %w", e.Binding.Port, err)
	}
	if pid == 0 {
		return nil
	}
	if len(endpoints) == 0 {
		return fmt.Errorf("Docker reported no endpoint for published port %d", e.Binding.Port)
	}
	addr, err := netip.ParseAddr(e.Binding.Address)
	if err != nil {
		return err
	}
	indices, err := endpointIndices(ctx, pid)
	if err != nil {
		return err
	}
	confirm := func(ctx context.Context) error {
		nextPID, next, err := c.Docker.PublishedEndpoints(ctx, e)
		if err == nil && (nextPID != pid || !slices.Equal(next, endpoints)) {
			err = fmt.Errorf("Docker changed the endpoint while verifying port %d", e.Binding.Port)
		}
		return err
	}
	forwarded := false
	for _, endpoint := range endpoints {
		bridge, ok := inv.Bridges[endpoint.Network]
		idx := indices[endpoint.Address]
		if !ok || idx < 2 {
			return fmt.Errorf("cannot verify Docker bridge link for %s", endpoint.Address)
		}
		if err := verifyLink(ctx, idx, bridge); err != nil {
			return err
		}
		if endpoint.Address.Is4() == addr.Is4() {
			p.Forward = append(p.Forward, ForwardException{
				Address: addr, Port: e.Binding.Port, Protocol: e.Binding.Protocol, ContainerPort: e.Binding.ContainerPort,
				Destination: endpoint.Address, LinkIndex: idx,
			})
			forwarded = true
		}
	}
	cookie, err := MarkProxy(ctx, p.Group, ProxyBinding{
		Address: addr, Port: e.Binding.Port, Protocol: e.Binding.Protocol, ContainerPort: e.Binding.ContainerPort,
		Destinations: endpointAddresses(endpoints),
	}, a.Mark, s.Sockets, func(cookie uint64) error {
		if s.Sockets == nil {
			s.Sockets = make(map[uint64]uint32)
		}
		s.Sockets[cookie] = a.Mark
		// Record ownership before touching the listener so cleanup survives interruption.
		return save(s)
	}, confirm)
	if err != nil {
		return err
	}
	if cookie != 0 {
		liveSockets[cookie] = true
		p.Proxy = append(p.Proxy, ProxyException{Address: addr, Port: e.Binding.Port, Protocol: e.Binding.Protocol, Mark: a.Mark})
	} else if !forwarded {
		return fmt.Errorf("no verified forwarding or proxy path for %s:%d", addr, e.Binding.Port)
	}
	return confirm(ctx)
}

func (s *state) clearSockets(ctx context.Context, keep map[uint64]bool) error {
	var clear map[uint64]uint32
	for cookie, mark := range s.Sockets {
		if !keep[cookie] {
			if clear == nil {
				clear = make(map[uint64]uint32)
			}
			clear[cookie] = mark
		}
	}
	if err := ClearProxyMarks(ctx, dockerServiceGroup, clear); err != nil {
		return err
	}
	for cookie := range clear {
		delete(s.Sockets, cookie)
	}
	return nil
}

func endpointAddresses(endpoints []nodeinfo.PublishedEndpoint) []netip.Addr {
	addresses := make([]netip.Addr, 0, len(endpoints))
	for _, e := range endpoints {
		addresses = append(addresses, e.Address)
	}
	return addresses
}

func endpointIndices(ctx context.Context, pid int) (map[netip.Addr]int, error) {
	var links []struct {
		Index int                          `json:"link_index"`
		Addrs []struct{ Local netip.Addr } `json:"addr_info"`
	}
	if err := jsonCommand(ctx, &links, "nsenter", "--net=/proc/"+strconv.Itoa(pid)+"/ns/net", "ip", "-j", "addr", "show"); err != nil {
		return nil, err
	}
	indices := make(map[netip.Addr]int)
	for _, link := range links {
		for _, a := range link.Addrs {
			indices[a.Local] = link.Index
		}
	}
	return indices, nil
}

func verifyLink(ctx context.Context, index int, bridge string) error {
	var links []struct{ IfIndex int }
	if err := jsonCommand(ctx, &links, "ip", "-j", "link", "show", "master", bridge); err != nil {
		return err
	}
	if !slices.ContainsFunc(links, func(link struct{ IfIndex int }) bool { return link.IfIndex == index }) {
		return fmt.Errorf("Docker bridge %s does not hold endpoint link %d", bridge, index)
	}
	return nil
}

func jsonCommand(ctx context.Context, dst any, name string, args ...string) error {
	b, err := command(ctx, name, args...)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	b, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(b)))
	}
	return b, nil
}

func (Controller) locked(ctx context.Context, create bool, fn func(*state) error) error {
	if create {
		if err := os.MkdirAll(stateDir, 0700); err != nil {
			return err
		}
	}
	lock, err := os.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if errors.Is(err, fs.ErrNotExist) && !create {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	s := state{State: domain.DockerProtectionOff}
	raw, err := os.ReadFile(filepath.Join(stateDir, "state.json"))
	if err == nil {
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if s.Enabled || len(s.Sockets) > 0 || create {
		b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return err
		}
		if boot := strings.TrimSpace(string(b)); boot != s.BootID {
			s.Sockets, s.BootID = nil, boot
		}
	}
	return fn(&s)
}

func save(s *state) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, "state.json")
	if before, err := os.ReadFile(path); err == nil && bytes.Equal(before, b) {
		return nil
	}
	return atomicWrite(path, b, 0600)
}

func atomicWrite(path string, b []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pantalan-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(mode)
	if err == nil {
		_, err = f.Write(b)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
