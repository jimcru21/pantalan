package httpapi_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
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
	State             string `json:"state"`
}

func TestTheUpgradeStateReportsTheRunningRelease(t *testing.T) {
	s := newSeam(t)

	for name, opt := range map[string]option{"the Admin Token": withToken(adminToken), "a session": withSession(s.signedIn())} {
		got := s.get("/api/v1/upgrade", opt)
		if got.status != http.StatusOK {
			t.Fatalf("with %s, GET /api/v1/upgrade = %d %s, want 200", name, got.status, got.body)
		}
		if want := (upgradeState{Running: "v1.2.0", CanUpgrade: true, State: "idle"}); decode[upgradeState](t, got) != want {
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

		if want := (upgradeState{Running: version, CantUpgradeReason: "devel", State: "idle"}); got.status != http.StatusOK || decode[upgradeState](t, got) != want {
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
	want := upgradeState{Running: "v1.2.0", CanUpgrade: true, Latest: "v1.3.0", Newer: true, CheckedAt: now, State: "idle"}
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

// An Upgrade asks the root runner (ADR 0013): the service writes the
// Release to Upgrade to into the request file, in the data directory, that
// the installer's path unit watches.

// requestedUpgrade is what the request file holds, "" when there is none.
func (s *seam) requestedUpgrade() string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dataDir, "upgrade-request"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func TestAnUpgradeAsksTheRootRunnerForTheLatestRelease(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))

	if got.status != http.StatusAccepted || decode[upgradeState](t, got).State != "running" {
		t.Errorf("POST /api/v1/upgrade = %d %s, want 202 running", got.status, got.body)
	}
	if req := s.requestedUpgrade(); req != "v1.3.0\n" {
		t.Errorf("the request file holds %q, want v1.3.0", req)
	}
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.State != "running" {
		t.Errorf("after the request, the Upgrade state is %q, want running", got.State)
	}
}

func TestASecondUpgradeIsRefusedWhileOneRuns(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))
	s.github.publish("v1.4.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))

	if got.status != http.StatusConflict {
		t.Errorf("a second POST /api/v1/upgrade = %d %s, want 409", got.status, got.body)
	}
	if req := s.requestedUpgrade(); req != "v1.3.0\n" {
		t.Errorf("the request file holds %q, want the first request's v1.3.0", req)
	}
}

func TestAnUpgradeIsRefusedWhenItCantRun(t *testing.T) {
	for name, c := range map[string]struct {
		opts    []seamOption
		publish string
		reason  string
	}{
		"a development build":             {[]seamOption{withVersion("(devel)")}, "v1.3.0", "devel"},
		"an install without the units":    {[]seamOption{withoutUpgradeUnit()}, "v1.3.0", "no_unit"},
		"no newer Release found":          {nil, "v1.2.0", ""},
		"no Release found before a check": {nil, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t, c.opts...)
			if c.publish != "" {
				s.github.publish(c.publish)
				s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
			}

			got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))

			if got.status != http.StatusConflict {
				t.Errorf("POST /api/v1/upgrade = %d %s, want 409", got.status, got.body)
			}
			if req := s.requestedUpgrade(); req != "" {
				t.Errorf("the request file holds %q, want none", req)
			}
			state := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken)))
			if state.CantUpgradeReason != c.reason || state.State != "idle" {
				t.Errorf("the Upgrade state = %+v, want idle, cant_upgrade_reason %q", state, c.reason)
			}
		})
	}
}

// The root runner leaves how the Upgrade went in the result file, which
// Pantalan reads when it starts again.

type lastUpgrade struct {
	State       string `json:"state"`
	LastUpgrade *struct {
		StartedAt string `json:"started_at"`
		EndedAt   string `json:"ended_at"`
		From      string `json:"from"`
		To        string `json:"to"`
		OK        bool   `json:"ok"`
		Error     string `json:"error"`
		Step      string `json:"step"`
		Log       string `json:"log"`
	} `json:"last_upgrade"`
}

func TestTheLastUpgradeIsWhatTheRootRunnerLeft(t *testing.T) {
	s := newSeam(t)
	if got := decode[lastUpgrade](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.LastUpgrade != nil {
		t.Fatalf("before any Upgrade, last_upgrade = %+v, want none", *got.LastUpgrade)
	}
	for _, result := range []string{
		`{"started_at":"2026-12-14T10:00:00Z","ended_at":"2026-12-14T10:02:00Z","from":"v1.1.0","to":"v1.2.0","ok":true,"error":"","step":"","log":"Upgraded v1.1.0 → v1.2.0\n"}`,
		`{"started_at":"2026-12-14T10:00:00Z","ended_at":"2026-12-14T10:01:00Z","from":"v1.2.0","to":"v1.3.0","ok":false,"error":"the installer exited 1","step":"Installing packages","log":"E: Unable to locate package\n"}`,
	} {
		if err := os.WriteFile(filepath.Join(s.dataDir, "upgrade-result.json"), []byte(result), 0o644); err != nil {
			t.Fatal(err)
		}
		s.restart()

		got := s.get("/api/v1/upgrade", withToken(adminToken))

		var want lastUpgrade
		if err := json.Unmarshal([]byte(`{"state":"idle","last_upgrade":`+result+`}`), &want); err != nil {
			t.Fatal(err)
		}
		if state := decode[lastUpgrade](t, got); state.LastUpgrade == nil || *state.LastUpgrade != *want.LastUpgrade || state.State != "idle" {
			t.Errorf("GET /api/v1/upgrade = %s, want idle, last_upgrade %s", got.body, result)
		}
	}
}
