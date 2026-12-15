package domain

import "time"

// NodeRole is what a Node is for. It is fixed when the Node is added.
type NodeRole string

const (
	// NodeRoleApp runs Apps and Databases: the Node Pantalan is installed
	// on, and any the Admin adds.
	NodeRoleApp NodeRole = "app"
	// NodeRoleBuild runs builds.
	NodeRoleBuild NodeRole = "build"
)

// FirstNodeID is the ID of the Node Pantalan is installed on: the subject
// its Usage and Notifications already have.
const FirstNodeID = "node"

// IsFirstNode reports whether the Node with ID id is the one Pantalan is
// installed on; "" is too, the Node of a Deployment that hasn't run yet.
func IsFirstNode(id string) bool { return id == "" || id == FirstNodeID }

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
	// Name is its Node name, which names it everywhere.
	Name string `json:"name"`
	// Hostname is the one an added Node's Node agent last reported; ""
	// for the Node Pantalan is installed on, and until it connects.
	Hostname   string    `json:"hostname"`
	State      NodeState `json:"state"`
	NodeAccess `tstype:",extends"`
	// DockerVersion is the version an added Node's Docker reported after
	// its last upgrade that worked; DockerUpgradedAt is when the last
	// upgrade ran, nil before the first, and DockerUpgradeError why it
	// failed, "" when it didn't. The first Node's Docker is never
	// upgraded.
	DockerVersion      string     `json:"docker_version"`
	DockerUpgradedAt   *time.Time `json:"docker_upgraded_at,omitempty"`
	DockerUpgradeError string     `json:"docker_upgrade_error,omitempty"`
	// PublicIPOverride is the Public IP the Admin set for an added App
	// Node, in place of the one its Node agent reports; "" when unset.
	PublicIPOverride string `json:"public_ip_override,omitempty"`
}

// NodeAccess is how Pantalan last reached an added Node: Address is the
// host the Admin gave to reach it over SSH, SSHPort and SSHUser how the
// Admin signed Pantalan in to it, and AgentAddress the host:port its Node
// agent connects to. It is empty for the Node Pantalan is installed on.
type NodeAccess struct {
	Address      string `json:"address"`
	AgentAddress string `json:"agent_address"`
	SSHPort      int    `json:"ssh_port"`
	SSHUser      string `json:"ssh_user"`
}

// PantalanSSHKeyID is the ID Pantalan's own SSH key goes by among the
// saved ones; it can't be deleted.
const PantalanSSHKeyID = "pantalan"

// SSHKey is a key setup can sign in to a server with: Pantalan's own, or
// one the Admin saved. PublicKey is one line of authorized_keys. The
// private key is never answered with; CreatedAt is nil for Pantalan's.
type SSHKey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	PublicKey  string     `json:"public_key"`
	PrivateKey []byte     `json:"-"`
	CreatedAt  *time.Time `json:"created_at,omitempty"`
}

// Added reports whether n is a Node the Admin added, not the one
// Pantalan is installed on.
func (n Node) Added() bool { return !IsFirstNode(n.ID) }
