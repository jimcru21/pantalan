package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Databases: a PostgreSQL server Pantalan runs for a Project, reached
// through the runtime only (ADR 0008). These tests read the container
// off the runtime fake.

// databaseBody is the body of POST /api/v1/databases for a PostgreSQL
// Database named name in project, with every other setting valid.
func databaseBody(project, name string, overrides ...string) string {
	fields := map[string]string{
		"project_id": fmt.Sprintf("%q", project), "name": fmt.Sprintf("%q", name), "engine": `"postgresql"`, "version": `"17"`,
		"username": `"shop"`, "database_name": `"shop"`, "password": `"Secret123abc"`,
	}
	for i := 0; i+1 < len(overrides); i += 2 {
		fields[overrides[i]] = overrides[i+1]
	}
	var parts []string
	for k, v := range fields {
		if v != "" {
			parts = append(parts, fmt.Sprintf("%q:%s", k, v))
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// createDatabase creates a Database named name in the seam's Project and
// returns its ID.
func (s *seam) createDatabase(name string) string {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), name, "node_id", fmt.Sprintf("%q", s.appNodeID)), withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("POST /api/v1/databases = %d %q, want 201", got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

// waitForDatabase waits up to 5s for the Database to leave Starting, and
// returns it as GET shows it.
func (s *seam) waitForDatabase(id string) response {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.get("/api/v1/databases/"+id, withToken(adminToken))
		if got.status != http.StatusOK {
			s.t.Fatalf("GET /api/v1/databases/%s = %d %q, want 200", id, got.status, got.body)
		}
		if field(s.t, got, "state") != "starting" {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Database %s still starting after 5s: %s", id, got.body)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAPostgreSQLDatabaseIsCreatedListedAndReadWithoutItsPassword(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	created := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "Shop DB"), session)
	if created.status != http.StatusCreated || field(t, created, "state") != "starting" || field(t, created, "internal_name") != "shop-db" || field(t, created, "node_id") != "node" {
		t.Fatalf("POST /api/v1/databases = %d %q, want 201, starting, internal_name shop-db on the first Node", created.status, created.body)
	}
	id := field(t, created, "id").(string)

	got := s.waitForDatabase(id)
	for k, want := range map[string]any{
		"project_id": s.project(), "node_id": "node", "name": "Shop DB", "internal_name": "shop-db", "engine": "postgresql", "version": "17",
		"size": "small", "username": "shop", "database_name": "shop", "state": "running",
	} {
		if v := field(t, got, k); v != want {
			t.Errorf("GET %s: %s = %v, want %v", id, k, v, want)
		}
	}
	listed := s.get("/api/v1/databases?project_id="+s.project(), session)
	if listed.status != http.StatusOK || !strings.Contains(listed.body, `"id":"`+id+`"`) {
		t.Errorf("GET /api/v1/databases = %d %q, want it listed", listed.status, listed.body)
	}
	if other := s.get("/api/v1/databases?project_id="+s.createProject("Other"), session); other.body != "[]\n" {
		t.Errorf("GET /api/v1/databases of another Project = %q, want []", other.body)
	}
	for _, body := range []string{created.body, got.body, listed.body} {
		if strings.Contains(body, "Secret123abc") || strings.Contains(body, "password") {
			t.Errorf("a list or get body holds the password: %s", body)
		}
	}

	conn := s.get("/api/v1/databases/"+id+"/connection", session)
	if conn.status != http.StatusOK || field(t, conn, "password") != "Secret123abc" ||
		field(t, conn, "url") != "postgresql://shop:Secret123abc@shop-db:5432/shop" {
		t.Errorf("GET connection = %d %q, want the password and URL", conn.status, conn.body)
	}
	if got := s.get("/api/v1/databases/nope/connection", session); got.status != http.StatusNotFound {
		t.Errorf("GET connection of no Database = %d, want 404", got.status)
	}
}

func TestADatabaseRunsTheOfficialImageOnAVolumeOnItsProjectsNetworkWithNoPort(t *testing.T) {
	for version, mount := range map[string]string{"15": "/var/lib/postgresql/data", "17": "/var/lib/postgresql/data", "18": "/var/lib/postgresql", "19": "/var/lib/postgresql"} {
		t.Run(version, func(t *testing.T) {
			s := newSeam(t)
			got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "version", fmt.Sprintf("%q", version)), withToken(adminToken))
			if got.status != http.StatusCreated {
				t.Fatalf("POST = %d %q", got.status, got.body)
			}
			id := field(t, got, "id").(string)
			s.waitForDatabase(id)
			c, ok := s.runtime.databaseContainer(id)
			switch {
			case !ok:
				t.Fatalf("no container runs Database %s", id)
			case c.image != "postgres:"+version:
				t.Errorf("image = %q, want postgres:%s", c.image, version)
			case c.port != 0:
				t.Errorf("published port %d, want none", c.port)
			case c.network != "pantalan-"+s.project() || c.alias != "main":
				t.Errorf("on %q as %q, want the Project's network as main", c.network, c.alias)
			case len(c.mounts) != 1 || c.mounts[0].Path != mount || c.mounts[0].Volume == "":
				t.Errorf("mounts = %+v, want one named volume at %s", c.mounts, mount)
			case c.env["POSTGRES_USER"] != "shop" || c.env["POSTGRES_PASSWORD"] != "Secret123abc" || c.env["POSTGRES_DB"] != "shop":
				t.Errorf("env = %v, want the user, password and database", c.env)
			}
		})
	}
}

func TestEveryDatabaseRouteNeedsACredential(t *testing.T) {
	s := newSeam(t)
	id := s.createDatabase("main")
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/databases", ""},
		{http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "other")},
		{http.MethodGet, "/api/v1/databases/" + id, ""},
		{http.MethodGet, "/api/v1/databases/" + id + "/connection", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/stop", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/start", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/restart", ""},
		{http.MethodDelete, "/api/v1/databases/" + id, ""},
		{http.MethodGet, "/api/v1/databases/" + id + "/backups", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/backups", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/backups/restore-s3", ""},
		{http.MethodGet, "/api/v1/databases/" + id + "/backups/x/download", ""},
		{http.MethodDelete, "/api/v1/databases/" + id + "/backups/x", ""},
	} {
		if got := s.do(req.method, req.path, req.body); got.status != http.StatusUnauthorized {
			t.Errorf("%s %s with no credential = %d, want 401", req.method, req.path, got.status)
		}
	}
}
