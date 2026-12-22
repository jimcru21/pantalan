package domain

import "time"

type BanStatus string

const (
	BanConfirmed BanStatus = "confirmed"
	BanPending   BanStatus = "pending_enforcement"
	BanRemoving  BanStatus = "pending_removal"
	BanOffline   BanStatus = "unreachable"
	BanUpgrade   BanStatus = "upgrade_required"
	BanOff       BanStatus = "not_enforcing"
)

type BanOrigin struct {
	NodeName  string    `json:"node_name"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type SharedSSHBan struct {
	IP        string               `json:"ip"`
	Scope     string               `json:"scope"`
	Reason    string               `json:"reason"`
	ExpiresAt time.Time            `json:"expires_at"`
	Origins   map[string]BanOrigin `json:"origins"`
	Nodes     map[string]BanStatus `json:"nodes"`
	Removing  bool                 `json:"removing"`
}
