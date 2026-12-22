package domain

import "time"

type AppBanView struct {
	AppID     string               `json:"app_id"`
	AppName   string               `json:"app_name"`
	IP        string               `json:"ip"`
	Reason    string               `json:"reason"`
	ExpiresAt time.Time            `json:"expires_at"`
	Origins   map[string]BanOrigin `json:"origins"`
	Nodes     map[string]BanStatus `json:"nodes"`
	Removing  bool                 `json:"removing"`
}

type AppBanProtection struct {
	AppID    string    `json:"app_id"`
	AppName  string    `json:"app_name"`
	NodeID   string    `json:"node_id"`
	Status   BanStatus `json:"status"`
	Degraded bool      `json:"degraded,omitempty"`
}
