package domain

import (
	"net/netip"
	"time"
)

const SSHBanDuration = 10 * time.Minute

// SSHBan is an original Fail2Ban decision, never an installed copy.
// The receiver supplies the originating Node's identity.
type SSHBan struct {
	IP        string    `json:"ip"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func SSHBanAddress(raw string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(raw)
	return ip.Unmap(), err == nil && ip.Zone() == ""
}

func SSHBanFamily(raw string) int {
	ip, _ := SSHBanAddress(raw)
	if ip.Is4() {
		return 4
	}
	return 6
}

// SSHBanPolicy is a full snapshot on the existing authenticated Node link.
// Active contains absolute expiries, not fresh ban durations.
type SSHBanPolicy struct {
	Active  map[string]time.Time `json:"active"`
	Removed map[string]time.Time `json:"removed"`
}

type SSHBanReport struct {
	State            SSHProtectionState   `json:"state"`
	Detected         []SSHBan             `json:"detected,omitempty"`
	Enforced         map[string]time.Time `json:"enforced,omitempty"`
	RemovalsVerified bool                 `json:"removals_verified,omitempty"`
	Families         []int                `json:"families,omitempty"`
}

type SSHBanState struct {
	// IP -> authenticated originating Node -> its latest occurrence
	Active  map[string]map[string]SSHBan
	Removed map[string]time.Time
	// IP -> Node -> cutoff for which removal was verified.
	ConfirmedRemovals map[string]map[string]time.Time `json:",omitempty"`
}
