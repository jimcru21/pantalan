package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/service"
)

// A private Image is pulled with the App's own registry username and
// password. The password is write-only: no response carries it.

// privateImageApp creates an Image App named name pulling image with
// username and password, and returns its ID.
func (s *seam) privateImageApp(name, image, username, password string) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"build_type":"image","image":%q,"registry_username":%q,"registry_password":%q,"domain":"%s.example.test"}`,
		s.project(), name, image, username, password, name)
	got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create private Image App %s = %d %q, want 201", name, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

func TestTheRegistryPasswordIsInNoResponseButTheUsernameIs(t *testing.T) {
	s := newSeam(t)
	const password = "ghp_s3cret-registry-token"
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"api","build_type":"image","image":"ghcr.io/acme/api:1","registry_username":"acme-bot","registry_password":"`+password+`","domain":"api.example.test"}`,
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/apps with credentials = %d %q, want 201", created.status, created.body)
	}
	if got := field(t, created, "registry_username"); got != "acme-bot" {
		t.Errorf("registry_username = %v, want acme-bot", got)
	}
	app := field(t, created, "id").(string)
	s.deployed(app)
	for _, got := range []response{
		created,
		s.get("/api/v1/apps/"+app, withToken(adminToken)),
		s.get("/api/v1/apps", withToken(adminToken)),
		s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken)),
		s.do(http.MethodPut, "/api/v1/apps/"+app,
			`{"project_id":"`+s.project()+`","name":"api","build_type":"image","image":"ghcr.io/acme/api:2","registry_username":"acme-bot","domain":"api.example.test"}`,
			withToken(adminToken)),
	} {
		if strings.Contains(got.body, password) {
			t.Errorf("a response holds the password: %s", got.body)
		}
	}
}

func TestARegistryLoginNeedsBothAUsernameAndAPassword(t *testing.T) {
	body := func(s *seam, credentials string) string {
		return `{"project_id":"` + s.project() + `","name":"api","build_type":"image","image":"ghcr.io/acme/api",` + credentials + `,"domain":"api.example.test"}`
	}
	for name, tc := range map[string]struct{ credentials, field string }{
		"a username alone": {`"registry_username":"acme-bot"`, "registry_password"},
		"a password alone": {`"registry_password":"s3cret"`, "registry_username"},
	} {
		t.Run("create with "+name, func(t *testing.T) {
			s := newSeam(t)
			got := s.do(http.MethodPost, "/api/v1/apps", body(s, tc.credentials), withToken(adminToken))
			if got.status != http.StatusBadRequest || fieldOf(t, got) != tc.field {
				t.Errorf("POST /api/v1/apps = %d %q, want 400 about %s", got.status, got.body, tc.field)
			}
		})
	}
	// An update's empty username clears the login instead (see
	// TestEditingKeepsReplacesOrRemovesTheSavedRegistryLogin).
	t.Run("update with a username alone", func(t *testing.T) {
		s := newSeam(t)
		id := s.imageApp("api", "ghcr.io/acme/api")
		got := s.do(http.MethodPut, "/api/v1/apps/"+id, body(s, `"registry_username":"acme-bot"`), withToken(adminToken))
		if got.status != http.StatusBadRequest || fieldOf(t, got) != "registry_password" {
			t.Errorf("PUT /api/v1/apps/{id} = %d %q, want 400 about registry_password", got.status, got.body)
		}
	})
}

func TestEachPullLogsInWithItsOwnAppsCredentialsOnly(t *testing.T) {
	s := newSeam(t)
	private := s.privateImageApp("api", "ghcr.io/acme/api:1", "acme-bot", "s3cret")
	public := s.imageApp("web", "nginx")

	s.deployed(private)
	s.deployed(public)

	want := []fakePull{
		{ref: "ghcr.io/acme/api:1", login: service.RegistryLogin{Username: "acme-bot", Password: "s3cret"}},
		{ref: "nginx"},
	}
	if got := s.runtime.pullsWithLogins(); !slices.Equal(got, want) {
		t.Errorf("pulls = %+v, want %+v", got, want)
	}
}

func TestEditingKeepsReplacesOrRemovesTheSavedRegistryLogin(t *testing.T) {
	s := newSeam(t)
	app := s.privateImageApp("api", "ghcr.io/acme/api:1", "acme-bot", "first")
	edit := func(credentials string) {
		t.Helper()
		got := s.do(http.MethodPut, "/api/v1/apps/"+app,
			`{"project_id":"`+s.project()+`","name":"api","build_type":"image","image":"ghcr.io/acme/api:1",`+credentials+`"domain":"api.example.test"}`,
			withToken(adminToken))
		if got.status != http.StatusOK {
			t.Fatalf("PUT with %s = %d %q, want 200", credentials, got.status, got.body)
		}
	}
	lastLogin := func() service.RegistryLogin {
		t.Helper()
		s.deployed(app)
		pulls := s.runtime.pullsWithLogins()
		return pulls[len(pulls)-1].login
	}

	edit(`"registry_username":"acme-bot",`)
	if got := lastLogin(); got != (service.RegistryLogin{Username: "acme-bot", Password: "first"}) {
		t.Errorf("after an edit with a blank password the pull logged in as %+v, want the saved password kept", got)
	}
	edit(`"registry_username":"acme-ci","registry_password":"second",`)
	if got := lastLogin(); got != (service.RegistryLogin{Username: "acme-ci", Password: "second"}) {
		t.Errorf("after an edit with a new password the pull logged in as %+v, want the new login", got)
	}
	edit(`"registry_username":"","registry_password":"third",`)
	if got := lastLogin(); got != (service.RegistryLogin{}) {
		t.Errorf("after clearing the username, a password sent, the pull logged in as %+v, want an anonymous pull", got)
	}
	if got := field(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "registry_username"); got != "" {
		t.Errorf("registry_username = %v, want it removed", got)
	}
}

func TestSwitchingAnAppToGitRemovesItsRegistryLogin(t *testing.T) {
	s := newSeam(t)
	app := s.privateImageApp("api", "ghcr.io/acme/api:1", "acme-bot", "s3cret")

	toGit := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"api","repo_url":"https://example.test/acme/api.git","registry_username":"acme-bot","domain":"api.example.test"}`,
		withToken(adminToken))
	if toGit.status != http.StatusOK || field(t, toGit, "registry_username") != "" {
		t.Fatalf("PUT to git = %d %q, want 200 with no registry_username", toGit.status, toGit.body)
	}
	// Back to the Image with the username alone: no password was kept to reuse.
	back := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"api","build_type":"image","image":"ghcr.io/acme/api:1","registry_username":"acme-bot","domain":"api.example.test"}`,
		withToken(adminToken))
	if back.status != http.StatusBadRequest || fieldOf(t, back) != "registry_password" {
		t.Errorf("PUT back to the Image without a password = %d %q, want 400 about registry_password", back.status, back.body)
	}
}

func TestARollbackLogsInOnlyToTheRegistryOfTheAppsCurrentImage(t *testing.T) {
	login := service.RegistryLogin{Username: "acme-ci", Password: "second"}
	toPrivateImage := func(image string) func(s *seam, app string) {
		return func(s *seam, app string) {
			got := s.do(http.MethodPut, "/api/v1/apps/"+app,
				`{"project_id":"`+s.project()+`","name":"api","build_type":"image","image":"`+image+`","registry_username":"acme-ci","registry_password":"second","domain":"api.example.test"}`,
				withToken(adminToken))
			if got.status != http.StatusOK {
				s.t.Fatalf("PUT to %s = %d %q, want 200", image, got.status, got.body)
			}
		}
	}
	for name, tc := range map[string]struct {
		earlier string
		change  func(s *seam, app string)
		want    service.RegistryLogin
	}{
		"the same registry":                 {"ghcr.io/acme/api:1", toPrivateImage("ghcr.io/acme/other:2"), login},
		"another registry":                  {"ghcr.io/acme/api:1", toPrivateImage("registry.example.test/acme/api:2"), service.RegistryLogin{}},
		"Docker Hub, the earlier on GHCR":   {"ghcr.io/acme/api:1", toPrivateImage("acme/api:2"), service.RegistryLogin{}},
		"GHCR, the earlier on Docker Hub":   {"acme/api:1", toPrivateImage("ghcr.io/acme/api:2"), service.RegistryLogin{}},
		"Docker Hub, the earlier there too": {"acme/api:1", toPrivateImage("acme/other:2"), login},
		"git":                               {"ghcr.io/acme/api:1", func(s *seam, app string) { s.toGit(app) }, service.RegistryLogin{}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			app := s.imageApp("api", tc.earlier)
			earlier, _, _ := s.deployed(app)
			tc.change(s, app)

			decodeDeployment(t, "roll back", s.redeploy(app, earlier, withToken(adminToken)), http.StatusAccepted)
			s.runQueued()

			pulls := s.runtime.pullsWithLogins()
			if got := pulls[len(pulls)-1]; got.login != tc.want {
				t.Errorf("the rollback pulled %s logged in as %+v, want %+v", got.ref, got.login, tc.want)
			}
		})
	}
}
