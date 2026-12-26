package service

import "github.com/pantalan/pantalan/internal/domain"

type RecoveryChecklist struct {
	State         domain.RecoveryState `json:"state"`
	Inventory     RecoveryInspection   `json:"inventory"`
	Domains       []RecoveryDomain     `json:"domains"`
	AccessWarning string               `json:"access_warning"`
}

type RecoveryDomain struct {
	Hostname  string                      `json:"hostname"`
	AppID     string                      `json:"app_id,omitempty"`
	NodeID    string                      `json:"node_id"`
	Authority domain.CertificateAuthority `json:"authority"`
	Dashboard bool                        `json:"dashboard"`
}

type RecoveryDecision struct {
	Action   string `json:"action"`
	ID       string `json:"id,omitempty"`
	PublicIP string `json:"public_ip,omitempty"`
	Token    string `json:"token,omitempty"`
}
