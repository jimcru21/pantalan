package domain

import "time"

// NodeRole is what a Node is for. It is fixed when the Node is added.
type NodeRole string

const (
	// NodeRoleApp runs Apps and Databases. The Node Pantalan is installed
	// on is the one App Node.
	NodeRoleApp NodeRole = "app"
	// NodeRoleBuild runs builds.
	NodeRoleBuild NodeRole = "build"
)

// FirstNodeID is the ID of the Node Pantalan is installed on: the subject
// its Usage and Notifications already have.
const FirstNodeID = "node"

// NodeState is how far an added Node's setup has got.
type NodeState string

const (
	// NodeSettingUp is an added Node whose setup is running. A setup that
	// fails deletes its Node.
	NodeSettingUp NodeState = "setting-up"
	// NodeReady is a Node whose setup has finished; the Node Pantalan is
	// installed on is ready from the start.
	NodeReady NodeState = "ready"
)

// Node is a server Pantalan manages.
type Node struct {
	ID   string   `json:"id"`
	Role NodeRole `json:"role"`
	// Hostname is the one an added Node's Node agent last reported; ""
	// for the Node Pantalan is installed on, and until it connects.
	Hostname string    `json:"hostname"`
	State    NodeState `json:"state"`
	// Address is the host the Admin gave to reach an added Node over SSH,
	// and AgentAddress the host:port its Node agent connects to; both ""
	// for the Node Pantalan is installed on.
	Address      string `json:"address"`
	AgentAddress string `json:"agent_address"`
	// SSHPort and SSHUser are how the Admin last signed Pantalan in to an
	// added Node: 0 and "" for the Node Pantalan is installed on.
	SSHPort int    `json:"ssh_port"`
	SSHUser string `json:"ssh_user"`
	// DockerVersion is the version an added Node's Docker reported after
	// its last upgrade that worked; DockerUpgradedAt is when the last
	// upgrade ran, nil before the first, and DockerUpgradeError why it
	// failed, "" when it didn't. The first Node's Docker is never
	// upgraded.
	DockerVersion      string     `json:"docker_version"`
	DockerUpgradedAt   *time.Time `json:"docker_upgraded_at,omitempty"`
	DockerUpgradeError string     `json:"docker_upgrade_error,omitempty"`
}

// Added reports whether n is a Node the Admin added, not the one
// Pantalan is installed on.
func (n Node) Added() bool { return n.Role != NodeRoleApp }
