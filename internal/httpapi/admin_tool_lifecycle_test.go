package httpapi_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// phpMyAdmin, a Project's admin tool for its MariaDB Databases, and the
// lifecycle both tools share: recreated when a Database of their engine
// comes, goes or gets a new password; stopped after 30 idle minutes and
// started again on the next Open; removed with the last such Database.

// phpMyAdminPath is where the Project's phpMyAdmin is served on the tools port.
func phpMyAdminPath(project string) string { return "/phpmyadmin/" + project + "/" }

// runningDatabaseFrom creates a Database from body and waits for it to run.
func (s *seam) runningDatabaseFrom(body string) string {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/databases", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("POST /api/v1/databases = %d %q, want 201", got.status, got.body)
	}
	id := field(s.t, got, "id").(string)
	if got := s.waitForDatabase(id); field(s.t, got, "state") != "running" {
		s.t.Fatalf("Database %s = %q, want running", id, got.body)
	}
	return id
}

// deleteDatabase deletes the Database with the Admin Token.
func (s *seam) deleteDatabase(id string) {
	s.t.Helper()
	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		s.t.Fatalf("DELETE database = %d %q, want 204", got.status, got.body)
	}
}

// toolConfig is everything the Project's admin tool labelled label was
// started with: its env values, base64 ones decoded too.
func (s *seam) toolConfig(label string) string {
	s.t.Helper()
	c, ok := s.runtime.labelled(label, s.project())
	if !ok {
		s.t.Fatalf("no container labelled %s=%s", label, s.project())
	}
	var all []string
	for _, v := range c.env {
		all = append(all, v)
		if decoded, err := base64.StdEncoding.DecodeString(v); err == nil {
			all = append(all, string(decoded))
		}
	}
	return strings.Join(append(all, c.args...), "\n")
}

func TestOpenPhpMyAdminLogsInToEachMariaDBDatabaseAsItsOwnUserNeverAsRoot(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	shop := s.runningDatabaseFrom(mariaDBBody(s.project(), "Shop DB"))
	blog := s.runningDatabaseFrom(mariaDBBody(s.project(), "blog", "username", `"writer"`, "database_name", `"posts"`, "password", `"Other456def"`))

	got := s.get("/api/v1/databases/"+shop+"/admin-tool", session)
	if want := s.tools.URL + phpMyAdminPath(s.project()); got.status != http.StatusSeeOther || got.header.Get("Location") != want {
		t.Fatalf("GET admin-tool of a MariaDB Database = %d, Location %q; want 303 to %s", got.status, got.header.Get("Location"), want)
	}
	first := s.toolGet(phpMyAdminPath(s.project()), session)
	if first.status != http.StatusServiceUnavailable || !strings.Contains(first.body, "Starting phpMyAdmin") {
		t.Fatalf("first GET of phpMyAdmin = %d %q, want 503 and its Starting page", first.status, first.body)
	}
	if got := s.openedTool(phpMyAdminPath(s.project()), session); got.body != "tool at "+phpMyAdminPath(s.project()) {
		t.Errorf("phpMyAdmin once up = %q, want its answer at the same path", got.body)
	}

	pma, ok := s.runtime.labelled("pantalan.phpmyadmin", s.project())
	if tools := "pantalan-" + s.project() + "-databases"; !ok || pma.network != tools || pma.alsoNetwork != "" || pma.port == 0 {
		t.Errorf("phpMyAdmin = %+v (found %v), want it on %s alone, its port published for the proxy", pma, ok, tools)
	}
	config := s.toolConfig("pantalan.phpmyadmin")
	for _, want := range []string{"shop-db", "shop", "Secret123abc", "blog", "writer", "Other456def"} {
		if !strings.Contains(config, want) {
			t.Errorf("phpMyAdmin's config has no %q: %s", want, config)
		}
	}
	for _, id := range []string{shop, blog} {
		db, _ := s.runtime.databaseContainer(id)
		if root := db.env["MARIADB_ROOT_PASSWORD"]; root == "" || strings.Contains(config, root) {
			t.Errorf("phpMyAdmin's config holds the root password %q (or there is none): %s", root, config)
		}
	}
	if _, ok := pma.env["PMA_ARBITRARY"]; ok || strings.Contains(config, "AllowArbitraryServer'] = true") {
		t.Errorf("phpMyAdmin may log in to any server: %s", config)
	}
	if got := s.toolGet(pgAdminPath(s.project()), session); got.status != http.StatusNotFound {
		t.Errorf("GET pgAdmin of a Project with only MariaDB = %d %q, want 404", got.status, got.body)
	}
}

func TestPhpMyAdminKeepsOneEntryPointThroughCrossNodeDatabaseChanges(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node) // A Project created before independent placement could be pinned here.
	path := phpMyAdminPath(s.project())
	local := s.runningDatabaseFrom(mariaDBBody(s.project(), "shop", "node_id", `"node"`))
	check := func(want, gone string) {
		t.Helper()
		s.openedTool(path, session)
		config := s.toolConfig("pantalan.phpmyadmin")
		if !strings.Contains(config, want) || (gone != "" && strings.Contains(config, gone)) {
			t.Errorf("phpMyAdmin config should contain %q and omit %q", want, gone)
		}
	}
	check("Secret123abc", "writer")

	remote := s.runningDatabaseFrom(mariaDBBody(s.project(), "blog", "node_id", fmt.Sprintf("%q", node),
		"username", `"writer"`, "database_name", `"posts"`, "password", `"Other456def"`))
	for _, id := range []string{local, remote} {
		got := s.get("/api/v1/databases/"+id+"/admin-tool", session)
		if got.status != http.StatusSeeOther || got.header.Get("Location") != s.tools.URL+path {
			t.Fatalf("Database %s admin-tool = %d, Location %q, want a redirect to %s", id, got.status, got.header.Get("Location"), path)
		}
	}
	check("Other456def", "")
	if got := s.changePassword(remote, "N3wPassword"); got.status != http.StatusNoContent {
		t.Fatalf("rekey remote Database = %d %q, want 204", got.status, got.body)
	}
	check("N3wPassword", "Other456def")

	s.saveProjectSettings("default", 100)
	check("N3wPassword", "")
	if pma, _ := s.runtime.labelled("pantalan.phpmyadmin", s.project()); pma.env["UPLOAD_LIMIT"] != "100M" {
		t.Errorf("updated Project Upload limit = %q, want 100M", pma.env["UPLOAD_LIMIT"])
	}
	s.deleteDatabase(local)
	check("N3wPassword", "Secret123abc")
	s.deleteDatabase(remote)
	if got := s.toolGet(path, session); got.status != http.StatusNotFound {
		t.Errorf("phpMyAdmin after deleting the last Database = %d, want 404", got.status)
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", session); got.status != http.StatusNoContent {
		t.Errorf("delete empty Project after using phpMyAdmin = %d %q, want 204", got.status, got.body)
	}
}

// saveProjectSettings PUTs the Project's name and Upload limit.
func (s *seam) saveProjectSettings(name string, uploadLimitMB int) {
	s.t.Helper()
	body := fmt.Sprintf(`{"name":%q,"upload_limit_mb":%d}`, name, uploadLimitMB)
	if got := s.do(http.MethodPut, "/api/v1/projects/"+s.project(), body, withToken(adminToken)); got.status != http.StatusOK {
		s.t.Fatalf("PUT the Project's settings = %d %q, want 200", got.status, got.body)
	}
}

func TestPhpMyAdminTakesTheProjectsUploadLimitWithPHPMemoryBelowItsContainerCap(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabaseFrom(mariaDBBody(s.project(), "shop"))
	s.saveProjectSettings("default", 1024)
	s.openedTool(phpMyAdminPath(s.project()), session)

	pma, _ := s.runtime.labelled("pantalan.phpmyadmin", s.project())
	if pma.env["UPLOAD_LIMIT"] != "1024M" || pma.env["MEMORY_LIMIT"] != "192M" || pma.memory != 256<<20 {
		t.Errorf("phpMyAdmin started with UPLOAD_LIMIT %q, MEMORY_LIMIT %q, %d bytes; want 1024M, 192M under a 256 MiB cap",
			pma.env["UPLOAD_LIMIT"], pma.env["MEMORY_LIMIT"], pma.memory)
	}
}

func TestChangingTheUploadLimitRemovesThePhpMyAdminARenameLeavesRunning(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabaseFrom(mariaDBBody(s.project(), "shop"))
	s.openedTool(phpMyAdminPath(s.project()), session)
	first, _ := s.runtime.labelled("pantalan.phpmyadmin", s.project())

	s.saveProjectSettings("renamed", 512)
	if c, ok := s.runtime.labelled("pantalan.phpmyadmin", s.project()); !ok || c.id != first.id {
		t.Error("a rename that kept the Upload limit removed or replaced phpMyAdmin")
	}

	s.saveProjectSettings("renamed", 2048)
	if _, ok := s.runtime.labelled("pantalan.phpmyadmin", s.project()); ok {
		t.Error("phpMyAdmin is still there after the Upload limit changed")
	}
	s.openedTool(phpMyAdminPath(s.project()), session)
	if pma, _ := s.runtime.labelled("pantalan.phpmyadmin", s.project()); pma.env["UPLOAD_LIMIT"] != "2048M" {
		t.Errorf("phpMyAdmin opened after the change has UPLOAD_LIMIT %q, want 2048M", pma.env["UPLOAD_LIMIT"])
	}
}

func TestPhpMyAdminNeverKeepsAnUploadLimitASaveUnderWayOverwrote(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabaseFrom(mariaDBBody(s.project(), "shop"))

	// While a rename keeping 512 is under way, another Admin sets 100 and
	// opens phpMyAdmin.
	other := func() {
		s.saveProjectSettings("default", 100)
		s.openedTool(phpMyAdminPath(s.project()), session)
	}
	s.deploymentReads.afterProjectRead.Store(&other)
	s.saveProjectSettings("renamed", 512)

	limit := field(t, s.get("/api/v1/projects/"+s.project(), withToken(adminToken)), "upload_limit_mb")
	s.openedTool(phpMyAdminPath(s.project()), session)
	if pma, _ := s.runtime.labelled("pantalan.phpmyadmin", s.project()); pma.env["UPLOAD_LIMIT"] != fmt.Sprintf("%vM", limit) {
		t.Errorf("phpMyAdmin has UPLOAD_LIMIT %q, but the Project's Upload limit is %v", pma.env["UPLOAD_LIMIT"], limit)
	}
}

func TestAnAdminToolReflectsADatabaseOfItsEngineCreatedRekeyedOrDeleted(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	main, _ := s.runningDatabase("main")
	s.openedPgAdmin(s.project(), session)
	first, _ := s.runtime.labelled("pantalan.pgadmin", s.project())

	s.runningDatabaseFrom(mariaDBBody(s.project(), "shop"))
	if c, _ := s.runtime.labelled("pantalan.pgadmin", s.project()); c.id != first.id {
		t.Errorf("pgAdmin was replaced when a MariaDB Database was created")
	}

	other := s.runningDatabaseFrom(databaseBody(s.project(), "other", "username", `"writer"`, "password", `"Other456def"`))
	s.openedPgAdmin(s.project(), session)
	if config := s.toolConfig("pantalan.pgadmin"); !strings.Contains(config, "writer") || !strings.Contains(config, "Other456def") {
		t.Errorf("pgAdmin opened after a new Database = %s, want it listed", config)
	}

	if got := s.changePassword(main, "N3wPassword"); got.status != http.StatusNoContent {
		t.Fatalf("change password = %d %q", got.status, got.body)
	}
	s.openedPgAdmin(s.project(), session)
	if config := s.toolConfig("pantalan.pgadmin"); !strings.Contains(config, "N3wPassword") || strings.Contains(config, "Secret123abc") {
		t.Errorf("pgAdmin opened after a password change = %s, want the new password only", config)
	}

	s.deleteDatabase(other)
	s.openedPgAdmin(s.project(), session)
	if config := s.toolConfig("pantalan.pgadmin"); strings.Contains(config, "writer") {
		t.Errorf("pgAdmin opened after a Database was deleted = %s, want it gone", config)
	}
}

func TestAnAdminToolIsRemovedWithTheProjectsLastDatabaseOfItsEngine(t *testing.T) {
	for _, tool := range []struct {
		label, path string
		body        func(project, name string, overrides ...string) string
	}{
		{"pantalan.pgadmin", "/pgadmin/", databaseBody},
		{"pantalan.phpmyadmin", "/phpmyadmin/", mariaDBBody},
	} {
		t.Run(tool.label, func(t *testing.T) {
			s := newSeam(t)
			session := withSession(s.signedIn())
			s.pgAdminAnswers()
			one := s.runningDatabaseFrom(tool.body(s.project(), "one"))
			two := s.runningDatabaseFrom(tool.body(s.project(), "two"))
			path := tool.path + s.project() + "/"
			s.openedTool(path, session)

			s.deleteDatabase(one)
			s.openedTool(path, session)
			s.deleteDatabase(two)
			if _, ok := s.runtime.labelled(tool.label, s.project()); ok {
				t.Error("the tool is still there after the Project's last Database of its engine was deleted")
			}
			if got := s.toolGet(path, session); got.status != http.StatusNotFound {
				t.Errorf("GET %s after = %d %q, want 404", path, got.status, got.body)
			}
		})
	}
}

// idleStop is the admin tools' idle check running as Pantalan runs it,
// with its ticks in the test's hands.
func TestAnAdminToolStopsAfter30IdleMinutesAndStartsAgainOnOpen(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabase("main")
	tick(s.idleTicks)
	s.openedPgAdmin(s.project(), session)
	before, _ := s.runtime.labelled("pantalan.pgadmin", s.project())

	s.clock.advance(20 * time.Minute)
	s.toolGet(pgAdminPath(s.project())+"browser/", session)
	s.clock.advance(29 * time.Minute)
	tick(s.idleTicks)
	if c, _ := s.runtime.labelled("pantalan.pgadmin", s.project()); c.exited {
		t.Fatal("pgAdmin stopped after 29 minutes without a request")
	}

	s.clock.advance(time.Minute)
	tick(s.idleTicks)
	switch c, ok := s.runtime.labelled("pantalan.pgadmin", s.project()); {
	case !ok:
		t.Fatal("pgAdmin was removed after 30 idle minutes, want it stopped")
	case !c.exited:
		t.Fatal("pgAdmin still runs after 30 minutes without a request")
	}

	if got := s.toolGet(pgAdminPath(s.project()), session); got.status != http.StatusServiceUnavailable {
		t.Errorf("first GET of a stopped pgAdmin = %d %q, want the Starting page", got.status, got.body)
	}
	s.openedPgAdmin(s.project(), session)
	after, _ := s.runtime.labelled("pantalan.pgadmin", s.project())
	if after.exited || after.id != before.id {
		t.Errorf("pgAdmin after Open = %+v, want the same container (%s) running again", after, before.id)
	}
}

func TestAnAdminToolLeftRunningAcrossAPantalanRestartStopsAfter30IdleMinutes(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabase("main")
	s.openedPgAdmin(s.project(), session)

	s.restart()
	tick(s.idleTicks)
	s.clock.advance(29 * time.Minute)
	tick(s.idleTicks)
	if c, _ := s.runtime.labelled("pantalan.pgadmin", s.project()); c.exited {
		t.Fatal("pgAdmin stopped 29 minutes after Pantalan started")
	}

	s.clock.advance(time.Minute)
	tick(s.idleTicks)
	if c, ok := s.runtime.labelled("pantalan.pgadmin", s.project()); !ok || !c.exited {
		t.Errorf("pgAdmin left running across a restart = %+v (found %v), want it stopped after 30 idle minutes", c, ok)
	}
}
