package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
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

func TestDiscoveryAndAutomaticUpgradeFollowTheSupportedPath(t *testing.T) {
	s := newSeam(t, withVersion("v0.8.0"))
	s.github.publish("v1.0.0", "v0.9.4")
	s.github.mu.Lock()
	s.github.releases = append(s.github.releases, service.Release{Tag: "v0.9.4", From: []string{"v0.8.0"}, Bootstrap: true})
	s.github.mu.Unlock()
	s.setAutomaticUpgrades(true, withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	if got.status != http.StatusOK || !strings.Contains(got.body, `"upgrade_path":["v0.9.4","v1.0.0"]`) || strings.Contains(got.body, `"blocker"`) {
		t.Fatalf("check = %d %s, want the bootstrap hop without a receipt and the later hop", got.status, got.body)
	}

	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "v0.9.4" {
		t.Errorf("automatic Upgrade asked for %q, want v0.9.4", req)
	}

	next := newSeam(t, withVersion("v0.9.4"))
	next.github.publish("v1.0.0", "v0.9.4")
	next.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	if got := next.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusConflict ||
		!strings.Contains(got.body, "Register an independent verifier") {
		t.Fatalf("after the bootstrap hop, request = %d %s, want a receipt prerequisite", got.status, got.body)
	}
}

func TestDiscoveryExplainsWhenNoNewerReleaseIsReachable(t *testing.T) {
	s := newSeam(t, withVersion("v0.8.0"))
	s.github.publish("v1.1.0", "v1.0.0")
	s.github.publish("v1.0.0", "v0.9.4")
	s.setAutomaticUpgrades(true, withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	if st := decode[upgradeState](t, got); got.status != http.StatusOK || st.Newer ||
		!strings.Contains(got.body, `"path_error":"No supported Upgrade path`) {
		t.Errorf("check = %d %s, want an explanation and no Upgrade offer", got.status, got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusConflict ||
		!strings.Contains(got.body, "No supported Upgrade path") {
		t.Errorf("request = %d %s, want a refusal explaining the path", got.status, got.body)
	}

	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("automatic Upgrade asked for %q, want no request", req)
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

func TestAnInstallWithoutTheUnitsStillSeesANewerRelease(t *testing.T) {
	s := newSeam(t, withoutUpgradeUnit())
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")

	got := decode[upgradeState](t, s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken)))

	if want := (upgradeState{Running: "v1.2.0", CantUpgradeReason: "no_unit", Latest: "v1.3.0", Newer: true, CheckedAt: got.CheckedAt, State: "idle"}); got != want {
		t.Errorf("without the units, the Upgrade state = %+v, want %+v", got, want)
	}
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("without the units, the daily check asked for %q, want no request", req)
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

// The fake keeps the handoff across simulated restarts, as the root runner does.
type fakeUpgradeRunner struct {
	available bool
	now       func() time.Time

	mu        sync.Mutex
	release   string
	since     time.Time
	result    *service.UpgradeResult
	suspended string
}

func (r *fakeUpgradeRunner) Available() bool { return r.available }

func (r *fakeUpgradeRunner) Suspension() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.suspended, nil
}

func (r *fakeUpgradeRunner) ResumePending() bool { return false }

func (r *fakeUpgradeRunner) RequestResume(reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.suspended == "" || r.suspended != reason || r.release != "" {
		return domain.ErrConflict
	}
	r.suspended = ""
	return nil
}

func (r *fakeUpgradeRunner) Request(release string, _ bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.release != "" {
		return domain.ErrConflict
	}
	r.release, r.since = release, r.now()
	return nil
}

func (r *fakeUpgradeRunner) PendingSince() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.since, r.release != ""
}

func (r *fakeUpgradeRunner) DropRequest() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	release := r.release
	r.release = ""
	return release, nil
}

func (r *fakeUpgradeRunner) Result() (*service.UpgradeResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result, nil
}

func (r *fakeUpgradeRunner) WriteResult(result service.UpgradeResult) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = &result
	if result.Error == "the installer exited 1" && !result.OK && result.Deferred == "" {
		r.suspended = "The Upgrade from v1.2.0 to v1.3.0 failed at Installing packages: the installer exited 1"
	}
	return nil
}

func (s *seam) requestedUpgrade() string {
	s.upgrader.mu.Lock()
	defer s.upgrader.mu.Unlock()
	return s.upgrader.release
}

func TestUpgradeAdmissionNeedsFreshVerification(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")
	got := s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	if got.status != http.StatusOK || !strings.Contains(got.body, `"reason":"verifier_not_registered"`) {
		t.Fatalf("check = %d %s, want the missing verifier blocker", got.status, got.body)
	}
	for name, credential := range map[string]option{"API token": withToken(adminToken), "Dashboard session": withSession(s.signedIn())} {
		got := s.do(http.MethodPost, "/api/v1/upgrade", "", credential)
		if got.status != http.StatusConflict || !strings.Contains(got.body, "Register an independent verifier") {
			t.Errorf("%s request = %d %s, want actionable refusal", name, got.status, got.body)
		}
	}
	if req := s.requestedUpgrade(); req != "" {
		t.Fatalf("blocked request reached the root runner: %q", req)
	}
}

func TestAnUpgradeAsksTheRootRunnerForTheLatestRelease(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))

	if got.status != http.StatusAccepted || decode[upgradeState](t, got).State != "running" {
		t.Errorf("POST /api/v1/upgrade = %d %s, want 202 running", got.status, got.body)
	}
	if req := s.requestedUpgrade(); req != "v1.3.0" {
		t.Errorf("the runner was asked for %q, want v1.3.0", req)
	}
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.State != "running" {
		t.Errorf("after the request, the Upgrade state is %q, want running", got.State)
	}
}

func TestASecondUpgradeIsRefusedWhileOneRuns(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))
	s.github.publish("v1.4.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))

	if got.status != http.StatusConflict {
		t.Errorf("a second POST /api/v1/upgrade = %d %s, want 409", got.status, got.body)
	}
	if req := s.requestedUpgrade(); req != "v1.3.0" {
		t.Errorf("the runner was asked for %q, want the first request's v1.3.0", req)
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
				t.Errorf("the runner was asked for %q, want no request", req)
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
		var outcome service.UpgradeResult
		if err := json.Unmarshal([]byte(result), &outcome); err != nil {
			t.Fatal(err)
		}
		s.upgrader.WriteResult(outcome)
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

// Automatic Upgrades: a stored switch, off by default. When on, the daily
// check asks for the next supported Release. A failed Upgrade that suspends
// automatic Upgrades makes an upgrade_failed Notification.

type automaticState struct {
	Automatic bool   `json:"automatic"`
	State     string `json:"state"`
}

func (s *seam) setAutomaticUpgrades(on bool, opt option) response {
	s.t.Helper()
	body, _ := json.Marshal(map[string]bool{"automatic": on})
	return s.do(http.MethodPut, "/api/v1/upgrade/automatic", string(body), opt)
}

// runnerEnds is the root runner done with the Upgrade asked for: it leaves
// its result, started now, and clears the request.
func (s *seam) runnerEnds(ok bool) {
	s.t.Helper()
	to := s.requestedUpgrade()
	if to == "" {
		s.t.Fatal("no Upgrade asked for")
	}
	now := s.clock.Now().UTC()
	result := service.UpgradeResult{StartedAt: now, EndedAt: now, From: "v1.2.0", To: to, OK: ok}
	if !ok {
		result.Error, result.Step = "the installer exited 1", "Installing packages"
	}
	s.upgrader.WriteResult(result)
	s.upgrader.DropRequest()
}

func TestAutomaticUpgradesAreOffUntilTheAdminTurnsThemOn(t *testing.T) {
	s := newSeam(t)
	if got := decode[automaticState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.Automatic {
		t.Fatalf("at first, the Upgrade state = %+v, want automatic off", got)
	}

	for name, opt := range map[string]option{"the Admin Token": withToken(adminToken), "a session": withSession(s.signedIn())} {
		for _, on := range []bool{false, true} {
			got := s.setAutomaticUpgrades(on, opt)
			if got.status != http.StatusOK || decode[automaticState](t, got).Automatic != on {
				t.Errorf("with %s, PUT automatic %v = %d %s, want 200 automatic %v", name, on, got.status, got.body, on)
			}
		}
	}
	if got := s.setAutomaticUpgrades(true, withToken("wrong")); got.status != http.StatusUnauthorized {
		t.Errorf("without a credential, PUT automatic = %d, want 401", got.status)
	}

	s.restart()

	if got := decode[automaticState](t, s.get("/api/v1/upgrade", withToken(adminToken))); !got.Automatic {
		t.Errorf("after a restart, the Upgrade state = %+v, want automatic still on", got)
	}
}

func TestWithAutomaticUpgradesOffTheDailyCheckOnlyChecks(t *testing.T) {
	s := newSeam(t)
	s.github.publish("v1.3.0")

	tick(s.releaseTicks)

	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("the runner was asked for %q, want no request", req)
	}
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.Latest != "v1.3.0" || got.State != "idle" {
		t.Errorf("the Upgrade state = %+v, want v1.3.0 found, idle", got)
	}
}

func TestWithAutomaticUpgradesOnTheDailyCheckUpgradesToTheNewestRelease(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.2.0")

	tick(s.releaseTicks)

	if req := s.requestedUpgrade(); req != "" {
		t.Fatalf("up to date, the runner was asked for %q, want no request", req)
	}

	s.github.publish("v1.5.0") // skipping v1.3.0 and v1.4.0
	tick(s.releaseTicks)

	if req := s.requestedUpgrade(); req != "v1.5.0" {
		t.Errorf("the runner was asked for %q, want the newest, v1.5.0", req)
	}
	if got := decode[upgradeState](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.State != "running" {
		t.Errorf("the Upgrade state = %+v, want running", got)
	}
}

func TestADevelopmentBuildDoesntUpgradeAutomatically(t *testing.T) {
	s := newSeam(t, withVersion("(devel)"))
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")

	tick(s.releaseTicks)

	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("the runner was asked for %q, want no request", req)
	}
}

func TestAFailedAutomaticUpgradeNotifiesOnTheNextStart(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	hook := s.webhookAt("chat.example.test")
	s.setWebhook("https://chat.example.test/hooks/pantalan")
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")
	tick(s.releaseTicks)
	s.clock.advance(time.Minute)
	s.runnerEnds(false)

	s.restart()

	n := s.onlyNotification("after a failed automatic Upgrade")
	if n.Kind != "upgrade_failed" || n.Message != "Automatic Upgrades suspended. The Upgrade from v1.2.0 to v1.3.0 failed at Installing packages: the installer exited 1" {
		t.Errorf("Notification = %+v, want an upgrade_failed to v1.3.0, saying where and why", n)
	}
	if sent := hook.nextCall(t).body.(map[string]any); sent["kind"] != "upgrade_failed" {
		t.Errorf("the webhook got %v, want the upgrade_failed", sent)
	}

	s.clock.advance(2 * time.Hour)
	s.restart()

	s.onlyNotification("after another start, the same failed Upgrade")
}

func TestAFailedAutomaticUpgradeNotifiesOnTheCheckWhenPantalanStayedUp(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")
	checking, resume := make(chan struct{}), make(chan struct{})
	checks := 0
	s.github.beforeLatest = func(ctx context.Context) {
		checks++
		if checks == 2 {
			close(checking)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	}
	tick(s.releaseTicks)
	<-checking
	s.runnerEnds(false)
	close(resume)

	tick(s.releaseTicks)

	if n := s.onlyNotification("after the check read the failed automatic Upgrade"); n.Kind != "upgrade_failed" {
		t.Errorf("Notification = %+v, want an upgrade_failed", n)
	}
	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("the runner was asked for %q despite suspension", req)
	}
	s.restart()
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "" {
		t.Fatalf("the next daily check requested %q after restart", req)
	}
	before := s.get("/api/v1/upgrade", withToken(adminToken))
	if !strings.Contains(before.body, "the installer exited 1") || !strings.Contains(before.body, `"suspended_reason"`) {
		t.Fatalf("suspension reason not shown: %s", before.body)
	}
	s.onlyNotification("the same suspension after restart")
	const resumePath = "/api/v1/upgrade/automatic/resume"
	if got := s.do(http.MethodPost, resumePath, "", withToken("wrong")); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated resumption = %d %s", got.status, got.body)
	}
	if got := s.setAutomaticUpgrades(true, withToken(adminToken)); got.status != http.StatusConflict {
		t.Fatalf("setting automatic bypassed resumption: %d %s", got.status, got.body)
	}
	session := withSession(s.signedIn())
	if got := s.do(http.MethodPost, resumePath, `{"reason":"a different failure"}`, session); got.status != http.StatusConflict {
		t.Fatalf("resumption for stale reason = %d %s", got.status, got.body)
	}
	body := `{"reason":"The Upgrade from v1.2.0 to v1.3.0 failed at Installing packages: the installer exited 1"}`
	if got := s.do(http.MethodPost, resumePath, body, session); got.status != http.StatusAccepted {
		t.Fatalf("Admin resumption = %d %s", got.status, got.body)
	}
	tick(s.releaseTicks)
	if req := s.requestedUpgrade(); req != "v1.3.0" {
		t.Fatalf("after resumption next daily check requested %q", req)
	}
}

// The installer restarts Pantalan while the root runner still runs, so
// the request is there when Pantalan starts: how the Upgrade ended is read
// once the runner clears it.
func TestAFailedAutomaticUpgradeNotifiesOnceTheRunnerEndsAfterTheRestart(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")
	tick(s.releaseTicks)
	s.clock.advance(time.Minute)

	s.restart()
	s.wantNoNotification("while the root runner still runs")
	s.runnerEnds(false)
	tick(s.upgradePollTicks)

	if n := s.onlyNotification("after the runner ended"); n.Kind != "upgrade_failed" {
		t.Errorf("Notification = %+v, want an upgrade_failed", n)
	}
}

func TestAFailedSSHUpgradeSuspensionNotifiesOnThePoll(t *testing.T) {
	s := newSeam(t)
	const reason = "The Upgrade from v1.2.0 to v1.3.0 failed at Installing packages: the installer exited 1"
	// The SSH installer writes a suspension without a Dashboard request or automatic marker.
	s.upgrader.mu.Lock()
	s.upgrader.suspended = reason
	s.upgrader.mu.Unlock()
	s.wantNoNotification("before the poll")

	tick(s.upgradePollTicks)

	n := s.onlyNotification("after polling for a suspension")
	if n.Kind != "upgrade_failed" || n.Message != "Automatic Upgrades suspended. "+reason {
		t.Errorf("Notification = %+v, want an upgrade_failed with the SSH failure reason", n)
	}
}

// A request the root runner never ends (its path unit isn't running, or
// systemd killed it at its 30-minute timeout) doesn't hold Pantalan up:
// past that timeout it is dropped, and the Upgrade recorded as failed.
func TestARequestTheRootRunnerNeverEndsGoesStale(t *testing.T) {
	s := newSeam(t)
	s.findRelease("v1.3.0")
	id := s.runningDatabaseID("main")
	if got := s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("POST /api/v1/upgrade = %d %s, want 202", got.status, got.body)
	}
	s.clock.advance(30*time.Minute - time.Second)
	if got := decode[lastUpgrade](t, s.get("/api/v1/upgrade", withToken(adminToken))); got.State != "running" || got.LastUpgrade != nil {
		t.Fatalf("just before 30 minutes, the Upgrade state = %+v, want running with no result", got)
	}
	s.clock.advance(time.Second)

	got := decode[lastUpgrade](t, s.get("/api/v1/upgrade", withToken(adminToken)))

	if got.State != "idle" || got.LastUpgrade == nil || got.LastUpgrade.OK || got.LastUpgrade.To != "v1.3.0" || !strings.Contains(got.LastUpgrade.Error, "30 minutes") {
		t.Errorf("the Upgrade state = %+v, want idle, the last Upgrade to v1.3.0 failed after 30 minutes", got)
	}
	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("the runner was asked for %q, want the stale request removed", req)
	}
	if got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/backups", "", withToken(adminToken)); got.status != http.StatusCreated {
		t.Errorf("POST a Backup after the stale request = %d %s, want 201", got.status, got.body)
	}
}

func TestAnAutomaticUpgradeThatWorkedNotifiesNoOne(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")
	tick(s.releaseTicks)
	s.runnerEnds(true)

	s.restart()
	tick(s.releaseTicks)

	s.wantNoNotification("after an automatic Upgrade that worked")
}

func TestAFailedUpgradeTheAdminStartedNotifiesOnTheNextStart(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.setAutomaticUpgrades(true, withToken(adminToken))
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	s.do(http.MethodPost, "/api/v1/upgrade", "", withToken(adminToken))
	s.runnerEnds(false)

	s.restart()
	if n := s.onlyNotification("after a failed Upgrade the Admin started"); n.Kind != "upgrade_failed" {
		t.Errorf("Notification = %+v, want an upgrade_failed", n)
	}

	tick(s.releaseTicks)
	s.onlyNotification("after the daily check read the same suspension")
	if req := s.requestedUpgrade(); req != "" {
		t.Errorf("the runner was asked for %q despite suspension", req)
	}
}
