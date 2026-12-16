package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// createProject creates a Project named name through the API and returns
// its ID.
func (s *seam) createProject(name string) string {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/projects", fmt.Sprintf(`{"name":%q}`, name), withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create Project %s = %d %q, want 201", name, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

// project is the ID of a Project the seam's Apps go in, created the
// first time a test needs one.
func (s *seam) project() string {
	s.t.Helper()
	if s.projectID == "" {
		s.projectID = s.createProject("default")
	}
	return s.projectID
}

func TestAProjectIsCreatedListedReadRenamedAndDeleted(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())

	created := s.do(http.MethodPost, "/api/v1/projects", `{"name":"Shop"}`, session)
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/projects = %d %q, want 201", created.status, created.body)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(created.body), &p); err != nil {
		t.Fatal(err)
	}
	id, _ := p["id"].(string)
	if id == "" || p["name"] != "Shop" || p["created_at"] == nil || p["node_id"] != "node" || p["upload_limit_mb"] != 512.0 || len(p) != 5 {
		t.Errorf("created Project = %s, want {id, name: Shop, created_at, node_id: node, upload_limit_mb: 512}", created.body)
	}

	if got := s.get("/api/v1/projects", session); got.status != http.StatusOK || got.body != "["+created.body[:len(created.body)-1]+"]\n" {
		t.Errorf("GET /api/v1/projects = %d %q, want [%s]", got.status, got.body, created.body)
	}
	if got := s.get("/api/v1/projects/"+id, session); got.status != http.StatusOK || got.body != created.body {
		t.Errorf("GET /api/v1/projects/%s = %d %q, want %q", id, got.status, got.body, created.body)
	}

	renamed := s.do(http.MethodPut, "/api/v1/projects/"+id, `{"name":"Store","upload_limit_mb":512}`, session)
	if renamed.status != http.StatusOK || field(t, renamed, "name") != "Store" || field(t, renamed, "id") != id ||
		field(t, renamed, "created_at") != p["created_at"] {
		t.Errorf("PUT rename = %d %q, want 200 with the same Project named Store", renamed.status, renamed.body)
	}

	if got := s.do(http.MethodDelete, "/api/v1/projects/"+id, "", session); got.status != http.StatusNoContent {
		t.Errorf("DELETE an empty Project = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/projects/"+id, session); got.status != http.StatusNotFound {
		t.Errorf("GET a deleted Project = %d %q, want 404", got.status, got.body)
	}
	if got := s.get("/api/v1/projects", session); got.body != "[]\n" {
		t.Errorf("Projects after the deletion = %q, want []", got.body)
	}
}

func TestProjectNamesAreRequiredAndUniqueWithoutRegardToCase(t *testing.T) {
	s := newSeam(t)
	s.createProject("Shop")
	other := s.createProject("Blog")

	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"create a clash", http.MethodPost, "/api/v1/projects", `{"name":"SHOP"}`, http.StatusConflict},
		{"rename into a clash", http.MethodPut, "/api/v1/projects/" + other, `{"name":"shop","upload_limit_mb":512}`, http.StatusConflict},
		{"create with no name", http.MethodPost, "/api/v1/projects", `{"name":"  "}`, http.StatusBadRequest},
		{"rename to no name", http.MethodPut, "/api/v1/projects/" + other, `{"name":"","upload_limit_mb":512}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.do(tc.method, tc.path, tc.body, withToken(adminToken))
			if got.status != tc.status || field(t, got, "field") != "name" {
				t.Errorf("%s %s = %d %q, want %d about name", tc.method, tc.path, got.status, got.body, tc.status)
			}
		})
	}
	if got := s.get("/api/v1/projects/"+other, withToken(adminToken)); field(t, got, "name") != "Blog" {
		t.Errorf("Project after the refused renames = %q, want it still named Blog", got.body)
	}
}

func TestAProjectsUploadLimitIsSetWithItsNameAndRefusedOutsideItsRange(t *testing.T) {
	s := newSeam(t)
	id := s.createProject("Shop")
	path := "/api/v1/projects/" + id

	for _, body := range []string{`{"name":"Shop"}`, `{"name":"Shop","upload_limit_mb":1}`, `{"name":"Shop","upload_limit_mb":10241}`} {
		if got := s.do(http.MethodPut, path, body, withToken(adminToken)); got.status != http.StatusBadRequest || field(t, got, "field") != "upload_limit_mb" {
			t.Errorf("PUT %s = %d %q, want 400 about upload_limit_mb", body, got.status, got.body)
		}
	}
	if got := s.get(path, withToken(adminToken)); field(t, got, "upload_limit_mb") != 512.0 {
		t.Errorf("Project after the refused PUTs = %q, want its Upload limit still 512", got.body)
	}

	for _, limit := range []float64{2, 10240, 100} {
		body := fmt.Sprintf(`{"name":"Shop","upload_limit_mb":%v}`, limit)
		if got := s.do(http.MethodPut, path, body, withToken(adminToken)); got.status != http.StatusOK || field(t, got, "upload_limit_mb") != limit {
			t.Errorf("PUT %s = %d %q, want 200 with the limit", body, got.status, got.body)
		}
	}
	if got := s.get(path, withToken(adminToken)); field(t, got, "upload_limit_mb") != 100.0 {
		t.Errorf("GET the Project = %q, want upload_limit_mb 100", got.body)
	}
}

func TestAnUnknownProjectIDIsNotFound(t *testing.T) {
	s := newSeam(t)
	for _, tc := range []struct{ method, body string }{
		{http.MethodGet, ""}, {http.MethodPut, `{"name":"x","upload_limit_mb":512}`}, {http.MethodDelete, ""},
	} {
		if got := s.do(tc.method, "/api/v1/projects/nosuch", tc.body, withToken(adminToken)); got.status != http.StatusNotFound {
			t.Errorf("%s /api/v1/projects/nosuch = %d %q, want 404", tc.method, got.status, got.body)
		}
	}
}

func TestDeletingAProjectThatStillHasAppsIsAConflict(t *testing.T) {
	s := newSeam(t)
	s.createApp("web")

	got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", withToken(adminToken))

	if got.status != http.StatusConflict {
		t.Errorf("DELETE a Project with an App = %d %q, want 409", got.status, got.body)
	}
	if got := s.get("/api/v1/projects/"+s.project(), withToken(adminToken)); got.status != http.StatusOK {
		t.Errorf("Project after the refused deletion = %d %q, want it kept", got.status, got.body)
	}
}

func TestAnAppIsCreatedInAProjectAndCarriesItsProjectID(t *testing.T) {
	s := newSeam(t)
	id := s.createApp("web")

	if got := s.get("/api/v1/apps/"+id, withToken(adminToken)); field(t, got, "project_id") != s.project() {
		t.Errorf("GET /api/v1/apps/%s = %q, want project_id %s", id, got.body, s.project())
	}
	if apps := s.listApps(withToken(adminToken)); len(apps) != 1 || apps[0].ProjectID != s.project() {
		t.Errorf("GET /api/v1/apps = %+v, want the App with project_id %s", apps, s.project())
	}
}

func TestAnAppNeedsAnExistingProject(t *testing.T) {
	s := newSeam(t)
	id := s.createApp("web")
	const settings = `"name":"web","repo_url":"https://example.test/acme/web.git","port":8080`
	// Its own domain, so only the Project can be wrong.
	const fresh = `"name":"api","repo_url":"https://example.test/acme/api.git","port":8080`

	for _, tc := range []struct{ name, method, path, body, msg string }{
		{"create with none", http.MethodPost, "/api/v1/apps", "{" + fresh + "}", "project_id is required"},
		{"update with none", http.MethodPut, "/api/v1/apps/" + id, "{" + settings + "}", "project_id is required"},
		{"create in an unknown one", http.MethodPost, "/api/v1/apps", `{"project_id":"nosuch",` + fresh + "}", "no Project has ID nosuch"},
		{"move to an unknown one", http.MethodPut, "/api/v1/apps/" + id, `{"project_id":"nosuch",` + settings + "}", "no Project has ID nosuch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.do(tc.method, tc.path, tc.body, withToken(adminToken))
			if got.status != http.StatusBadRequest || field(t, got, "field") != "project_id" || field(t, got, "error") != tc.msg {
				t.Errorf("%s %s = %d %q, want 400 %q about project_id", tc.method, tc.path, got.status, got.body, tc.msg)
			}
		})
	}
	if got := s.get("/api/v1/apps/"+id, withToken(adminToken)); field(t, got, "project_id") != s.project() {
		t.Errorf("App after the refused updates = %q, want it still in %s", got.body, s.project())
	}
}
