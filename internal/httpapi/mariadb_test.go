package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// MariaDB Databases: the same create path as PostgreSQL, with the
// mariadb image and a root password Pantalan keeps to itself.

func mariaDBBody(project, name string, overrides ...string) string {
	return databaseBody(project, name, append([]string{"engine", `"mariadb"`, "version", `"11.8"`}, overrides...)...)
}

func TestAMariaDBDatabaseRunsTheOfficialImageAndConnectsOnPort3306(t *testing.T) {
	for _, version := range []string{"10.11", "11.4", "11.8", "12.3", "13.1"} {
		t.Run(version, func(t *testing.T) {
			s := newSeam(t)
			created := s.do(http.MethodPost, "/api/v1/databases", mariaDBBody(s.project(), "Shop DB", "version", fmt.Sprintf("%q", version)), withToken(adminToken))
			if created.status != http.StatusCreated {
				t.Fatalf("POST = %d %q, want 201", created.status, created.body)
			}
			id := field(t, created, "id").(string)
			got := s.waitForDatabase(id)
			if field(t, got, "state") != "running" || field(t, got, "engine") != "mariadb" || field(t, got, "version") != version {
				t.Errorf("GET = %q, want a running mariadb %s", got.body, version)
			}
			c, ok := s.runtime.databaseContainer(id)
			switch {
			case !ok:
				t.Fatalf("no container runs Database %s", id)
			case c.image != "mariadb:"+version:
				t.Errorf("image = %q, want mariadb:%s", c.image, version)
			case c.port != 0:
				t.Errorf("published port %d, want none", c.port)
			case c.network != "pantalan-"+s.project() || c.alias != "shop-db":
				t.Errorf("on %q as %q, want the Project's network as shop-db", c.network, c.alias)
			case len(c.mounts) != 1 || c.mounts[0].Path != "/var/lib/mysql" || c.mounts[0].Volume == "":
				t.Errorf("mounts = %+v, want one named volume at /var/lib/mysql", c.mounts)
			case c.env["MARIADB_USER"] != "shop" || c.env["MARIADB_PASSWORD"] != "Secret123abc" || c.env["MARIADB_DATABASE"] != "shop":
				t.Errorf("env = %v, want the user, password and database", c.env)
			}
			conn := s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken))
			if field(t, conn, "url") != "mysql://shop:Secret123abc@shop-db:3306/shop" || field(t, conn, "password") != "Secret123abc" {
				t.Errorf("GET connection = %q, want the mysql URL on port 3306", conn.body)
			}
		})
	}
}

func TestAMariaDBDatabaseKeepsAGeneratedRootPasswordNoRouteReturns(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	created := s.do(http.MethodPost, "/api/v1/databases", mariaDBBody(s.project(), "main"), session)
	id := field(t, created, "id").(string)
	s.waitForDatabase(id)
	c, _ := s.runtime.databaseContainer(id)
	root := c.env["MARIADB_ROOT_PASSWORD"]
	if len(root) != 32 || strings.ContainsFunc(root, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) || root == "Secret123abc" {
		t.Fatalf("MARIADB_ROOT_PASSWORD = %q, want a generated one of 32 letters and digits", root)
	}
	if c.env["MARIADB_ROOT_HOST"] != "localhost" {
		t.Errorf("MARIADB_ROOT_HOST = %q, want localhost: root only from inside the container", c.env["MARIADB_ROOT_HOST"])
	}

	other := s.do(http.MethodPost, "/api/v1/databases", mariaDBBody(s.project(), "other"), session)
	s.waitForDatabase(field(t, other, "id").(string))
	if c, _ := s.runtime.databaseContainer(field(t, other, "id").(string)); c.env["MARIADB_ROOT_PASSWORD"] == root {
		t.Errorf("two Databases share the root password %q", root)
	}

	if got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/restart", "", session); got.status != http.StatusOK {
		t.Fatalf("POST restart = %d %q", got.status, got.body)
	}
	s.waitForDatabase(id)
	if c, _ := s.runtime.databaseContainer(id); c.env["MARIADB_ROOT_PASSWORD"] != root {
		t.Errorf("after a restart MARIADB_ROOT_PASSWORD = %q, want the stored %q", c.env["MARIADB_ROOT_PASSWORD"], root)
	}

	for _, got := range []response{
		created,
		s.get("/api/v1/databases/"+id, session),
		s.get("/api/v1/databases", session),
		s.get("/api/v1/databases/"+id+"/connection", session),
		s.do(http.MethodPost, "/api/v1/databases/"+id+"/stop", "", session),
		s.do(http.MethodPost, "/api/v1/databases/"+id+"/start", "", session),
	} {
		if strings.Contains(got.body, root) || strings.Contains(got.body, "root") {
			t.Errorf("a response holds the root password: %s", got.body)
		}
	}
}

func TestAMariaDBDatabasesSettingsAreChecked(t *testing.T) {
	s := newSeam(t)
	for _, tc := range []struct{ desc, field, value string }{
		{"MariaDB 10.6", "version", `"10.6"`},
		{"a PostgreSQL version", "version", `"17"`},
		{"the major version only", "version", `"11"`},
		{"the username root", "username", `"root"`},
		{"the username mysql", "username", `"mysql"`},
		{"the username healthcheck", "username", `"healthcheck"`},
		{"a username with a dash", "username", `"my-shop"`},
		{"the database name mysql", "database_name", `"mysql"`},
		{"the database name information_schema", "database_name", `"information_schema"`},
		{"the database name performance_schema", "database_name", `"performance_schema"`},
		{"the database name sys", "database_name", `"sys"`},
		{"a database name with a backtick", "database_name", "\"shop`\""},
		{"a database name with a percent", "database_name", `"shop%"`},
		{"a password with a quote", "password", `"Secret123'"`},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			got := s.do(http.MethodPost, "/api/v1/databases", mariaDBBody(s.project(), "main", tc.field, tc.value), withToken(adminToken))
			if got.status != http.StatusBadRequest || field(t, got, "field") != tc.field {
				t.Errorf("POST with %s = %d %q, want 400 about %s", tc.desc, got.status, got.body, tc.field)
			}
		})
	}
	got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "engine", `"oracle"`), withToken(adminToken))
	if got.status != http.StatusBadRequest || !strings.Contains(field(t, got, "error").(string), "mariadb") {
		t.Errorf("POST with an unknown engine = %d %q, want 400 naming mariadb", got.status, got.body)
	}
	if got := s.get("/api/v1/databases", withToken(adminToken)); got.body != "[]\n" {
		t.Errorf("GET /api/v1/databases after refusals = %q, want []", got.body)
	}
}
