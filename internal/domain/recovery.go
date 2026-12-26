package domain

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
