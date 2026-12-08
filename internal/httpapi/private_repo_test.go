package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// appOn creates an App named name, in the seam's Project, whose
// repository is repoURL, and returns its ID.
func (s *seam) appOn(name, repoURL string) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":%q,"branch":"main","domain":"%s.example.test","port":8080}`,
		s.project(), name, repoURL, name)
	got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create App %s = %d %q, want 201", name, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

// deployed deploys the App's branch and runs the Deployment, returning
// its ID and how it ended: its status and error.
func (s *seam) deployed(appID string) (id, status, failure string) {
	s.t.Helper()
	id = s.deploy(appID, "")
	s.runQueued()
	got := s.get("/api/v1/apps/"+appID+"/deployments/"+id, withToken(adminToken))
	failure, _ = field(s.t, got, "error").(string)
	return id, field(s.t, got, "status").(string), failure
}

func TestAGitHubRepoWhoseOwnerHasAnInstalledConnectionIsFetchedWithAFreshToken(t *testing.T) {
	s := newSeam(t)
	s.github.install(aliceApp.ID, 7, "https://github.com/settings/installations/7")
	s.connect(withToken(adminToken), aliceApp)
	s.source.private("https://github.com/alice/api")
	app := s.appOn("api", "https://github.com/Alice/api.git")

	var tokens []string
	for range 2 {
		id, status, failure := s.deployed(app)
		if status != "live" {
			t.Fatalf("deployment = %s %q, want live", status, failure)
		}
		token := s.source.lastToken()
		if !strings.HasPrefix(token, "installation-7-") {
			t.Errorf("fetched with token %q, want one of installation 7", token)
		}
		if log := s.plainLog(app, id); strings.Contains(log, token) {
			t.Errorf("the Deployment Log shows the token: %q", log)
		}
		tokens = append(tokens, token)
	}
	if tokens[0] == tokens[1] {
		t.Errorf("both Deployments fetched with token %q, want a fresh one each", tokens[0])
	}
}

func TestAStaleOrUnseenInstallationIsLookedUpAgainSavedAndUsedOnEveryPath(t *testing.T) {
	for _, setup := range []struct {
		desc   string
		before int64 // the installation when connecting; 0: none yet
	}{{"stale", 7}, {"installed since connecting", 0}} {
		for _, tc := range []struct {
			desc string
			use  func(s *seam, conn connection) error
		}{
			{"deploying", func(s *seam, _ connection) error {
				s.source.private("https://github.com/alice/api")
				if _, status, failure := s.deployed(s.appOn("api", "https://github.com/alice/api.git")); status != "live" {
					return fmt.Errorf("deployment = %s %q, want live", status, failure)
				}
				if token := s.source.lastToken(); !strings.HasPrefix(token, "installation-8-") {
					return fmt.Errorf("fetched with token %q, want one of installation 8", token)
				}
				return nil
			}},
			{"listing repositories", func(s *seam, conn connection) error {
				if got := s.get("/api/v1/github-connections/"+conn.ID+"/repositories", withToken(adminToken)); got.status != http.StatusOK {
					return fmt.Errorf("repositories = %d %q, want 200", got.status, got.body)
				}
				return nil
			}},
		} {
			t.Run(setup.desc+"/"+tc.desc, func(t *testing.T) {
				s := newSeam(t)
				if setup.before != 0 {
					s.github.install(aliceApp.ID, setup.before, "https://github.com/settings/installations/7")
				}
				conn := s.connect(withToken(adminToken), aliceApp)
				s.github.install(aliceApp.ID, 8, "https://github.com/settings/installations/8") // reinstalled on GitHub

				if err := tc.use(s, conn); err != nil {
					t.Fatal(err)
				}
				s.github.fail("GET /app/installations: 503 Service Unavailable") // so the list shows what is saved
				if c := s.connections(); c[0].InstallationID != 8 {
					t.Errorf("saved installation = %d, want 8", c[0].InstallationID)
				}
			})
		}
	}
}

func TestOtherReposAreFetchedWithoutAToken(t *testing.T) {
	s := newSeam(t)
	s.github.install(aliceApp.ID, 7, "https://github.com/settings/installations/7")
	s.connect(withToken(adminToken), aliceApp)
	bobApp := aliceApp
	bobApp.ID, bobApp.AccountName = 102, "bob" // connected, never installed
	s.connect(withToken(adminToken), bobApp)

	for name, repo := range map[string]string{
		"another host":                        "https://example.test/alice/api.git",
		"an owner with no Connection":         "https://github.com/carol/api",
		"an owner whose App is not installed": "https://github.com/bob/api",
	} {
		t.Run(name, func(t *testing.T) {
			app := s.appOn(strings.ReplaceAll(name, " ", "-"), repo)
			if _, status, failure := s.deployed(app); status != "live" {
				t.Fatalf("deployment = %s %q, want live", status, failure)
			}
			if token := s.source.lastToken(); token != "" {
				t.Errorf("fetched with token %q, want none", token)
			}
		})
	}
}

func TestAGitHubRepoThatCannotBeReadFailsNamingTheRepo(t *testing.T) {
	s := newSeam(t)
	s.source.private("https://github.com/alice/api")
	app := s.appOn("api", "https://github.com/alice/api.git")

	_, status, failure := s.deployed(app)

	if status != "failed" || !strings.Contains(failure, "no GitHub Connection can read alice/api") {
		t.Errorf("deployment = %s %q, want failed saying no GitHub Connection can read alice/api", status, failure)
	}
}

func TestAnSSHGitHubAddressIsRefusedWithItsHTTPSForm(t *testing.T) {
	s := newSeam(t)
	for _, repo := range []string{"git@github.com:alice/api.git", "ssh://git@github.com/alice/api.git"} {
		body := fmt.Sprintf(`{"project_id":%q,"name":"api","repo_url":%q,"domain":"api.example.test"}`, s.project(), repo)

		got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))

		if got.status != http.StatusBadRequest || field(t, got, "field") != "repo_url" {
			t.Fatalf("%s: create = %d %q, want 400 about repo_url", repo, got.status, got.body)
		}
		if msg := field(t, got, "error").(string); !strings.Contains(msg, "https://github.com/alice/api") {
			t.Errorf("%s: error %q, want the https form https://github.com/alice/api", repo, msg)
		}
	}
}
