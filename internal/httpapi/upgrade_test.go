package httpapi_test

import (
	"net/http"
	"testing"
)

// The running Release and whether this install can Upgrade, as the
// Dashboard and automation read them.

type upgradeState struct {
	Running           string `json:"running"`
	CanUpgrade        bool   `json:"can_upgrade"`
	CantUpgradeReason string `json:"cant_upgrade_reason"`
}

func TestTheUpgradeStateReportsTheRunningRelease(t *testing.T) {
	s := newSeam(t)

	for name, opt := range map[string]option{"the Admin Token": withToken(adminToken), "a session": withSession(s.signedIn())} {
		got := s.get("/api/v1/upgrade", opt)
		if got.status != http.StatusOK {
			t.Fatalf("with %s, GET /api/v1/upgrade = %d %s, want 200", name, got.status, got.body)
		}
		if want := (upgradeState{Running: "v1.2.0", CanUpgrade: true}); decode[upgradeState](t, got) != want {
			t.Errorf("with %s, the Upgrade state = %+v, want %+v", name, decode[upgradeState](t, got), want)
		}
	}
	if got := s.get("/api/v1/upgrade"); got.status != http.StatusUnauthorized {
		t.Errorf("without a credential, GET /api/v1/upgrade = %d, want 401", got.status)
	}
}

func TestADevelopmentBuildCantUpgrade(t *testing.T) {
	for _, version := range []string{"(devel)", "v1.2.1-0.20261214101500-0123456789ab+dirty"} {
		s := newSeam(t, withVersion(version))

		got := s.get("/api/v1/upgrade", withToken(adminToken))

		if want := (upgradeState{Running: version, CantUpgradeReason: "devel"}); got.status != http.StatusOK || decode[upgradeState](t, got) != want {
			t.Errorf("running %s, GET /api/v1/upgrade = %d %s, want 200 %+v", version, got.status, got.body, want)
		}
	}
}
