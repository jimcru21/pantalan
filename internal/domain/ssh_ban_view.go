package domain

import "time"

type SSHBanStatus string

const (
	SSHBanConfirmed SSHBanStatus = "confirmed"
	SSHBanPending   SSHBanStatus = "pending_enforcement"
	SSHBanRemoving  SSHBanStatus = "pending_removal"
	SSHBanOffline   SSHBanStatus = "unreachable"
	SSHBanUpgrade   SSHBanStatus = "upgrade_required"
	SSHBanOff       SSHBanStatus = "not_enforcing"
)

type SSHBanOrigin struct {
	NodeName  string    `json:"node_name"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type SharedSSHBan struct {
	IP        string                  `json:"ip"`
	Scope     string                  `json:"scope"`
	Reason    string                  `json:"reason"`
	ExpiresAt time.Time               `json:"expires_at"`
	Origins   map[string]SSHBanOrigin `json:"origins"`
	Nodes     map[string]SSHBanStatus `json:"nodes"`
	Removing  bool                    `json:"removing"`
}
