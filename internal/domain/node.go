package domain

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
}
