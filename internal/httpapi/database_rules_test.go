package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestADatabasesSettingsAreCheckedFieldByField(t *testing.T) {
	s := newSeam(t)
	for _, tc := range []struct{ desc, field, value, wantField string }{
		{"no project", "project_id", `""`, "project_id"},
		{"an unknown project", "project_id", `"nope"`, "project_id"},
		{"no name", "name", `" "`, "name"},
		{"a name with no letter or digit", "name", `"!!!"`, "name"},
		{"an Internal name over 63 characters", "name", fmt.Sprintf("%q", strings.Repeat("a", 64)), "name"},
		{"an unknown engine", "engine", `"oracle"`, "engine"},
		{"PostgreSQL 14", "version", `"14"`, "version"},
		{"a minor version", "version", `"17.2"`, "version"},
		{"an unknown size", "size", `"huge"`, "size"},
		{"no username", "username", `""`, "username"},
		{"an uppercase username", "username", `"Shop"`, "username"},
		{"a username starting with a digit", "username", `"1shop"`, "username"},
		{"a username with a dash", "username", `"my-shop"`, "username"},
		{"a username over 63 characters", "username", fmt.Sprintf("%q", strings.Repeat("a", 64)), "username"},
		{"the username root", "username", `"root"`, "username"},
		{"the username postgres", "username", `"postgres"`, "username"},
		{"a username starting pg_", "username", `"pg_shop"`, "username"},
		{"a database name with a quote", "database_name", `"shop'"`, "database_name"},
		{"the database name template1", "database_name", `"template1"`, "database_name"},
		{"the database name mysql", "database_name", `"mysql"`, "database_name"},
		{"no password", "password", `""`, "password"},
		{"a password with a symbol", "password", `"Secret123!"`, "password"},
		{"a password with a space", "password", `"Secret 123"`, "password"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", tc.field, tc.value), withToken(adminToken))
			if got.status != http.StatusBadRequest || field(t, got, "field") != tc.wantField {
				t.Errorf("POST with %s = %d %q, want 400 about %s", tc.desc, got.status, got.body, tc.wantField)
			}
		})
	}
	if got := s.get("/api/v1/databases", withToken(adminToken)); got.body != "[]\n" {
		t.Errorf("GET /api/v1/databases after refusals = %q, want []", got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "username", fmt.Sprintf("%q", "a_"+strings.Repeat("b", 61)), "size", `"small"`), withToken(adminToken)); got.status != http.StatusCreated {
		t.Errorf("POST with a 63-character username and size small = %d %q, want 201", got.status, got.body)
	}
}

func TestAnInternalNameIsUniqueAmongAProjectsAppsAndDatabases(t *testing.T) {
	s := newSeam(t)
	s.createApp("api")
	s.createDatabase("Main DB")
	other := s.createApp("web")
	appBody := func(project, name string) string {
		return fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/x.git","port":8080}`, project, name)
	}
	for _, tc := range []struct{ desc, method, path, body, want string }{
		{"a Database named as an App", http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "API"), "app api"},
		{"a Database named as a Database", http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main_db"), "database Main DB"},
		{"an App named as a Database", http.MethodPost, "/api/v1/apps", appBody(s.project(), "main-db"), "database Main DB"},
		{"an App renamed as a Database", http.MethodPut, "/api/v1/apps/" + other, appBody(s.project(), "Main DB"), "database Main DB"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			got := s.do(tc.method, tc.path, tc.body, withToken(adminToken))
			if got.status != http.StatusConflict || field(t, got, "field") != "name" || !strings.Contains(field(t, got, "error").(string), tc.want) {
				t.Errorf("%s %s = %d %q, want 409 about name naming %s", tc.method, tc.path, got.status, got.body, tc.want)
			}
		})
	}
	elsewhere := s.createProject("Elsewhere")
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(elsewhere, "main-db"), withToken(adminToken)); got.status != http.StatusCreated {
		t.Errorf("POST a Database named main-db in another Project = %d %q, want 201", got.status, got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/apps", appBody(elsewhere, "api"), withToken(adminToken)); got.status != http.StatusCreated {
		t.Errorf("POST an App named api in another Project = %d %q, want 201", got.status, got.body)
	}
}

func TestADatabaseIsStartingUntilItsHealthCheckPassesThenRunning(t *testing.T) {
	s := newSeam(t)
	s.runtime.execAnswers(2, "127.0.0.1:5432 - no response")
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "starting" {
		t.Fatalf("GET while the health check fails = %q, want starting", got.body)
	}
	s.runtime.execAnswers(0, "127.0.0.1:5432 - accepting connections")
	s.clock.advance(time.Second)
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "error") != nil {
		t.Errorf("GET once the health check passes = %q, want running with no error", got.body)
	}
}

func TestADatabaseWhoseContainerStopsWhileStartingIsFailedWithItsLastLogLines(t *testing.T) {
	s := newSeam(t)
	s.runtime.crashSaying("initdb: error: could not change permissions of directory\n")
	got := s.waitForDatabase(s.createDatabase("main"))
	if field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "initdb: error: could not change permissions") {
		t.Errorf("GET a Database whose container crashed = %q, want failed with its log lines", got.body)
	}
}

func TestADatabaseWhoseHealthCheckNeverPassesFailsAfterTwoMinutes(t *testing.T) {
	s := newSeam(t)
	s.runtime.execAnswers(1, "127.0.0.1:5432 - rejecting connections")
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)
	s.clock.advance(119 * time.Second)
	s.clock.waitForTimer(t)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "starting" {
		t.Fatalf("GET after 1m59s = %q, want starting", got.body)
	}
	s.clock.advance(time.Second)
	if got := s.waitForDatabase(id); field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "2m0s") {
		t.Errorf("GET after 2m = %q, want failed, the health check not passing within 2m0s", got.body)
	}
}

func TestADatabaseDockerWontStartIsFailedWithDockersError(t *testing.T) {
	s := newSeam(t)
	s.runtime.failNetworks(fmt.Errorf("Docker has no room for another network on this Node"))
	got := s.waitForDatabase(s.createDatabase("main"))
	if field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "no room for another network") {
		t.Errorf("GET a Database whose network Docker refused = %q, want failed with Docker's error", got.body)
	}
}

func TestADatabaseStartingWhenPantalanStoppedIsWatchedAgainAtStartup(t *testing.T) {
	s := newSeam(t)
	s.runtime.execAnswers(1, "")
	id := s.createDatabase("main")
	s.clock.waitForTimer(t)
	s.runtime.execAnswers(0, "")
	s.restartDatabases()
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after a restart = %q, want running", got.body)
	}
}
