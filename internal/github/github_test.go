package github_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/github"
	"github.com/pantalan/pantalan/internal/service"
)

// A local server stands in for api.github.com.
func newClient(t *testing.T, handler http.HandlerFunc) *github.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := github.New()
	c.API = srv.URL
	c.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return c
}

func TestConvertManifestReturnsTheAppGitHubCreated(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app-manifests/the-code/conversions" {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42,"slug":"pantalan-node-abcd","html_url":"https://github.com/apps/pantalan-node-abcd",
			"owner":{"login":"acme","type":"Organization"},"pem":"PEM","webhook_secret":"whsec","client_secret":"cs"}`))
	})

	app, err := c.ConvertManifest(t.Context(), "the-code")
	if err != nil {
		t.Fatal(err)
	}
	want := service.GitHubApp{
		ID: 42, URL: "https://github.com/apps/pantalan-node-abcd", AccountName: "acme",
		AccountType: "Organization", PrivateKey: "PEM", WebhookSecret: "whsec",
	}
	if app != want {
		t.Errorf("app = %+v, want %+v", app, want)
	}
}

func TestFindInstallationAsksAsTheAppWithAJWTItsKeySigned(t *testing.T) {
	key, keyPEM := newKey(t)
	installations := `[{"id":7,"html_url":"https://github.com/settings/installations/7"}]`
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations" {
			http.NotFound(w, r)
			return
		}
		if err := checkJWT(&key.PublicKey, r.Header.Get("Authorization"), "42", 1_800_000_000); err != nil {
			http.Error(w, `{"message":"`+err.Error()+`"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(installations))
	})

	inst, err := c.FindInstallation(t.Context(), 42, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	if inst != (service.GitHubInstallation{ID: 7, URL: "https://github.com/settings/installations/7"}) {
		t.Errorf("installation = %+v", inst)
	}

	installations = "[]"
	if _, err := c.FindInstallation(t.Context(), 42, keyPEM); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("not installed: err = %v, want domain.ErrNotFound", err)
	}
}

func TestAGitHubErrorSaysOnlyTheMethodPathStatusAndMessage(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}`))
	})

	_, err := c.ConvertManifest(t.Context(), "gone")

	if !errors.Is(err, service.ErrGitHub) {
		t.Errorf("err = %v, want it to wrap service.ErrGitHub", err)
	}
	if want := "github: POST /app-manifests/gone/conversions: 404 Not Found"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestInstallationTokenIsMintedAsTheAppForTheInstallation(t *testing.T) {
	key, keyPEM := newKey(t)
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app/installations/7/access_tokens" {
			http.NotFound(w, r)
			return
		}
		if err := checkJWT(&key.PublicKey, r.Header.Get("Authorization"), "42", 1_800_000_000); err != nil {
			http.Error(w, `{"message":"`+err.Error()+`"}`, http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_abc","expires_at":"2027-01-15T09:00:00Z"}`))
	})

	token, err := c.InstallationToken(t.Context(), 42, keyPEM, 7)
	if err != nil {
		t.Fatal(err)
	}
	if token != "ghs_abc" {
		t.Errorf("token = %q, want ghs_abc", token)
	}
}

func TestATokenForAnInstallationGitHubDoesNotKnowIsNotFound(t *testing.T) {
	_, keyPEM := newKey(t)
	c := newClient(t, http.NotFound)

	_, err := c.InstallationToken(t.Context(), 42, keyPEM, 7)

	if !errors.Is(err, domain.ErrNotFound) || !errors.Is(err, service.ErrGitHub) {
		t.Errorf("err = %v, want it to wrap domain.ErrNotFound and service.ErrGitHub", err)
	}
}

func TestSetWebhookPointsTheAppsHookAtTheURLVerifyingTLSOnlyWhenAsked(t *testing.T) {
	for verify, insecure := range map[bool]string{false: "1", true: "0"} {
		key, keyPEM := newKey(t)
		var got map[string]any
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch || r.URL.Path != "/app/hook/config" {
				http.NotFound(w, r)
				return
			}
			if err := checkJWT(&key.PublicKey, r.Header.Get("Authorization"), "42", 1_800_000_000); err != nil {
				http.Error(w, `{"message":"`+err.Error()+`"}`, http.StatusUnauthorized)
				return
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				http.Error(w, `{"message":"not JSON"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"url":"https://example.test/webhooks/github","content_type":"json","insecure_ssl":"1"}`))
		})

		err := c.SetWebhook(t.Context(), 42, keyPEM, "https://203.0.113.7:8443/webhooks/github", verify)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"url": "https://203.0.113.7:8443/webhooks/github", "content_type": "json", "insecure_ssl": insecure}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("verify %v: body = %v, want %v", verify, got, want)
		}
	}
}

func TestListRepositoriesReadsEveryPageAsTheInstallation(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/installation/repositories" || r.Header.Get("Authorization") != "Bearer ghs_abc" {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		repos := []string{}
		if n := map[int]int{1: 100, 2: 1}[page]; r.URL.Query().Get("per_page") == "100" {
			for i := range n {
				repos = append(repos, fmt.Sprintf(`{"full_name":"acme/r%d-%d","html_url":"https://github.com/acme/r%d-%d","default_branch":"main","private":true}`, page, i, page, i))
			}
		}
		_, _ = fmt.Fprintf(w, `{"total_count":101,"repositories":[%s]}`, strings.Join(repos, ","))
	})

	repos, err := c.ListRepositories(t.Context(), "ghs_abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 101 {
		t.Fatalf("%d repos, want 101 from two pages", len(repos))
	}
	if want := (domain.GitHubRepository{FullName: "acme/r2-0", URL: "https://github.com/acme/r2-0", DefaultBranch: "main", Private: true}); repos[100] != want {
		t.Errorf("last repo = %+v, want %+v", repos[100], want)
	}
}

func TestListBranchesReadsEveryPageAsTheInstallation(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/shop/branches" || r.Header.Get("Authorization") != "Bearer ghs_abc" {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		branches := []string{}
		if n := map[int]int{1: 100, 2: 3}[page]; r.URL.Query().Get("per_page") == "100" {
			for i := range n {
				branches = append(branches, fmt.Sprintf(`{"name":"b%d-%d","protected":false}`, page, i))
			}
		}
		_, _ = fmt.Fprintf(w, `[%s]`, strings.Join(branches, ","))
	})

	branches, err := c.ListBranches(t.Context(), "ghs_abc", "acme", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 103 || branches[102] != (domain.GitHubBranch{Name: "b2-2"}) {
		t.Errorf("%d branches, last %+v, want 103 from two pages, the last b2-2", len(branches), branches[len(branches)-1])
	}
}

func newKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

// checkJWT checks auth is "Bearer <RS256 JWT>" signed by pub, issued by
// iss, valid at now.
func checkJWT(pub *rsa.PublicKey, auth, iss string, now int64) error {
	token, ok := strings.CutPrefix(auth, "Bearer ")
	parts := strings.Split(token, ".")
	if !ok || len(parts) != 3 {
		return errors.New("not a bearer JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return err
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var claims struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return err
	}
	if claims.Iss != iss || claims.Iat > now || claims.Exp <= now || claims.Exp-claims.Iat > 600 {
		return errors.New("bad claims " + string(payload))
	}
	return nil
}

func TestPublishedReleasesReadStablePoliciesWithoutACredential(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected request", http.StatusTeapot)
			return
		}
		switch r.URL.Path {
		case "/repos/jimcru21/pantalan/releases":
			_, _ = fmt.Fprintf(w, `[
			  {"tag_name":"v1.3.0","draft":true},
			  {"tag_name":"v1.2.0","prerelease":true},
			  {"tag_name":"v1.1.1","assets":[{"name":"upgrade-path","browser_download_url":"http://%[1]s/malformed"}]},
			  {"tag_name":"v1.1.0","assets":[{"name":"upgrade-path","browser_download_url":"http://%[1]s/missing"}]},
			  {"tag_name":"v1.0.0","assets":[{"name":"upgrade-path","browser_download_url":"http://%[1]s/policy"}]},
			  {"tag_name":"v0.9.4","assets":[{"name":"upgrade-path","browser_download_url":"http://%[1]s/bootstrap"}]},
			  {"tag_name":"v0.8.0"}]`, r.Host)
		case "/policy":
			_, _ = fmt.Fprint(w, "v1.0.0 v0.9.4 v0.9.4\n")
		case "/malformed":
			_, _ = fmt.Fprint(w, "v99.0.0 v0.9.4 v0.8.0\n")
		case "/bootstrap":
			_, _ = fmt.Fprint(w, "v0.9.4 v0.9.4 v0.8.0\n")
		default:
			http.NotFound(w, r)
		}
	})

	releases, err := c.PublishedReleases(t.Context(), "v0.8.0")
	if err != nil || len(releases) != 5 ||
		!releases[0].PolicyUnavailable || len(releases[0].From) != 0 ||
		!releases[1].PolicyUnavailable || len(releases[1].From) != 0 ||
		releases[2].Tag != "v1.0.0" || releases[2].Bootstrap || releases[2].PolicyUnavailable ||
		strings.Join(releases[2].From, " ") != "v0.9.4" || releases[3].Tag != "v0.9.4" || !releases[3].Bootstrap ||
		strings.Join(releases[3].From, " ") != "v0.8.0" || releases[4].Tag != "v0.8.0" || len(releases[4].From) != 0 {
		t.Errorf("PublishedReleases = %+v, %v; want bootstrap v0.9.4 on the supported path from v0.8.0 to v1.0.0", releases, err)
	}
}
