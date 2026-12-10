package httpapi_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// App X links to App Y when both are in one Project and one of X's env var
// values addresses Y's Internal name as a hostname (ADR 0007). Links are
// worked out on each read of the App list.

// setEnv replaces the App's env vars with the dotenv text, through the API.
func (s *seam) setEnv(appID, text string) {
	s.t.Helper()
	if got := s.do(http.MethodPut, "/api/v1/apps/"+appID+"/env", envBody(s.t, text), withToken(adminToken)); got.status != http.StatusOK {
		s.t.Fatalf("PUT env of %s = %d %q, want 200", appID, got.status, got.body)
	}
}

// linksOf reads the App list and returns the Links of the App with ID id.
func (s *seam) linksOf(id string) []string {
	s.t.Helper()
	for _, app := range s.listApps(withToken(adminToken)) {
		if app.ID == id {
			return app.Links
		}
	}
	s.t.Fatalf("App %s is not in the App list", id)
	return nil
}

func sorted(ids ...string) []string {
	return slices.Sorted(slices.Values(ids))
}

func TestAnAppLinksToEachAppItsEnvVarsAddressAsAHost(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	api := s.createApp("api")
	redis := s.createApp("redis")
	db := s.createApp("db")
	s.createApp("unused")
	s.setEnv(web, "API_URL=http://api:8080/v1\nCACHE=redis:6379\nDB_HOST=db\n")
	s.setEnv(api, "DATABASE_URL=postgres://shop:secret@db/shop?sslmode=disable\n")

	if got, want := s.linksOf(web), sorted(api, redis, db); !slices.Equal(got, want) {
		t.Errorf("web's links = %v, want api, redis and db %v", got, want)
	}
	if got := s.linksOf(api); !slices.Equal(got, []string{db}) {
		t.Errorf("api's links = %v, want only db %s", got, db)
	}
}

func TestAnAppLinksToADatabaseItsEnvVarsAddressAsAHost(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	db := s.createDatabase("Main DB")
	s.createDatabase("unused")
	s.setEnv(web, "DATABASE_URL=postgresql://shop:secret@main-db:5432/shop\n")

	if got := s.linksOf(web); !slices.Equal(got, []string{db}) {
		t.Errorf("web's links = %v, want only the Database %s", got, db)
	}
}

func TestAnAppLinksWhateverTheCaseOfTheHostname(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	api := s.createApp("api")
	s.setEnv(web, "API_URL=http://API:8080\n")

	if got := s.linksOf(web); !slices.Equal(got, []string{api}) {
		t.Errorf("web's links = %v, want api %s: hostnames ignore case", got, api)
	}
}

func TestAnAppWithNoLinkListsAnEmptyListOfLinks(t *testing.T) {
	s := newSeam(t)
	s.createApp("web")

	if got := s.get("/api/v1/apps", withToken(adminToken)); !strings.Contains(got.body, `"links":[]`) {
		t.Errorf("GET /api/v1/apps = %q, want \"links\":[] for an App with no Link", got.body)
	}
}

func TestNoLinkAcrossProjectsToItselfOrForANameInsideSomethingElse(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	s.createApp("api")
	elsewhere := s.createProject("Elsewhere")
	if got := s.do(http.MethodPost, "/api/v1/apps", `{"project_id":"`+elsewhere+`","name":"cache","repo_url":"https://example.test/acme/cache.git","port":8080}`, withToken(adminToken)); got.status != http.StatusCreated {
		t.Fatalf("POST an App in another Project = %d %q, want 201", got.status, got.body)
	}
	s.setEnv(web, strings.Join([]string{
		"CACHE=cache:6379", // another Project's App
		"SELF=http://web/", // itself
		"WORD=rapid",       // inside a longer word
		"TAIL=apis",        // followed by more of a word
		"PATH_SEGMENT=http://example.test/api/v1",
		"LABEL=http://api.example.test", // a longer hostname's label
		"DASHED=my-api:80",
		"",
	}, "\n"))

	if got := s.linksOf(web); len(got) != 0 {
		t.Errorf("web's links = %v, want none", got)
	}
}

func TestLinksFollowARenameAndAnEnvChange(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	api := s.createApp("api")
	s.setEnv(web, "API=http://api\n")
	if got := s.linksOf(web); !slices.Equal(got, []string{api}) {
		t.Fatalf("web's links = %v, want api %s", got, api)
	}

	if got := s.editApp(api, "api", s.project(), "backend"); got.status != http.StatusOK {
		t.Fatalf("rename api = %d %q, want 200", got.status, got.body)
	}
	if got := s.linksOf(web); len(got) != 0 {
		t.Errorf("web's links after api is renamed backend = %v, want none", got)
	}

	s.setEnv(web, "API=http://backend\n")
	if got := s.linksOf(web); !slices.Equal(got, []string{api}) {
		t.Errorf("web's links after its env names backend = %v, want %s", got, api)
	}
}

func TestTheAppListCarriesNoEnvVarValues(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	s.createApp("db")
	s.setEnv(web, "DATABASE_URL=postgres://u:hunter2@db/x\n")

	if got := s.get("/api/v1/apps", withToken(adminToken)); strings.Contains(got.body, "hunter2") || strings.Contains(got.body, "postgres://") {
		t.Errorf("GET /api/v1/apps = %q, want no env var value in it", got.body)
	}
}
