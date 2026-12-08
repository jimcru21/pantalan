package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

// The Dashboard's own address, as the browser sends it.
const dashboardURL = "https://203.0.113.7:8443"

// manifestOffer is POST /api/v1/github-connections/manifests' answer.
type manifestOffer struct {
	PostURL  string `json:"post_url"`
	State    string `json:"state"`
	Manifest struct {
		Name           string `json:"name"`
		URL            string `json:"url"`
		HookAttributes struct {
			URL    string `json:"url"`
			Active bool   `json:"active"`
		} `json:"hook_attributes"`
		RedirectURL        string            `json:"redirect_url"`
		SetupURL           string            `json:"setup_url"`
		Public             bool              `json:"public"`
		DefaultPermissions map[string]string `json:"default_permissions"`
		DefaultEvents      []string          `json:"default_events"`
	} `json:"manifest"`
}

// connection is one GitHub Connection as the API shows it.
type connection struct {
	ID              string `json:"id"`
	AccountName     string `json:"account_name"`
	AccountType     string `json:"account_type"`
	AppID           int64  `json:"app_id"`
	AppURL          string `json:"app_url"`
	InstallationID  int64  `json:"installation_id"`
	RepositoriesURL string `json:"repositories_url"`
	WebhookURL      string `json:"webhook_url"`
	CreatedAt       string `json:"created_at"`
}

func decode[T any](t *testing.T, got response) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(got.body), &v); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	return v
}

// offer asks for a manifest as cred would, for organization ("" for the
// caller's own account).
func (s *seam) offer(cred option, organization string) manifestOffer {
	s.t.Helper()
	body := fmt.Sprintf(`{"dashboard_url":%q}`, dashboardURL)
	if organization != "" {
		body = fmt.Sprintf(`{"organization":%q,"dashboard_url":%q}`, organization, dashboardURL)
	}
	got := s.do(http.MethodPost, "/api/v1/github-connections/manifests", body, cred)
	if got.status != http.StatusOK {
		s.t.Fatalf("manifest: %d %s", got.status, got.body)
	}
	return decode[manifestOffer](s.t, got)
}

func (s *seam) connectWith(cred option, code, state string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/github-connections", fmt.Sprintf(`{"code":%q,"state":%q}`, code, state), cred)
}

// connect creates on GitHub the App app and connects it, as cred.
func (s *seam) connect(cred option, app service.GitHubApp) connection {
	s.t.Helper()
	code := s.github.created(app)
	got := s.connectWith(cred, code, s.offer(cred, "").State)
	if got.status != http.StatusCreated {
		s.t.Fatalf("connect: %d %s", got.status, got.body)
	}
	return decode[connection](s.t, got)
}

func (s *seam) connections() []connection {
	s.t.Helper()
	got := s.get("/api/v1/github-connections", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("list: %d %s", got.status, got.body)
	}
	return decode[[]connection](s.t, got)
}

var aliceApp = service.GitHubApp{
	ID:            101,
	URL:           "https://github.com/apps/pantalan-node-abcd",
	AccountName:   "alice",
	AccountType:   "User",
	PrivateKey:    "-----BEGIN RSA PRIVATE KEY-----\nsecret-key\n-----END RSA PRIVATE KEY-----\n",
	WebhookSecret: "secret-webhook-secret",
}

func TestAManifestAsksForReadOnlyCodeAndPushEventsUnderTheNodesName(t *testing.T) {
	s := newSeam(t)

	got := s.offer(withToken(adminToken), "")

	m := got.Manifest
	if !regexp.MustCompile(`^pantalan-node-[a-z0-9]{4}$`).MatchString(m.Name) {
		t.Errorf("name = %q, want pantalan-node-<4 random characters>", m.Name)
	}
	if want := map[string]string{"contents": "read", "metadata": "read"}; fmt.Sprint(m.DefaultPermissions) != fmt.Sprint(want) {
		t.Errorf("permissions = %v, want %v", m.DefaultPermissions, want)
	}
	if fmt.Sprint(m.DefaultEvents) != "[push]" {
		t.Errorf("events = %v, want [push]", m.DefaultEvents)
	}
	if m.Public {
		t.Error("the App is public, want private")
	}
	if m.HookAttributes.URL != dashboardURL+"/webhooks/github" || !m.HookAttributes.Active {
		t.Errorf("hook = %+v, want active at %s/webhooks/github", m.HookAttributes, dashboardURL)
	}
	if m.RedirectURL != dashboardURL+"/github-connections/created" || m.SetupURL != dashboardURL+"/github-connections" || m.URL != dashboardURL {
		t.Errorf("redirect %q, setup %q, url %q", m.RedirectURL, m.SetupURL, m.URL)
	}
	if got.State == "" || got.PostURL != "https://github.com/settings/apps/new?state="+got.State {
		t.Errorf("post_url = %q, state %q", got.PostURL, got.State)
	}
	again := s.offer(withToken(adminToken), "")
	if again.State == got.State || again.Manifest.Name == m.Name {
		t.Errorf("two manifests share state %q or name %q", got.State, m.Name)
	}
}

func TestAManifestForAnOrganizationPostsToTheOrganizationsSettings(t *testing.T) {
	s := newSeam(t)

	got := s.offer(withToken(adminToken), "acme-inc")

	if want := "https://github.com/organizations/acme-inc/settings/apps/new?state=" + got.State; got.PostURL != want {
		t.Errorf("post_url = %q, want %q", got.PostURL, want)
	}
}

func TestAManifestRequestNamesItsBadField(t *testing.T) {
	s := newSeam(t)
	for _, tt := range []struct{ body, field string }{
		{`{"dashboard_url":""}`, "dashboard_url"},
		{`{"dashboard_url":"http://203.0.113.7:8443"}`, "dashboard_url"},
		{`{"dashboard_url":"https://203.0.113.7:8443/somewhere"}`, "dashboard_url"},
		{`{"dashboard_url":"https://203.0.113.7:8443","organization":"acme/../x"}`, "organization"},
	} {
		got := s.do(http.MethodPost, "/api/v1/github-connections/manifests", tt.body, withToken(adminToken))
		if got.status != http.StatusBadRequest || field(t, got, "field") != tt.field {
			t.Errorf("%s: %d %s, want 400 on %s", tt.body, got.status, got.body, tt.field)
		}
	}
}

func TestConnectingSavesTheConnectionNotInstalledYetWithoutItsSecrets(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())

	got := s.connectWith(session, s.github.created(aliceApp), s.offer(session, "").State)

	if got.status != http.StatusCreated {
		t.Fatalf("connect: %d %s", got.status, got.body)
	}
	list := s.get("/api/v1/github-connections", session)
	for name, body := range map[string]string{"POST": got.body, "GET": list.body} {
		if strings.Contains(body, "secret") || strings.Contains(body, "PRIVATE KEY") {
			t.Errorf("%s answer shows a secret: %s", name, body)
		}
	}
	conns := decode[[]connection](t, list)
	if len(conns) != 1 {
		t.Fatalf("connections = %+v, want one", conns)
	}
	c := conns[0]
	if c.AccountName != "alice" || c.AccountType != "User" || c.AppID != 101 || c.AppURL != aliceApp.URL || c.CreatedAt != "2026-01-02T03:04:05Z" {
		t.Errorf("connection = %+v", c)
	}
	if c.InstallationID != 0 || c.RepositoriesURL != aliceApp.URL+"/installations/new" {
		t.Errorf("not installed yet, but installation %d and repositories at %q", c.InstallationID, c.RepositoriesURL)
	}
}

func TestTheInstallationIsAskedFromGitHubAndHealsWhenGone(t *testing.T) {
	s := newSeam(t)
	s.connect(withToken(adminToken), aliceApp)

	s.github.install(aliceApp.ID, 7, "https://github.com/settings/installations/7")
	if c := s.connections()[0]; c.InstallationID != 7 || c.RepositoriesURL != "https://github.com/settings/installations/7" {
		t.Errorf("after installing: %+v", c)
	}

	s.github.uninstall(aliceApp.ID)
	if c := s.connections()[0]; c.InstallationID != 0 || c.RepositoriesURL != aliceApp.URL+"/installations/new" {
		t.Errorf("after uninstalling: %+v", c)
	}

	s.github.install(aliceApp.ID, 8, "https://github.com/settings/installations/8")
	s.connections()
	s.github.fail("GET /app/installations: 503 Service Unavailable")
	if c := s.connections(); len(c) != 1 || c[0].InstallationID != 8 {
		t.Errorf("with GitHub down: %+v, want the Connection as last seen", c)
	}
}

func TestTheStateIsSingleUseBoundToItsCallerAndLastsAnHour(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	token := withToken(adminToken)

	t.Run("used twice", func(t *testing.T) {
		state := s.offer(session, "").State
		if got := s.connectWith(session, s.github.created(aliceApp), state); got.status != http.StatusCreated {
			t.Fatalf("first use: %d %s", got.status, got.body)
		}
		got := s.connectWith(session, s.github.created(aliceApp), state)
		if got.status != http.StatusBadRequest || field(t, got, "field") != "state" {
			t.Errorf("second use: %d %s, want 400 on state", got.status, got.body)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		got := s.connectWith(session, s.github.created(aliceApp), "made-up")
		if got.status != http.StatusBadRequest || field(t, got, "field") != "state" {
			t.Errorf("%d %s, want 400 on state", got.status, got.body)
		}
	})
	t.Run("another caller", func(t *testing.T) {
		state := s.offer(token, "").State
		if got := s.connectWith(session, s.github.created(aliceApp), state); got.status != http.StatusBadRequest {
			t.Errorf("token's state with a session: %d %s, want 400", got.status, got.body)
		}
		state = s.offer(session, "").State
		if got := s.connectWith(token, s.github.created(aliceApp), state); got.status != http.StatusBadRequest {
			t.Errorf("session's state with the token: %d %s, want 400", got.status, got.body)
		}
	})
	t.Run("the Admin Token's own", func(t *testing.T) {
		if got := s.connectWith(token, s.github.created(aliceApp), s.offer(token, "").State); got.status != http.StatusCreated {
			t.Errorf("%d %s, want 201", got.status, got.body)
		}
	})
	t.Run("an hour old", func(t *testing.T) {
		state := s.offer(token, "").State // a session idle for an hour has ended
		s.clock.advance(time.Hour)
		got := s.connectWith(token, s.github.created(aliceApp), state)
		if got.status != http.StatusBadRequest || field(t, got, "field") != "state" {
			t.Errorf("%d %s, want 400 on state", got.status, got.body)
		}
	})
}

func TestConnectingAnAccountAgainReplacesItsConnection(t *testing.T) {
	s := newSeam(t)
	bob := aliceApp
	bob.ID, bob.AccountName = 200, "bob"
	s.connect(withToken(adminToken), aliceApp)
	s.connect(withToken(adminToken), bob)
	again := aliceApp
	again.ID, again.AccountName = 102, "Alice"

	s.connect(withToken(adminToken), again)

	var ids []int64
	for _, c := range s.connections() {
		ids = append(ids, c.AppID)
	}
	if fmt.Sprint(ids) != "[102 200]" && fmt.Sprint(ids) != "[200 102]" {
		t.Errorf("App IDs = %v, want 102 (replacing 101) and 200", ids)
	}
}

func TestAGitHubFailureAnswers502WithGitHubsMessage(t *testing.T) {
	s := newSeam(t)
	s.github.fail("POST /app-manifests/x/conversions: 404 Not Found")

	got := s.connectWith(withToken(adminToken), "x", s.offer(withToken(adminToken), "").State)

	if got.status != http.StatusBadGateway || !strings.Contains(got.body, "404 Not Found") {
		t.Errorf("%d %s, want 502 with GitHub's answer", got.status, got.body)
	}
}

func TestRemovingAConnectionForgetsIt(t *testing.T) {
	s := newSeam(t)
	c := s.connect(withToken(adminToken), aliceApp)

	if got := s.do(http.MethodDelete, "/api/v1/github-connections/"+c.ID, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", got.status, got.body)
	}
	if got := s.connections(); len(got) != 0 {
		t.Errorf("after delete: %+v", got)
	}
	if got := s.do(http.MethodDelete, "/api/v1/github-connections/"+c.ID, "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("delete again: %d %s, want 404", got.status, got.body)
	}
}

func TestConnectingPointsTheAppsWebhookAtTheDashboardWithoutTLSVerification(t *testing.T) {
	s := newSeam(t)

	c := s.connect(withToken(adminToken), aliceApp)

	if got := s.github.webhook(aliceApp.ID); got != dashboardURL+"/webhooks/github" {
		t.Errorf("App's webhook = %q (TLS verification skipped), want %s/webhooks/github", got, dashboardURL)
	}
	if c.WebhookURL != dashboardURL+"/webhooks/github" {
		t.Errorf("webhook_url = %q", c.WebhookURL)
	}
}

func (s *seam) sendPushesTo(id, dashboard string) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/github-connections/"+id+"/webhook-url", fmt.Sprintf(`{"dashboard_url":%q}`, dashboard), withToken(adminToken))
}

func TestSendingPushesToANewAddressMovesTheAppsWebhook(t *testing.T) {
	s := newSeam(t)
	c := s.connect(withToken(adminToken), aliceApp)

	got := s.sendPushesTo(c.ID, "https://pantalan.example.com")

	if got.status != http.StatusOK || decode[connection](t, got).WebhookURL != "https://pantalan.example.com/webhooks/github" {
		t.Errorf("%d %s, want 200 with the new webhook_url", got.status, got.body)
	}
	if hook := s.github.webhook(aliceApp.ID); hook != "https://pantalan.example.com/webhooks/github" {
		t.Errorf("App's webhook = %q, want the new address without TLS verification", hook)
	}
	if list := s.connections(); list[0].WebhookURL != "https://pantalan.example.com/webhooks/github" {
		t.Errorf("listed webhook_url = %q", list[0].WebhookURL)
	}
}

func TestARefusedWebhookAddressChangesNothing(t *testing.T) {
	s := newSeam(t)
	c := s.connect(withToken(adminToken), aliceApp)
	before := dashboardURL + "/webhooks/github"

	tests := []struct {
		name      string
		id        string
		dashboard string
		github    string // GitHub's failure, if any
		status    int
		field     string
	}{
		{"not https", c.ID, "http://pantalan.example.com", "", http.StatusBadRequest, "dashboard_url"},
		{"with a path", c.ID, "https://pantalan.example.com/x", "", http.StatusBadRequest, "dashboard_url"},
		{"no such Connection", "nope", "https://pantalan.example.com", "", http.StatusNotFound, ""},
		{"GitHub refuses", c.ID, "https://pantalan.example.com", "PATCH /app/hook/config: 503 Service Unavailable", http.StatusBadGateway, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s.github.fail(tt.github)
			got := s.sendPushesTo(tt.id, tt.dashboard)
			s.github.fail("")
			if got.status != tt.status || (tt.field != "" && field(t, got, "field") != tt.field) {
				t.Errorf("%d %s, want %d on %q", got.status, got.body, tt.status, tt.field)
			}
			if hook := s.github.webhook(aliceApp.ID); hook != before {
				t.Errorf("App's webhook = %q, want unchanged", hook)
			}
			if list := s.connections(); list[0].WebhookURL != before {
				t.Errorf("listed webhook_url = %q, want unchanged", list[0].WebhookURL)
			}
		})
	}
}
