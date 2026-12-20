package domain

// SSHStatus is a live read, not a stored configuration or a login test.
type SSHStatus struct {
	State    SSHState  `json:"state"`
	Ports    *[]int    `json:"ports,omitempty"` // nil when listeners couldn't be verified
	Password SSHPolicy `json:"password,omitempty"`
	Root     SSHPolicy `json:"root,omitempty"`
}

type SSHState string

const (
	SSHAvailable   SSHState = "available"
	SSHUnavailable SSHState = "unavailable"
)

type SSHPolicy string

const (
	SSHAllowed     SSHPolicy = "allowed"
	SSHDisabled    SSHPolicy = "disabled"
	SSHKeyOnly     SSHPolicy = "key_only"
	SSHConditional SSHPolicy = "conditional"
	SSHUnverified  SSHPolicy = "unverified"
)
