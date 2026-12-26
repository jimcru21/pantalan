package domain

import "strings"

// RecoveryResolutionPrefix identifies a namespace in the persisted checklist.
type RecoveryResolutionPrefix string

const (
	RecoveryNodePrefix        RecoveryResolutionPrefix = "node/"
	RecoveryAppPrefix         RecoveryResolutionPrefix = "app/"
	RecoveryDatabasePrefix    RecoveryResolutionPrefix = "database/"
	RecoveryDomainPrefix      RecoveryResolutionPrefix = "domain/"
	RecoveryRoutesPrefix      RecoveryResolutionPrefix = "routes/"
	RecoveryDNSPrefix         RecoveryResolutionPrefix = "dns/"
	RecoveryCertificatePrefix RecoveryResolutionPrefix = "certificate/"
)

// RecoveryState records decisions made for this restoration, not the current
// inventory. Workload grants must still be checked against the live Node.
type RecoveryState struct {
	AccessReviewed    bool              `json:"access_reviewed"`
	OriginalFenced    bool              `json:"original_fenced"`
	Activated         bool              `json:"activated"`
	Complete          bool              `json:"complete"`
	PartiallyComplete bool              `json:"partially_complete"`
	PublicIP          string            `json:"public_ip"`
	Resolutions       map[string]string `json:"resolutions"`
}

func (s *RecoveryState) Resolution(prefix RecoveryResolutionPrefix, id string) string {
	return s.Resolutions[string(prefix)+id]
}

func (s *RecoveryState) SetResolution(prefix RecoveryResolutionPrefix, id, value string) {
	if s.Resolutions == nil {
		s.Resolutions = make(map[string]string)
	}
	s.Resolutions[string(prefix)+id] = value
}

// ClearDomainApprovals invalidates address-bound decisions, not acknowledgments.
func (s *RecoveryState) ClearDomainApprovals() {
	for key := range s.Resolutions {
		if strings.HasPrefix(key, string(RecoveryDNSPrefix)) || strings.HasPrefix(key, string(RecoveryCertificatePrefix)) {
			delete(s.Resolutions, key)
		}
	}
}
