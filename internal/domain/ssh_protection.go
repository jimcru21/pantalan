package domain

import "time"

type SSHProtectionState string

const (
	SSHProtectionOff         SSHProtectionState = "off"
	SSHProtectionOn          SSHProtectionState = "on"
	SSHProtectionOperator    SSHProtectionState = "operator"
	SSHProtectionUnverified  SSHProtectionState = "unverified"
	SSHProtectionUnavailable SSHProtectionState = "unavailable"
)

// SSHProtection reports live Node state. Problem explains a failed action or unverified state.
type SSHProtection struct {
	State        SSHProtectionState   `json:"state"`
	Managed      bool                 `json:"managed,omitempty"`
	Ports        []int                `json:"ports,omitempty"`
	ActiveBans   []string             `json:"active_bans,omitzero"`
	BanSync      bool                 `json:"ban_sync,omitempty"`
	LegacyBans   []string             `json:"legacy_bans,omitzero"`
	CapturedBans map[string]time.Time `json:"captured_bans,omitempty"`
	Problem      string               `json:"problem,omitempty"`
}

type SSHProtectionAction string

const (
	SSHProtectionRead    SSHProtectionAction = "read"
	SSHProtectionEnable  SSHProtectionAction = "enable"
	SSHProtectionDisable SSHProtectionAction = "disable"
	SSHProtectionUnban   SSHProtectionAction = "unban"
)

// SSHProtectionTimeout also bounds the privileged operation after a dropped request.
const SSHProtectionTimeout = 2 * 60 // seconds
