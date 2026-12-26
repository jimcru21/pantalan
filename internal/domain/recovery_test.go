package domain

import "testing"

func TestRecoveryAddressChangeKeepsUnrelatedDecisions(t *testing.T) {
	// Use persisted keys from an earlier checklist, including a shared identifier.
	const id = "app.example.test"
	s := RecoveryState{Resolutions: map[string]string{
		"dns/" + id:         "plan",
		"certificate/" + id: "node",
		"domain/" + id:      "acknowledged",
	}}
	s.SetResolution(RecoveryAppPrefix, id, "adopt:container")
	s.ClearDomainApprovals()
	if len(s.Resolutions) != 2 || s.Resolution(RecoveryDomainPrefix, id) != "acknowledged" ||
		s.Resolution(RecoveryAppPrefix, id) != "adopt:container" {
		t.Fatalf("expected only the acknowledgment and App grant to survive: %v", s.Resolutions)
	}
}
