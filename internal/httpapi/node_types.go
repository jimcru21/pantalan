package httpapi

import (
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The Node overview's response bodies. Values are raw: bytes, ratios
// (0.25 is 25 %), counts and RFC 3339 times; the browser formats them.
// This file holds only the wire types, so the TypeScript generator can
// take it whole.

// Node is GET /api/v1/node: the top bar, the Node health panel and the
// sidebar's Node status.
type Node struct {
	// Name is the Node name of the Node Pantalan is installed on.
	Name string `json:"name"`
	// IP is the Node address the request came in on.
	IP string `json:"ip"`
	// PublicIP is the Node's Public IP, missing while it is unknown.
	PublicIP string `json:"public_ip,omitempty"`
	// Arch is the architecture Pantalan runs on, e.g. "amd64".
	Arch   string     `json:"arch"`
	Status NodeStatus `json:"status"`
	// Host is missing until the host sampler has a reading.
	Host *NodeHostInfo `json:"host,omitempty"`
	// HostError is why the latest host read failed, if it did; Host
	// then holds the last good reading.
	HostError string     `json:"host_error,omitempty"`
	Docker    DockerTile `json:"docker"`
}

// DeleteLocalImage confirms the tags and, for retained images, acknowledges rollback loss.
type DeleteLocalImage struct {
	Tags              []string `json:"tags"`
	AllowRollbackLoss bool     `json:"allow_rollback_loss,omitempty"`
}

// SetImageCleanup is the body of PUT /api/v1/nodes/image-cleanup.
type SetImageCleanup struct {
	Enabled *bool `json:"enabled"`
}

// NodeListItem is one entry of GET /api/v1/nodes, which lists every Node,
// the one Pantalan is installed on first. Its status and host are read as
// GET /api/v1/node reads them.
type NodeListItem struct {
	ID   string          `json:"id"`
	Role domain.NodeRole `json:"role" tstype:"domain.NodeRole"`
	// CanPlaceApp reports whether an Admin can assign a new App here.
	CanPlaceApp bool `json:"can_place_app,omitempty"`
	// Name is its Node name, which names it everywhere.
	Name string `json:"name"`
	// Hostname is the one the Node reports.
	Hostname string     `json:"hostname"`
	Status   NodeStatus `json:"status"`
	// Host is missing until the Node has a host reading. An added
	// Node's, read through its Node agent, has its CPU, memory and disks
	// only: no OS, uptime, load or history.
	Host *NodeHostInfo `json:"host,omitempty"`
	// HostError is why the latest host read failed, if it did.
	HostError string `json:"host_error,omitempty"`
	// Address is the host the Admin gave for an added Node; missing for
	// the Node Pantalan is installed on.
	Address string `json:"address,omitempty"`
	// PublicIP is an App Node's Public IP, which its Domains' A records
	// point at: for an added one, the one the Admin set, else the one its
	// Node agent reports. Missing while it is unknown and for the Build
	// Node.
	PublicIP string `json:"public_ip,omitempty"`
}

// NewBuildNode is GET /api/v1/nodes/new: what the Add Build Node form
// starts from.
type NewBuildNode struct {
	// PublicKey is Pantalan's SSH public key, one line of
	// authorized_keys, the same every time.
	PublicKey string `json:"public_key"`
	// AgentAddress is the Public IP and the Dashboard port, the host:port
	// the Node agent connects to unless the Admin changes it; "" while the
	// Public IP is unknown.
	AgentAddress string `json:"agent_address"`
}

// AddNode is POST /api/v1/nodes: the server to add as a Node of Role. It
// answers 202 with the Node, whose setup's log streams at
// /api/v1/nodes/{id}/setup/stream. POST /api/v1/nodes/{id}/setup takes
// it too, to set an added Node up again; that keeps its role.
type AddNode struct {
	// Role is "app" or "build". There is at most one Build Node.
	Role domain.NodeRole `json:"role,omitempty" tstype:"domain.NodeRole"`
	Host string          `json:"host"`
	// SSHPort is 22 when it is 0.
	SSHPort      int    `json:"ssh_port"`
	SSHUser      string `json:"ssh_user"`
	AgentAddress string `json:"agent_address"`
	// PrivateKey, when given, is the Admin's own SSH private key, which
	// setup signs in with instead of Pantalan's, for this setup only: it
	// is never stored, logged or answered with. A key protected by a
	// passphrase is refused.
	PrivateKey string `json:"private_key,omitempty"`
	// SSHKeyID, when given and no PrivateKey is, is the SSH key from
	// GET /api/v1/ssh-keys setup signs in with; missing or "pantalan" is
	// Pantalan's own.
	SSHKeyID string `json:"ssh_key_id,omitempty"`
}

// ReenrollNodeRequest repairs trust at the registered SSH endpoint only.
type ReenrollNodeRequest struct {
	AgentAddress string `json:"agent_address"`
	HostKey      string `json:"host_key"`
	SSHKeyID     string `json:"ssh_key_id,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
}

// NodeSettings is PUT /api/v1/nodes/{id}: the Node's new Node name,
// unique among Nodes without regard to case and not empty, with its
// leading and trailing spaces trimmed. It answers 200 with the Node.
type NodeSettings struct {
	Name string `json:"name"`
}

// SaveSSHKey is POST /api/v1/ssh-keys: a private key, with no
// passphrase, for setup to sign in to servers with, saved under a name
// no other key has. It answers 201 with the key, without its private
// key. GET /api/v1/ssh-keys lists the keys, Pantalan's own (ID
// "pantalan") first; DELETE /api/v1/ssh-keys/{id} deletes a saved one.
type SaveSSHKey struct {
	Name       string `json:"name"`
	PrivateKey string `json:"private_key"`
}

// NodeDetail is GET /api/v1/nodes/{id}: one Node as the Nodes list has
// it, with the address it was added by and its Docker version.
type NodeDetail struct {
	NodeListItem `tstype:",extends"`
	// DockerVersion is missing while its Docker can't be read.
	DockerVersion string `json:"docker_version,omitempty"`
	// SSHPort, SSHUser and AgentAddress are how an added Node was last
	// set up, which Set up again starts from; missing for the App Node.
	SSHPort      int    `json:"ssh_port,omitempty"`
	SSHUser      string `json:"ssh_user,omitempty"`
	AgentAddress string `json:"agent_address,omitempty"`
	// RefreshedAt is when an added Node's last Node refresh ran, and
	// RefreshError why it failed; both missing for the Node Pantalan is
	// installed on, which is never refreshed. Refreshing is true while a
	// Node refresh of it runs or waits to.
	RefreshedAt  *time.Time `json:"refreshed_at,omitempty"`
	RefreshError string     `json:"refresh_error,omitempty"`
	Refreshing   bool       `json:"refreshing,omitempty"`
	// PublicIPOverride is the Public IP the Admin set for an added App
	// Node (SetNodePublicIP); missing when its Node agent's is used.
	PublicIPOverride string `json:"public_ip_override,omitempty"`
}

// SetNodePublicIP is PUT /api/v1/nodes/{id}/public-ip: the IPv4 address
// an added App Node's Domains point at, in place of the one its Node
// agent reports; "" goes back to that one. It answers with the
// NodeDetail. The Node Pantalan is installed on and the Build Node are
// refused with a 409.
type SetNodePublicIP struct {
	PublicIP string `json:"public_ip"`
}

// NodeStatus is the status dot: its level and the reasons for it.
type NodeStatus struct {
	Level StatusLevel `json:"level"`
	// Reasons are one line each: what is wrong, or "Healthy".
	Reasons []string `json:"reasons"`
	// ReasonDetails are the actionable reasons and their individual severity.
	ReasonDetails []NodeReason `json:"reason_details,omitempty"`
}

type NodeReason struct {
	Kind     string      `json:"kind" tstype:"'host_read' | 'disk' | 'memory' | 'docker_unreachable' | 'container' | 'docker_warning'"`
	Level    StatusLevel `json:"level"`
	Message  string      `json:"message"`
	Resource string      `json:"resource,omitempty"`
}

// StatusLevel is the status dot's colour.
type StatusLevel string

const (
	StatusOK   StatusLevel = "ok"   // green
	StatusWarn StatusLevel = "warn" // amber: a disk or memory under 10 % free, a container in trouble, a Docker warning, or a failed host read
	StatusDown StatusLevel = "down" // red: Docker is unreachable
	StatusOff  StatusLevel = "off"  // grey: no host reading yet
	// StatusSettingUp is an added Node whose setup is running.
	StatusSettingUp StatusLevel = "setting_up"
	// StatusUnreachable is the worst: an added Node whose Node agent
	// isn't connected.
	StatusUnreachable StatusLevel = "unreachable"
)

// NodeHostInfo is the host's latest reading and its recent history.
type NodeHostInfo struct {
	Hostname      string     `json:"hostname"`
	OS            string     `json:"os"` // kernel name and release
	UptimeSeconds int64      `json:"uptime_seconds"`
	Load          [3]float64 `json:"load"` // 1, 5 and 15 minute averages
	CPU           CPUTile    `json:"cpu"`
	Memory        MemoryTile `json:"memory"`
	// Disks are Docker's root dir and, when it is on another
	// filesystem, /; just / while Docker's is unknown.
	Disks []DiskTile `json:"disks"`
	// Pantalan is Pantalan's own share of the Node, missing while it
	// can't be read; PantalanError then says why. It is missing on an
	// added Node's.
	Pantalan      *PantalanTile `json:"pantalan,omitempty"`
	PantalanError string        `json:"pantalan_error,omitempty"`
}

// PantalanTile is the cgroup Pantalan runs in (normally
// pantalan.service), so the programs it starts count too.
type PantalanTile struct {
	// MemoryUsed is its memory less inactive file, as a container's on the
	// Containers tab, in bytes.
	MemoryUsed uint64 `json:"memory_used"`
	// MemoryHistory is MemoryUsed of each sample in the ring, oldest
	// first, entry for entry with MemoryTile's History; null for a sample
	// that couldn't read it.
	MemoryHistory []*uint64 `json:"memory_history" tstype:"(number /* uint64 */ | null)[]"`
	// CPURatio is its share of all CPUs since the previous sample, 0..1,
	// as CPUTile's Ratio; missing until two samples have read it.
	CPURatio *float64 `json:"cpu_ratio,omitempty"`
	// CPUHistory is CPURatio of the same samples as CPUTile's History,
	// entry for entry; null for a sample without one.
	CPUHistory []*float64 `json:"cpu_history" tstype:"(number /* float64 */ | null)[]"`
}

// CPUTile is the busy share of all CPUs.
type CPUTile struct {
	// Ratio is the latest, missing until there are two samples.
	Ratio *float64 `json:"ratio,omitempty"`
	// History is the sampler's ring, oldest first, of the samples that
	// have a CPU ratio: up to the last 10 minutes, one every 5 s.
	History []float64 `json:"history"`
}

// MemoryTile is memory in bytes. Used is Total − Available.
type MemoryTile struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
	Used      uint64 `json:"used"`
	SwapTotal uint64 `json:"swap_total"`
	SwapUsed  uint64 `json:"swap_used"`
	// History is the used share of each sample in the ring, oldest
	// first.
	History []float64 `json:"history"`
}

// DiskTile is one filesystem, in bytes.
type DiskTile struct {
	Path  string `json:"path"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}

// DockerTile is the Containers and Docker version tiles.
type DockerTile struct {
	// Reachable is false while Docker can't be read; Error says why,
	// and the other fields are missing.
	Reachable  bool             `json:"reachable"`
	Error      string           `json:"error,omitempty"`
	Version    string           `json:"version,omitempty"`
	Containers *ContainerCounts `json:"containers,omitempty"`
}

// ContainerCounts counts every container, running or not.
type ContainerCounts struct {
	Running   int `json:"running"`
	Total     int `json:"total"`
	Unhealthy int `json:"unhealthy"`
}

// The tab endpoints that read Docker answer 503 with
// {"error": "Docker unreachable: <reason>"} while it can't be read.

// NodeContainer is one entry of GET /api/v1/node/containers, which lists
// every container, running or not.
type NodeContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Created string `json:"created"` // RFC 3339
	// State is Docker's: "running", "exited", "restarting", ...
	State string `json:"state"`
	// Health is "healthy", "unhealthy" or "starting"; missing for a
	// container without a health check.
	Health string `json:"health,omitempty"`
	// Status is Docker's own text: "Up 3 hours (healthy)".
	Status string `json:"status"`
	// Trouble is "restarting" or "unhealthy" for a container in trouble,
	// which also turns the status amber; missing otherwise.
	Trouble string `json:"trouble,omitempty"`
	// Ports leave out the IPv6 twin Docker lists next to a port published
	// on every IPv4 address.
	Ports []ContainerPort `json:"ports"`
	// App is the App the container belongs to, by its label; missing for
	// other containers.
	App *ContainerApp `json:"app,omitempty"`
	// Stats are a running container's CPU and memory; missing when it
	// isn't running or they couldn't be read.
	Stats *ContainerStats `json:"stats,omitempty"`
}

// NodeContainerPage is GET /api/v1/node/containers with ?page=.
// Total counts all containers matching the query, not just this page.
type NodeContainerPage struct {
	Items    []NodeContainer `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

// ContainerPort is one of a container's ports; IP and PublicPort are
// missing when it isn't published.
type ContainerPort struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort int    `json:"private_port"`
	PublicPort  int    `json:"public_port,omitempty"`
	Type        string `json:"type"` // "tcp", "udp", ...
}

// ContainerApp is the App a container belongs to. Name is missing when no
// App has the ID any more.
type ContainerApp struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ContainerStats are one container's CPU and memory.
type ContainerStats struct {
	// CPU is its CPU since the previous read, as docker stats counts it:
	// 1 is one whole CPU. Missing on the first read of a container.
	CPU *float64 `json:"cpu,omitempty"`
	// MemoryUsed leaves out inactive file, as docker stats does;
	// MemoryLimit is its limit, or the host's memory without one.
	MemoryUsed  uint64 `json:"memory_used"`
	MemoryLimit uint64 `json:"memory_limit"`
}

// NodeImage is one entry of GET /api/v1/node/images.
type NodeImage struct {
	ID      string   `json:"id"`
	Tags    []string `json:"tags"` // empty for a dangling image
	Size    int64    `json:"size"`
	Created string   `json:"created"` // RFC 3339
	// InUse is whether a container, running or not, uses it.
	InUse bool `json:"in_use"`
}

// NodeImagePage is GET /api/v1/node/images with ?page=.
// Total counts all images matching the query, not just this page.
type NodeImagePage struct {
	Items    []NodeImage `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// NodeDockerInfo is GET /api/v1/node/docker: the engine and its disk
// usage.
type NodeDockerInfo struct {
	Version string `json:"version"`
	// APIVersion is the Engine API version Pantalan uses; the daemon
	// accepts MinAPIVersion to MaxAPIVersion.
	APIVersion    string   `json:"api_version"`
	MinAPIVersion string   `json:"min_api_version"`
	MaxAPIVersion string   `json:"max_api_version"`
	Driver        string   `json:"driver"` // storage driver
	CgroupVersion string   `json:"cgroup_version"`
	CgroupDriver  string   `json:"cgroup_driver"`
	RootDir       string   `json:"root_dir"`
	Warnings      []string `json:"warnings"`
	// DiskUsage is missing when it couldn't be read; DiskUsageError
	// says why.
	DiskUsage      *DockerDiskUsage `json:"disk_usage,omitempty"`
	DiskUsageError string           `json:"disk_usage_error,omitempty"`
}

// DockerDiskUsage is Docker's disk use by kind. It is shared between
// requests for 60 s, so At may be up to a minute old.
type DockerDiskUsage struct {
	Images     DockerDiskUse `json:"images"`
	Containers DockerDiskUse `json:"containers"`
	Volumes    DockerDiskUse `json:"volumes"`
	BuildCache DockerDiskUse `json:"build_cache"`
	At         string        `json:"at"` // RFC 3339: when Docker computed it
}

// DockerDiskUse is one kind's count, how many are in use, and bytes.
type DockerDiskUse struct {
	Total       int   `json:"total"`
	Active      int   `json:"active"`
	Size        int64 `json:"size"`
	Reclaimable int64 `json:"reclaimable"`
}

// NodeEventLog is GET /api/v1/node/events: Docker's recent container
// events. It answers while Docker is down, with the events from before.
type NodeEventLog struct {
	// Events are newest first.
	Events []NodeEvent `json:"events"`
	// StreamError is why the event stream is down, while it is.
	StreamError string `json:"stream_error,omitempty"`
}

// NodeEvent is one container event.
type NodeEvent struct {
	Time        string `json:"time"` // RFC 3339, with nanoseconds
	ContainerID string `json:"container_id"`
	// Container is its name, when Docker gave one.
	Container string `json:"container,omitempty"`
	Image     string `json:"image,omitempty"`
	// Action is "start", "stop", "die", "oom", "kill", "restart",
	// "health_status" or "destroy".
	Action string `json:"action"`
	// Health is the new health status of a health_status event.
	Health string `json:"health,omitempty"`
	// ExitCode is a die event's.
	ExitCode *int `json:"exit_code,omitempty"`
	// Signal is a kill event's, as Docker reports it.
	Signal string `json:"signal,omitempty"`
	// GapBefore is true when events older than this one may be missing:
	// the stream reconnected and couldn't backfill.
	GapBefore bool `json:"gap_before"`
}
