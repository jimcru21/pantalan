package domain

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FirewallState is whether a Node's Firewall is on, or why there is none
// to show.
type FirewallState string

// Firewall rule protocols shared by the API and Dashboard.
const (
	FirewallTCP  = "tcp"
	FirewallUDP  = "udp"
	FirewallBoth = "both"
)

// FirewallNftables is the manager name for a custom nftables ruleset.
const FirewallNftables = "nftables"

const (
	FirewallOn  FirewallState = "on"
	FirewallOff FirewallState = "off"
	// FirewallNotInstalled is a Node without ufw.
	FirewallNotInstalled FirewallState = "not_installed"
	// FirewallManagedElsewhere is a Node whose firewall something other
	// than ufw manages, which Firewall's Manager names.
	FirewallManagedElsewhere FirewallState = "managed_elsewhere"
	// FirewallUnavailable is a Pantalan that can't read the Node's
	// Firewall at all, such as the dev stack's, which has no root helper.
	FirewallUnavailable FirewallState = "unavailable"
)

// Firewall is a Node's Firewall as ufw has it now.
type Firewall struct {
	State FirewallState `json:"state"`
	// Manager is what manages the Node's firewall, e.g. "firewalld";
	// missing unless State is FirewallManagedElsewhere.
	Manager string `json:"manager,omitempty"`
	// Rules are in the order ufw applies them, read while it is off too.
	// Rules, Required ports and SSH ports are empty while the Node is
	// managed elsewhere or its Firewall is unavailable.
	Rules         []FirewallRule `json:"rules"`
	RequiredPorts []RequiredPort `json:"required_ports"`
	// SSHPorts are the ports an SSH server was found on.
	SSHPorts []int `json:"ssh_ports"`
	// DefaultAllows is whether ufw's default lets in the ports no rule is
	// about, so that closing one does nothing.
	DefaultAllows bool `json:"default_allows"`
	// PublishedContainers lists running containers' non-loopback bindings.
	PublishedContainers []PublishedContainer  `json:"published_containers"`
	DockerProtection    *DockerPortProtection `json:"docker_protection,omitempty"`
	// ContainersError is why the Node's Docker couldn't be asked for them;
	// missing when it could.
	ContainersError string `json:"containers_error,omitempty"`
	// SSHToOpen are the SSHPorts no rule decides on, which turning the
	// Firewall on opens to anyone.
	SSHToOpen []int `json:"ssh_to_open"`
	// CantTurnOn is why turning it on would break something on the Node,
	// so that it is refused; missing while it wouldn't or it is on.
	CantTurnOn string `json:"cant_turn_on,omitempty"`
	// TurningOn is whether it is being turned on now, which takes minutes
	// while ufw is installed. Other changes are refused until it ends.
	TurningOn bool `json:"turning_on"`
	// TurnOnError is why it isn't on though it was turned on last; missing
	// when it is on.
	TurnOnError string `json:"turn_on_error,omitempty"`
}

// EmptyFirewall is a Firewall in state with nothing else to show.
func EmptyFirewall(state FirewallState) Firewall {
	return Firewall{State: state, Rules: []FirewallRule{}, RequiredPorts: []RequiredPort{}, SSHPorts: []int{}, SSHToOpen: []int{}, PublishedContainers: []PublishedContainer{}}
}

// PublishedContainer is a running container with non-loopback Docker bindings.
type PublishedContainer struct {
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name"`
	Ports []PublishedPort `json:"ports"`
}

// PublishedPort identifies one Docker binding on its container.
type PublishedPort struct {
	Address       string `json:"address,omitempty"`
	Port          int    `json:"port"`
	Protocol      string `json:"protocol"` // "tcp", "udp" or "sctp"
	ContainerPort int    `json:"container_port,omitempty"`
}

// PublishedPortException applies to one binding of one container instance.
type PublishedPortException struct {
	ContainerID string        `json:"container_id"`
	Binding     PublishedPort `json:"binding"`
}

type DockerProtectionState string

const (
	DockerProtectionOff         DockerProtectionState = "off"
	DockerProtectionActive      DockerProtectionState = "active"
	DockerProtectionUnsupported DockerProtectionState = "unsupported"
	DockerProtectionFailed      DockerProtectionState = "failed"
)

// DockerPortProtection reports the saved setting and verified enforcement separately.
type DockerPortProtection struct {
	Enabled    bool                     `json:"enabled"`
	State      DockerProtectionState    `json:"state"`
	Reason     string                   `json:"reason,omitempty"`
	Exceptions []PublishedPortException `json:"exceptions"`
}

// DockerProtectionChange toggles protection or changes one exception, not both.
type DockerProtectionChange struct {
	Enabled   *bool                   `json:"enabled,omitempty"`
	Exception *PublishedPortException `json:"exception,omitempty"`
	Allow     *bool                   `json:"allow,omitempty"`
}

func (c DockerProtectionChange) Validate() error {
	if c.Enabled != nil && c.Exception == nil && c.Allow == nil {
		return nil
	}
	if c.Enabled == nil && c.Exception != nil && c.Allow != nil {
		return nil
	}
	return InvalidField("docker_protection", "set enabled or supply an exception and allow")
}

// FirewallRule is one of ufw's rules, whoever made it; one for both IPv4
// and IPv6 is one FirewallRule.
type FirewallRule struct {
	// ID is made from what the rule is, so it stays the same as other
	// rules come and go.
	ID string `json:"id"`
	// Text is the rule as ufw prints it, without its note.
	Text string `json:"text"`
	// Port, Protocol and Source are a simple rule's: an incoming allow for
	// one port or range. They are missing for any other, which only Text
	// describes. Port is "443", or "6000:6010" for a range; Protocol
	// "tcp", "udp" or "both"; Source an IP address or CIDR, missing for
	// anyone.
	Port     string `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Source   string `json:"source,omitempty"`
	// Note is ufw's comment.
	Note string `json:"note,omitempty"`
	// Required is whether it opens a Required port to anyone.
	Required bool `json:"required"`
	// SSH is whether it lets SSH in, from anyone or its source.
	SSH bool `json:"ssh"`
}

// RequiredPort is one of a Node's Required ports, a TCP port.
type RequiredPort struct {
	Port int             `json:"port"`
	For  RequiredPortFor `json:"for"`
	// Open is whether ufw lets anyone in on it: by its rules, or by its
	// default when none is about it.
	Open bool `json:"open"`
	// ByRule is whether a rule does, so that it stays open whatever ufw's
	// default is.
	ByRule bool `json:"by_rule"`
}

// RequiredPortFor is what Pantalan needs a Required port for.
type RequiredPortFor string

const (
	RequiredForDomains    RequiredPortFor = "domains"
	RequiredForDashboard  RequiredPortFor = "dashboard"
	RequiredForAdminTools RequiredPortFor = "admin_tools"
)

// PortRule is a simple rule to make: the port to open, and to whom.
type PortRule struct {
	// Port is "443", or "6000:6010" for a range.
	Port string `json:"port"`
	// Protocol is "tcp", "udp" or "both".
	Protocol string `json:"protocol"`
	// Source is the IP address or CIDR it is opened to, "" for anyone.
	Source string `json:"source,omitempty"`
	// Note is kept as ufw's comment.
	Note string `json:"note,omitempty"`
}

// The notes of the rules Pantalan and its installer make, for the Required
// ports and SSH, which the installer recognises them by.
const (
	PantalanNote    = "pantalan"
	PantalanSSHNote = "pantalan-ssh"
)

const maxNoteLength = 200

var portOrRange = regexp.MustCompile(`^([0-9]{1,5})(?::([0-9]{1,5}))?$`)

// Normalize checks r, returning a *FieldError, and gives it as ufw writes
// it: no spaces around its parts, and a CIDR without its host bits.
func (r PortRule) Normalize() (PortRule, error) {
	var ok bool
	if r.Port, ok = normalPort(strings.TrimSpace(r.Port)); !ok {
		return r, InvalidField("port", "port must be from 1 to 65535, or a range such as 6000:6010")
	}
	if r.Protocol != FirewallTCP && r.Protocol != FirewallUDP && r.Protocol != FirewallBoth {
		return r, InvalidField("protocol", "protocol must be tcp, udp or both")
	}
	if r.Source = strings.TrimSpace(r.Source); r.Source != "" {
		if r.Source, ok = normalSource(r.Source); !ok {
			return r, InvalidField("source", "source must be an IP address or a CIDR such as 10.0.0.0/8, or empty for anyone")
		}
	}
	r.Note = strings.TrimSpace(r.Note)
	switch {
	case r.Note == PantalanNote || r.Note == PantalanSSHNote:
		return r, InvalidField("note", r.Note+" is the note of Pantalan's own rules: pick another")
	case strings.Contains(r.Note, "'") || strings.ContainsFunc(r.Note, unicode.IsControl) || !utf8.ValidString(r.Note):
		return r, InvalidField("note", "ufw takes no ' or line break in a note")
	case utf8.RuneCountInString(r.Note) > maxNoteLength:
		return r, InvalidField("note", "note must be at most "+strconv.Itoa(maxNoteLength)+" characters")
	}
	return r, nil
}

func normalPort(s string) (string, bool) {
	m := portOrRange.FindStringSubmatch(s)
	if m == nil {
		return s, false
	}
	first, _ := strconv.Atoi(m[1])
	if m[2] == "" {
		return strconv.Itoa(first), 1 <= first && first <= 65535
	}
	last, _ := strconv.Atoi(m[2])
	return strconv.Itoa(first) + ":" + strconv.Itoa(last), 1 <= first && first < last && last <= 65535
}

// normalSource refuses what stands for anyone, such as 0.0.0.0/0: ufw
// prints that as no source, for one of IPv4 and IPv6 only.
func normalSource(s string) (string, bool) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return s, false
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p = p.Masked(); p.Addr().IsUnspecified() || p.Addr().Is4In6() {
		return s, false
	}
	if p.IsSingleIP() {
		return p.Addr().String(), true
	}
	return p.String(), true
}
