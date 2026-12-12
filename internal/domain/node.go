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

// Node is a server Pantalan manages.
type Node struct {
	ID   string   `json:"id"`
	Role NodeRole `json:"role"`
	// Hostname is the one an added Node's Node agent last reported; ""
	// for the Node Pantalan is installed on, and until it connects.
	Hostname string `json:"hostname"`
}
