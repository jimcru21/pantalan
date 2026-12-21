// Package firewall is a Node's Firewall (ADR 0021). It runs as root on the
// Node it is about, and keeps nothing: ufw alone holds the rules, so each
// call asks ufw again.
package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// UFW is the Node's ufw, and what the Firewall needs to know of the Node
// around it: System on a real Node.
type UFW interface {
	// Manager names what manages the Node's firewall instead of ufw, ""
	// when nothing does.
	Manager(ctx context.Context) (string, error)
	Status(ctx context.Context) (installed, on bool, err error)
	// Default is what /etc/default/ufw sets name to, "" when it doesn't or
	// there is no such file. A ufw that was removed may have left it.
	Default(ctx context.Context, name string) (string, error)
	// Rules are ufw's rules as `ufw show added` prints them, one for both
	// IPv4 and IPv6, whether ufw is on or off.
	Rules(ctx context.Context) ([]string, error)
	// ProfilePorts are the ports of ufw's app profile name, as ufw prints
	// them ("80,443/tcp"); none for a profile ufw no longer has.
	ProfilePorts(ctx context.Context, name string) ([]string, error)
	// SSHPorts are the ports an SSH server was found on, sorted.
	SSHPorts(ctx context.Context) []int
	// Add adds rule, written as Rules has them but without its "ufw " and
	// note, with note as its comment, "" for none. As in ufw, it takes the
	// place of one that differs only in its action or note.
	Add(ctx context.Context, rule, note string) error
	// Insert is Add before the rule that place, from 1, counts to in Rules,
	// which is to have an IPv4 half; place 0 is after the rest. As in ufw,
	// it may say nothing of adding none, when one that differs only in its
	// action or note is there.
	// shortcut: after an app profile for both TCP and UDP, ufw can put it
	// some places earlier; number the rules from /etc/ufw/user.rules if
	// that order comes to matter.
	Insert(ctx context.Context, place int, rule, note string) error
	// Delete deletes rule, written as for Add, both its IPv4 and IPv6
	// halves. It may say nothing of one that isn't there.
	Delete(ctx context.Context, rule string) error
	// Install installs ufw, off.
	Install(ctx context.Context) error
	Enable(ctx context.Context) error
	// Disable turns ufw off; it keeps its rules.
	Disable(ctx context.Context) error
	// GlobalIPv6 is whether the Node has a global IPv6 address.
	GlobalIPv6() bool
	// DockerNftables is whether Docker's own configuration has it use
	// nftables; what a running Docker uses, Docker says.
	DockerNftables() bool
}

// Firewall is one Node's Firewall.
type Firewall struct {
	UFW    UFW
	Docker Docker
	// Required are the Node's Required ports; their Open is ignored.
	Required []domain.RequiredPort
	// Lock is a file locked while the Firewall is changed: the root helper
	// is a process for each request, so no lock in memory would do.
	Lock string
	// EnvFile is Pantalan's own settings, whose PANTALAN_FIREWALL turning
	// the Firewall on sets to ufw; "" on an added Node, which has none.
	EnvFile string
	// PublishedProtection is independent of the Node's UFW rules.
	PublishedProtection interface {
		Status(context.Context) domain.DockerPortProtection
		Change(context.Context, domain.DockerProtectionChange) error
	}
}

// RolePorts are the Required ports every Node of role has: an App Node's
// Domains', and none on a Build Node.
func RolePorts(role domain.NodeRole) []domain.RequiredPort {
	if role != domain.NodeRoleApp {
		return nil
	}
	return []domain.RequiredPort{{Port: 80, For: domain.RequiredForDomains}, {Port: 443, For: domain.RequiredForDomains}}
}

// FirstNodePorts are the Required ports of the Node Pantalan is installed
// on: those of its configured proxy, Dashboard and admin tools listeners.
func FirstNodePorts(proxyAddr, proxyTLSAddr, dashboardAddr, adminToolsAddr string) ([]domain.RequiredPort, error) {
	var ports []domain.RequiredPort
	for _, l := range []struct {
		addr string
		what domain.RequiredPortFor
	}{{proxyAddr, domain.RequiredForDomains}, {proxyTLSAddr, domain.RequiredForDomains},
		{dashboardAddr, domain.RequiredForDashboard}, {adminToolsAddr, domain.RequiredForAdminTools}} {
		_, port, err := net.SplitHostPort(l.addr)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(port)
		if err != nil {
			return nil, fmt.Errorf("the port of %s: %w", l.addr, err)
		}
		p := domain.RequiredPort{Port: n, For: l.what}
		if !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	return ports, nil
}

// ReadFirewall reads the Firewall from ufw, and what it doesn't cover from
// Docker.
func (f *Firewall) ReadFirewall(ctx context.Context) (domain.Firewall, error) {
	turningOn, failed := f.turningOn()
	fw, err := f.read(ctx)
	if err != nil && turningOn { // ufw may be half installed
		fw, err = domain.EmptyFirewall(domain.FirewallNotInstalled), nil
	}
	if err != nil {
		return fw, err
	}
	backend, containers, err := f.docker(ctx)
	if err != nil {
		fw.ContainersError = err.Error()
	} else {
		fw.PublishedContainers = append(fw.PublishedContainers, containers...)
	}
	if f.PublishedProtection != nil {
		status := f.PublishedProtection.Status(ctx)
		fw.DockerProtection = &status
	}
	if fw.State == domain.FirewallManagedElsewhere {
		return fw, nil
	}
	fw.TurningOn = turningOn
	if fw.State != domain.FirewallOn {
		fw.TurnOnError = failed
		if fw.CantTurnOn, err = f.cantTurnOn(ctx, backend); err != nil {
			return domain.Firewall{}, err
		}
	}
	return fw, nil
}

// read is ReadFirewall without asking Docker, which no change needs.
func (f *Firewall) read(ctx context.Context) (domain.Firewall, error) {
	manager, err := f.UFW.Manager(ctx)
	if err != nil {
		return domain.Firewall{}, err
	}
	if manager != "" {
		fw := domain.EmptyFirewall(domain.FirewallManagedElsewhere)
		fw.Manager = manager
		return fw, nil
	}
	installed, on, err := f.UFW.Status(ctx)
	if err != nil {
		return domain.Firewall{}, err
	}
	fw := domain.EmptyFirewall(domain.FirewallOff)
	fw.SSHPorts = append(fw.SSHPorts, f.UFW.SSHPorts(ctx)...)
	var rules []rule
	if !installed {
		fw.State = domain.FirewallNotInstalled
	} else {
		policy, err := f.UFW.Default(ctx, "DEFAULT_INPUT_POLICY")
		if err != nil {
			return domain.Firewall{}, err
		}
		if policy == "" {
			return domain.Firewall{}, errors.New("/etc/default/ufw has no DEFAULT_INPUT_POLICY")
		}
		policy = strings.ToUpper(policy)
		fw.DefaultAllows = policy != "DROP" && policy != "REJECT"
		if rules, err = f.rules(ctx); err != nil {
			return domain.Firewall{}, err
		}
	}
	if on {
		fw.State = domain.FirewallOn
	}
	for _, p := range f.Required {
		public, blocker := requiredAccess(rules, p.Port)
		p.Open = blocker == "" && (public || fw.DefaultAllows)
		p.ByRule = public
		fw.RequiredPorts = append(fw.RequiredPorts, p)
	}
	for _, r := range rules {
		for _, p := range f.Required {
			r.Required = r.Required || r.inbound && r.letsIn && r.coversTCP(p.Port)
		}
		for _, p := range fw.SSHPorts {
			r.SSH = r.SSH || r.letsIn && r.decidesSSH(p)
		}
		fw.Rules = append(fw.Rules, r.FirewallRule)
	}
	fw.SSHToOpen = append(fw.SSHToOpen, sshToOpen(rules, fw.SSHPorts)...)
	return fw, nil
}

// rules keeps profile rules visible and manageable even when their ports
// can't be resolved.
func (f *Firewall) rules(ctx context.Context) ([]rule, error) {
	return f.readRules(ctx, false)
}

// readRules parses each rule once: ufw prints rules whose IPv4 and IPv6
// halves have different notes twice.
func (f *Firewall) readRules(ctx context.Context, verifyProfiles bool) ([]rule, error) {
	lines, err := f.UFW.Rules(ctx)
	if err != nil {
		return nil, err
	}
	var rules []rule
	seen := map[string]bool{}
	for _, line := range lines {
		r := parse(line)
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		if r.profile != "" {
			ports, err := f.UFW.ProfilePorts(ctx, r.profile)
			if verifyProfiles && r.inbound {
				if err != nil {
					return nil, err
				}
				if len(ports) == 0 {
					return nil, fmt.Errorf("cannot verify ufw profile %q in %q: no ports found", r.profile, r.Text)
				}
			}
			r.ports = ports
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// MissingRequiredPorts reports ports that need an allow, or refuses if any
// port has a blocking rule. The caller holds the Firewall lock.
func (f *Firewall) MissingRequiredPorts(ctx context.Context, ports []int) ([]int, error) {
	rules, err := f.readRules(ctx, true)
	if err != nil {
		return nil, err
	}
	var missing []int
	for _, port := range ports {
		open, blocker := requiredAccess(rules, port)
		if blocker != "" {
			return nil, blockedRequired(port, blocker)
		}
		if !open {
			missing = append(missing, port)
		}
	}
	return missing, nil
}

// requiredAccess only promises public access if no earlier restriction can
// match. A previous allow can shadow a restriction if it covers its scope.
func requiredAccess(rules []rule, port int) (byRule bool, blocker string) {
	for i, r := range rules {
		if !r.inbound || !r.coversTCP(port) {
			continue
		}
		if r.denies || r.limited {
			if !slices.ContainsFunc(rules[:i], func(a rule) bool {
				return a.inbound && a.letsIn && !a.limited && a.coversTCP(port) && a.coversScope(r)
			}) {
				return false, r.Text
			}
		} else if r.letsIn && r.anyTraffic() {
			// ufw show added prints IPv6-only rules after the IPv4
			// list, not in their place among the dual-stack rules.
			for _, later := range rules[i+1:] {
				if later.inbound && (later.denies || later.limited) && later.coversTCP(port) &&
					(ipv6Scope(later.from) || ipv6Scope(later.to)) {
					return false, later.Text
				}
			}
			return true, ""
		}
	}
	return false, ""
}

func ipv6Scope(addr string) bool {
	host, _, _ := strings.Cut(addr, "/")
	ip, _ := netip.ParseAddr(host)
	return ip.Is6()
}

func (r rule) coversScope(other rule) bool {
	return !r.sourcePort && (r.iface == "" || r.iface == other.iface) &&
		covers(r.from, other.from) && covers(r.to, other.to)
}

func blockedRequired(port int, by string) error {
	return fmt.Errorf("%w: can't guarantee Required port %d/tcp is open because of %q; remove that rule from the Firewall, then try again", domain.ErrConflict, port, by)
}
