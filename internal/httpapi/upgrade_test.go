package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The running Release and whether this install can Upgrade, as the
// Dashboard and automation read them.

type upgradeState struct {
	Running           string `json:"running"`
	CanUpgrade        bool   `json:"can_upgrade"`
	CantUpgradeReason string `json:"cant_upgrade_reason"`
	Latest            string `json:"latest"`
	Newer             bool   `json:"newer"`
	CheckedAt         string `json:"checked_at"`
	CheckError        string `json:"check_error"`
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

// Pantalan learns the newest Release from GitHub: when the Admin checks
// now, and on its daily tick.

func TestCheckNowFindsANewerRelease(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")

	got := s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	now := s.clock.Now().UTC().Format(time.RFC3339)
	want := upgradeState{Running: "v1.2.0", CanUpgrade: true, Latest: "v1.3.0", Newer: true, CheckedAt: now}
	if got.status != http.StatusOK || decode[upgradeState](t, got) != want {
		t.Errorf("POST /api/v1/upgrade/check = %d %s, want 200 %+v", got.status, got.body, want)
	}
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got != want {
		t.Errorf("after the check, the Upgrade state = %+v, want %+v", got, want)
	}
}

func TestCheckNowFindsTheRunningReleaseUpToDate(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.2.0")

	got := decode[upgradeState](t, s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken)))

	if got.Latest != "v1.2.0" || got.Newer {
		t.Errorf("the Upgrade state = %+v, want the latest v1.2.0, not newer", got)
	}
}

func TestTheDailyTickChecksForANewerRelease(t *testing.T) {
	s := newSeam(t)
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.CheckedAt != "" || got.Latest != "" {
		t.Fatalf("before any check, the Upgrade state = %+v, want no check", got)
	}
	s.github.publish("v1.3.0")

	tick(s.releaseTicks)

	got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken)))
	if got.Latest != "v1.3.0" || !got.Newer || got.CheckedAt != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("after the daily tick, the Upgrade state = %+v, want v1.3.0 newer, checked now", got)
	}
}

func TestAFailedCheckSaysWhyAndWhenAndNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	s.clock.advance(time.Hour)
	const reason = "403 API rate limit exceeded"
	s.github.failLatest(reason)

	got := s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	state := decode[upgradeState](t, got)
	if got.status != http.StatusOK || !strings.Contains(state.CheckError, reason) {
		t.Errorf("POST /api/v1/upgrade/check = %d %s, want 200 with check_error saying %q", got.status, got.body, reason)
	}
	if state.CheckedAt != s.clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("checked_at = %q, want when it tried, now", state.CheckedAt)
	}
	if state.Latest != "v1.3.0" {
		t.Errorf("latest = %q, want the one found before, v1.3.0", state.Latest)
	}
	s.wantNoNotification("after a failed check")

	s.github.failLatest("")
	if got := decode[upgradeState](t, s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))); got.CheckError != "" {
		t.Errorf("after a check that worked, check_error = %q, want none", got.CheckError)
	}
}

func TestADevelopmentBuildHasNoNewerRelease(t *testing.T) {
	s := newSeam(t, withVersion("(devel)"))
	s.github.publish("v1.3.0")

	got := decode[upgradeState](t, s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken)))

	if got.Latest != "v1.3.0" || got.Newer {
		t.Errorf("running (devel), the Upgrade state = %+v, want the latest v1.3.0, not newer", got)
	}
}
