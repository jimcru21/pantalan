package domain

// FirewallState is whether a Node's Firewall is on, or why there is none
// to show.
type FirewallState string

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
	// They and the other lists are empty while the Node is managed
	// elsewhere or its Firewall is unavailable.
	Rules         []FirewallRule `json:"rules"`
	RequiredPorts []RequiredPort `json:"required_ports"`
	// SSHPorts are the ports an SSH server was found on.
	SSHPorts []int `json:"ssh_ports"`
	// DefaultAllows is whether ufw's default lets in the ports no rule is
	// about, so that closing one does nothing.
	DefaultAllows bool `json:"default_allows"`
	// PublishedContainers are the running containers that can be reached
	// whatever the Firewall says, by name: Docker forwards the ports it
	// publishes ahead of ufw.
	PublishedContainers []PublishedContainer `json:"published_containers"`
	// ContainersError is why the Node's Docker couldn't be asked for them;
	// missing when it could.
	ContainersError string `json:"containers_error,omitempty"`
}

// EmptyFirewall is a Firewall in state with nothing else to show.
func EmptyFirewall(state FirewallState) Firewall {
	return Firewall{State: state, Rules: []FirewallRule{}, RequiredPorts: []RequiredPort{}, SSHPorts: []int{}, PublishedContainers: []PublishedContainer{}}
}

// PublishedContainer is a container with ports Docker publishes on every
// address of its Node, IPv4 or IPv6.
type PublishedContainer struct {
	Name  string          `json:"name"`
	Ports []PublishedPort `json:"ports"`
}

// PublishedPort is the Node's port, not the container's.
type PublishedPort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // "tcp", "udp" or "sctp"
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
}

// RequiredPortFor is what Pantalan needs a Required port for.
type RequiredPortFor string

const (
	RequiredForDomains    RequiredPortFor = "domains"
	RequiredForDashboard  RequiredPortFor = "dashboard"
	RequiredForAdminTools RequiredPortFor = "admin_tools"
)
