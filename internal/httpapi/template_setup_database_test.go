package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const templateDBPassword = "SetupPass123"
const templateDBHostname = "workbench-db.example.test"

func databaseTemplate() string {
	return strings.NewReplacer(
		`"type":"app-node","required":true}]`, `"type":"app-node","required":true},{"name":"db-node","type":"app-node","required":true},{"name":"db-password","type":"secret","required":true},{"name":"sql-url","type":"secret","required":true}]`,
		`"node":"app-node","volumes":[{"name":"data"`, `"node":"app-node","settings":[{"name":"DATABASE_URL","source":"input","input":"sql-url"}],"volumes":[{"name":"data"`,
		`"mountPath":"/jobs"}]}]`, `"mountPath":"/jobs"}]}],"databases":[{"name":"workbench-db","engine":"postgresql","version":"17","node":"db-node","passwordInput":"db-password","username":"workbench","databaseName":"workbench"}]`,
	).Replace(multiAppTemplate("app-node"))
}

func databaseSetupBody(t *testing.T, review response, node, internalName string, names map[string]string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"identity": field(t, review, "identity"), "names": names,
		"inputs": map[string]string{"app-node": domain.FirstNodeID, "db-node": node, "db-password": templateDBPassword,
			"sql-url": "postgresql://workbench:" + templateDBPassword + "@" + internalName + ":5432/workbench"}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestTemplateSetupWaitsForRemoteDatabaseBeforeQueuingAnyApp(t *testing.T) {
	entry := strings.NewReplacer(
		`"name":"sql-url","type":"secret","required":true}]`, `"name":"sql-url","type":"secret","required":true},{"name":"public-host","type":"hostname","required":true}]`,
		`"node":"app-node","settings":[`, `"node":"app-node","httpPort":8080,"domains":[{"name":"web","scheme":"https","hostname":"public-host"}],"settings":[{"name":"ORIGIN","source":"domain-https-origin","domain":"web"},{"name":"WORKBENCH_TOKEN","source":"local-random-argon2id-phc","generation":{"randomBytes":32,"display":"once"}},`,
		`"databases":[`, `"databases":[{"name":"cache","engine":"redis","version":"8.4","node":"app-node","passwordInput":"db-password","persistence":true},`,
	).Replace(databaseTemplate())
	relays := make(chan service.PrivateRelay, 1)
	s := setupSeam(t, entry, func(c *seamConfig) {
		c.privateSocket = func(*service.PrivateApps) error { return nil }
		c.privateRelays = func(node, project string, desired []service.PrivateRelay) {
			if node != domain.FirstNodeID || project == "" {
				return
			}
			for _, relay := range desired {
				if relay.CheckEndpoint {
					select {
					case relays <- relay:
					default:
					}
				}
			}
		}
	})
	node, _, _ := s.readyAppNode("Database node")
	remote := s.appNode(node)
	remote.execAnswers(1, "not ready")
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	if strings.Contains(review.body, `"setup_blocker"`) || !strings.Contains(review.body, `"node":"db-node"`) || !strings.Contains(review.body, node) {
		t.Fatalf("review did not offer Database placement: %s", review.body)
	}
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	const extraSecret = "combined-setup-extra"
	const badPassword = "invalid-password!"
	url := "postgresql://workbench:" + templateDBPassword + "@main-data:5432/workbench"
	body := databaseSetupBody(t, review, node, "main-data", map[string]string{"workbench-db": "Main Data"})
	body = strings.Replace(body, `"inputs":`, `"extra_env":{"workbench":[{"name":"EXTRA_SECRET","value":"`+extraSecret+`"}]},"inputs":`, 1)
	body = strings.Replace(body, `"sql-url":`, `"public-host":"`+templateDBHostname+`","sql-url":`, 1)
	redacted := func(got response, recovery string) {
		t.Helper()
		for _, secret := range []string{templateDBPassword, extraSecret, badPassword, url, "$argon2id$", recovery} {
			if secret != "" && strings.Contains(got.body, secret) {
				t.Fatal("a response disclosed Template credentials")
			}
		}
	}
	for _, tc := range []struct{ field, old, replacement string }{
		{"inputs.db-node", `"db-node":"` + node + `"`, `"db-node":""`},
		{"inputs.db-password", `"db-password":"` + templateDBPassword + `"`, `"db-password":""`},
		{"inputs.db-password", `"db-password":"` + templateDBPassword + `"`, `"db-password":"` + badPassword + `"`},
		{"inputs.sql-url", `"sql-url":"` + url + `"`, `"sql-url":""`},
		{"extra_env.workbench", `"name":"EXTRA_SECRET"`, `"name":"DATABASE_URL"`},
	} {
		got := s.do(http.MethodPut, path, strings.Replace(body, tc.old, tc.replacement, 1), session)
		redacted(got, "")
		if got.status != http.StatusBadRequest || field(t, got, "field") != tc.field {
			t.Fatalf("invalid %s = %d %s", tc.field, got.status, got.body)
		}
	}
	databases := "/api/v1/databases?project_id=" + project
	for _, endpoint := range []string{databases, "/api/v1/apps?project_id=" + project} {
		if got := s.get(endpoint, session); got.body != "[]\n" {
			t.Fatalf("invalid inputs created resources at %s", endpoint)
		}
	}
	accepted := s.do(http.MethodPut, path, body, session)
	redacted(accepted, "")
	if accepted.status != http.StatusAccepted {
		t.Fatalf("confirm = %d", accepted.status)
	}
	reply := decode[struct {
		domain.TemplateSetup
		Recovery []domain.TemplateSetupRecovery
	}](t, accepted)
	if len(reply.Apps) != 2 || len(reply.Databases) != 2 {
		t.Fatalf("confirmation did not report both planned Apps and Databases")
	}
	for _, app := range reply.Apps {
		if app.ID != "" {
			t.Fatalf("confirmation exposed App %s before the workload checkpoint", app.Key)
		}
	}
	for _, db := range reply.Databases {
		if db.ID != "" {
			t.Fatalf("confirmation exposed Database %s before the workload checkpoint", db.Key)
		}
	}
	if len(reply.Recovery) != 1 || reply.Recovery[0].App != "workbench" || reply.Recovery[0].Name != "WORKBENCH_TOKEN" || reply.Recovery[0].Value == "" {
		t.Fatal("first accepted reply did not contain exactly the generated App credential")
	}
	recovery := reply.Recovery[0].Value
	s.clock.waitForTimer(t)
	rows := decode[[]domain.Database](t, s.get(databases, session))
	pos := slices.IndexFunc(rows, func(row domain.Database) bool { return row.Name == "Main Data" })
	cache := slices.IndexFunc(rows, func(row domain.Database) bool { return row.Name == "cache" })
	if len(rows) != 2 || pos < 0 || cache < 0 || rows[cache].NodeID != domain.FirstNodeID || rows[cache].Persistence == nil || !*rows[cache].Persistence {
		t.Fatalf("did not preserve both Databases' declared config: %+v", rows)
	}
	if got := s.waitForDatabase(rows[cache].ID); field(t, got, "state") != "running" {
		t.Fatalf("local cache did not start while remote Database was delayed: %s", got.body)
	}
	db := rows[pos].ID
	if got := s.get("/api/v1/databases/"+db, session); field(t, got, "state") != "starting" || field(t, got, "node_id") != node || field(t, got, "size") != "small" || field(t, got, "version") != "17" {
		t.Fatalf("ordinary Database settings = %s", got.body)
	}
	pending := s.waitForSetupResponse(path, session, func(got response) bool {
		apps := setupAppProgress(t, got, 2)
		for _, app := range apps {
			if app.ID == "" || app.Volumes[0].ID == "" {
				return false
			}
		}
		return slices.Equal(hostnamesIn(t, s.get("/api/v1/apps/"+apps[0].ID, session)), []string{templateDBHostname})
	})
	redacted(pending, recovery)
	pendingSetup := decode[domain.TemplateSetup](t, pending)
	if pendingSetup.Status != domain.TemplateSetupPending || len(pendingSetup.Databases) != 2 ||
		pendingSetup.Databases[0].ID != rows[cache].ID || pendingSetup.Databases[1].ID != db {
		t.Fatalf("Database progress = %s", pending.body)
	}
	for _, app := range setupAppProgress(t, pending, 2) {
		if got := s.get("/api/v1/apps/"+app.ID+"/deployments", session); got.body != "[]\n" {
			t.Fatalf("App got a Deployment before Database readiness: %s", got.body)
		}
	}
	if admitted := s.scheduler.take(); len(admitted) != 0 {
		t.Fatalf("admissions before Database readiness: %v", admitted)
	}
	ctr, ok := remote.databaseContainer(db)
	if !ok || ctr.alias != "main-data" || ctr.network != "pantalan-"+project || ctr.port != 0 {
		t.Fatalf("Database is not private under its corrected Internal name on the selected App Node: %+v", ctr)
	}
	if _, ok := s.runtime.databaseContainer(db); ok {
		t.Fatal("Database also started on the first Node")
	}
	remote.execAnswers(0, "ready")
	s.clock.advance(time.Second)
	complete := s.waitForSetup(path, session, "complete")
	apps := setupAppProgress(t, complete, 2)
	if apps[0].DeploymentID == "" || apps[1].DeploymentID == "" || apps[0].NodeID != domain.FirstNodeID || apps[1].NodeID != domain.FirstNodeID {
		t.Fatalf("Apps after Database readiness: %+v", apps)
	}
	connection := s.get("/api/v1/databases/"+db+"/connection", session)
	if field(t, connection, "url") != url {
		t.Fatal("Database connection did not use the entered password and corrected Internal name")
	}
	replay := s.do(http.MethodPut, path, body, session)
	redacted(replay, recovery)
	if replay.status != http.StatusAccepted || replay.body != complete.body {
		t.Fatal("replayed confirmation did not match ordinary Setup status")
	}
	s.runQueued()
	appPath := "/api/v1/apps/" + apps[0].ID
	if got := s.get(appPath+"/deployments/"+apps[0].DeploymentID, session); field(t, got, "status") != "live" {
		t.Fatal("the App did not deploy after the Database was ready")
	}
	env := s.runtime.envOf(s.liveContainer(apps[0].ID))
	if env["DATABASE_URL"] != url || env["ORIGIN"] != "https://"+templateDBHostname || env["EXTRA_SECRET"] != extraSecret {
		t.Fatal("App did not receive the supplied connection, hostname-derived origin and extra secret")
	}
	assertSetupPHC(t, env["WORKBENCH_TOKEN"], recovery)
	for _, endpoint := range []string{path, databases, appPath, appPath + "/deployments", "/api/v1/deployments/" + apps[0].DeploymentID + "/logs"} {
		got := s.get(endpoint, session)
		if got.status != http.StatusOK {
			t.Fatalf("ordinary status or log at %s = %d", endpoint, got.status)
		}
		redacted(got, recovery)
	}
	select {
	case relay := <-relays:
		if relay.Project != project || relay.Endpoint != db || relay.Port != 5432 || relay.Alias != "main-data" {
			t.Fatalf("private relay requested for wrong endpoint: %+v", relay)
		}
	default:
		t.Fatal("App Deployment did not request the Database's same-Project private relay")
	}
}

func TestTemplateSetupPreservesFailedDatabaseAndApps(t *testing.T) {
	for _, finish := range []string{"resume", "restart", "abandon"} {
		t.Run(finish, func(t *testing.T) {
			s := setupSeam(t, databaseTemplate())
			project, session := s.project(), withSession(s.signedIn())
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			review := s.setupReview(project, session)
			s.runtime.crashSaying("initialization failed with " + templateDBPassword)
			body := databaseSetupBody(t, review, domain.FirstNodeID, "workbench-db", nil)
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Fatalf("confirm = %d %s", got.status, got.body)
			}
			blocked := s.waitForSetup(path, session, "blocked")
			if !strings.Contains(blocked.body, "Database workbench-db is failed") || strings.Contains(blocked.body, templateDBPassword) {
				t.Fatalf("wrong Setup blocker: %s", blocked.body)
			}
			before := setupAppProgress(t, blocked, 2)
			databases := "/api/v1/databases?project_id=" + project
			id := setupResourceID(t, s.get(databases, session))
			db := "/api/v1/databases/" + id
			if got := s.get(db, session); !strings.Contains(got.body, "initialization failed") || strings.Contains(got.body, templateDBPassword) {
				t.Fatalf("Database status did not redact failed startup output: %s", got.body)
			}
			connection := s.get(db+"/connection", session)
			volume := s.volumeOf(id)
			s.runtime.writeVolume(volume, "preserve this data")
			// A Setup retry never invokes ordinary Start (which may wipe a
			// failed first initialization). Wait for an explicit repair.
			s.runtime.stopCrashing()
			if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
				t.Fatalf("retry before repair = %d %s", got.status, got.body)
			}
			s.waitForSetup(path, session, "blocked")
			if got := s.runtime.volume(volume); got != "preserve this data" {
				t.Fatalf("Setup retry changed the volume: %q", got)
			}
			for _, app := range before {
				if got := s.get("/api/v1/apps/"+app.ID+"/deployments", session); got.body != "[]\n" {
					t.Fatalf("failed Database caused an App Deployment: %s", got.body)
				}
			}
			if got := s.scheduler.take(); len(got) != 0 {
				t.Fatalf("failed Database caused admissions: %v", got)
			}
			var want string
			if finish == "abandon" {
				want = "abandoned"
				if got := s.do(http.MethodPost, path+"/abandon", "", session); got.status != http.StatusOK {
					t.Fatalf("abandon = %d %s", got.status, got.body)
				}
				s.restartWithReopenedStore()
			} else {
				want = "complete"
				if got := s.do(http.MethodPost, db+"/start", "", session); got.status != http.StatusOK {
					t.Fatalf("ordinary Database repair = %d %s", got.status, got.body)
				}
				if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
					t.Fatalf("repaired Database did not reach running: %s", got.body)
				}
				s.runtime.writeVolume(volume, "repaired data")
				if finish == "restart" {
					s.restartWithReopenedStore()
				} else if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
					t.Fatalf("resume = %d %s", got.status, got.body)
				}
			}
			after := setupAppProgress(t, s.waitForSetup(path, session, want), 2)
			for i, app := range after {
				if app.ID != before[i].ID || !slices.Equal(app.Volumes, before[i].Volumes) || (app.DeploymentID != "") != (finish != "abandon") {
					t.Fatalf("%s changed App resources or queued incorrectly: before %+v, after %+v", finish, before[i], app)
				}
			}
			if got := setupResourceID(t, s.get(databases, session)); got != id {
				t.Fatalf("%s replaced Database %s with %s", finish, id, got)
			}
			if got := s.get(db+"/connection", session); got.body != connection.body {
				t.Fatalf("%s changed Database credentials", finish)
			}
			data := "repaired data"
			if finish == "abandon" {
				data = "preserve this data"
			}
			if got := s.runtime.volume(volume); got != data {
				t.Fatalf("%s changed stored data: %q", finish, got)
			}
		})
	}
}

func TestTemplateSetupRecoversDatabaseInterruptedBeforeOrDuringHealthWatch(t *testing.T) {
	for _, interrupted := range []string{"before launch", "created", "while starting", "exited"} {
		t.Run(interrupted, func(t *testing.T) {
			s := setupSeam(t, databaseTemplate())
			project, session := s.project(), withSession(s.signedIn())
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			review := s.setupReview(project, session)
			starting := make(chan struct{})
			if interrupted == "before launch" || interrupted == "created" {
				stop := func(ctx context.Context) error {
					close(starting)
					<-ctx.Done()
					return ctx.Err()
				}
				s.runtime.mu.Lock()
				if interrupted == "created" {
					s.runtime.afterCreate = stop
				} else {
					s.runtime.beforeStart = stop
				}
				s.runtime.mu.Unlock()
			} else {
				s.runtime.execAnswers(1, "initializing")
			}
			body := databaseSetupBody(t, review, domain.FirstNodeID, "workbench-db", nil)
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
				t.Fatalf("confirm = %d %s", got.status, got.body)
			}
			if interrupted == "before launch" || interrupted == "created" {
				awaitSetupAdmission(t, starting)
			} else {
				s.clock.waitForTimer(t)
			}
			databases := "/api/v1/databases?project_id=" + project
			id := setupResourceID(t, s.get(databases, session))
			db := "/api/v1/databases/" + id
			connection := s.get(db+"/connection", session)
			before, hasContainer := s.runtime.databaseContainer(id)
			if hasContainer != (interrupted != "before launch") {
				t.Fatalf("unexpected container before restart: %v", hasContainer)
			}
			if hasContainer {
				s.runtime.writeVolume(before.mounts[0].Volume, "partially initialized")
			}
			apps := setupAppProgress(t, s.get(path, session), 2)
			s.stop()
			if got := s.scheduler.take(); len(got) != 0 {
				t.Fatalf("an App was admitted before a Database was ready: %v", got)
			}
			s.setupReview(project, session) // Catalog refresh cannot change accepted configuration.
			if interrupted == "exited" {
				if err := s.runtime.Stop(t.Context(), before.id); err != nil {
					t.Fatal(err)
				}
			}
			s.runtime.execAnswers(0, "ready")
			s.restartWithReopenedStore()
			if interrupted == "exited" {
				blocked := s.waitForSetup(path, session, "blocked")
				if !strings.Contains(blocked.body, "is failed") {
					t.Fatalf("exited container didn't block Setup: %s", blocked.body)
				}
				if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || got.body != blocked.body {
					t.Fatalf("replayed blocked confirmation = %d %s", got.status, got.body)
				}
				if after, ok := s.runtime.databaseContainer(id); !ok || after.id != before.id || !after.exited ||
					s.runtime.volume(before.mounts[0].Volume) != "partially initialized" {
					t.Fatal("Setup restarted or replaced the exited container or lost data")
				}
				if len(s.scheduler.take()) != 0 {
					t.Fatal("Setup queued an App with a failed Database")
				}
				return
			}
			complete := s.waitForSetup(path, session, "complete")
			if got := setupResourceID(t, s.get(databases, session)); got != id {
				t.Fatalf("restart replaced Database %s with %s", id, got)
			}
			if got := s.get(db+"/connection", session); got.body != connection.body {
				t.Fatal("restart changed Database credentials")
			}
			after, ok := s.runtime.databaseContainer(id)
			if !ok || (hasContainer && (after.id != before.id || s.runtime.volume(before.mounts[0].Volume) != "partially initialized")) {
				t.Fatalf("restart did not resume the Database in place: before %+v, after %+v", before, after)
			}
			if after.network != "pantalan-"+project || after.alsoNetwork != "pantalan-"+project+"-databases" || after.alias != "workbench-db" {
				t.Fatalf("Database recovered with wrong networks or alias: %+v", after)
			}
			for i, app := range setupAppProgress(t, complete, 2) {
				if app.ID != apps[i].ID || app.DeploymentID == "" {
					t.Fatalf("restart did not queue the original App: before %+v, after %+v", apps[i], app)
				}
			}
			if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted || got.body != complete.body {
				t.Fatalf("replayed confirmation = %d %s", got.status, got.body)
			}
		})
	}
}

func TestTemplateSetupDatabaseNameRaceRollsBackAllWorkloads(t *testing.T) {
	entry := strings.Replace(databaseTemplate(), `"databaseName":"workbench"}]`,
		`"databaseName":"workbench"},{"name":"racing-db","engine":"redis","version":"8.4","node":"db-node","passwordInput":"db-password","persistence":true}]`, 1)
	s := setupSeam(t, entry)
	project, session := s.project(), withSession(s.signedIn())
	base := "/api/v1/projects/" + project + "/template-setups/"
	review := s.setupReview(project, session)
	admitted, release := s.holdSetupAdmission()
	first := databaseSetupBody(t, review, domain.FirstNodeID, "hold-data",
		map[string]string{"workbench": "hold-app", "worker": "hold-worker", "workbench-db": "hold-data", "racing-db": "hold-redis"})
	if got := s.do(http.MethodPut, base+"6b920ad4-01de-4c52-90f2-2858a1b50c81", first, session); got.status != http.StatusAccepted {
		t.Fatalf("hold Setup = %d %s", got.status, got.body)
	}
	awaitSetupAdmission(t, admitted)
	path := base + "6b920ad4-01de-4c52-90f2-2858a1b50c82"
	body := databaseSetupBody(t, review, domain.FirstNodeID, "workbench-db", nil)
	if got := s.do(http.MethodPut, path, body, session); got.status != http.StatusAccepted {
		t.Fatalf("accept losing Setup = %d %s", got.status, got.body)
	}
	rival := "/api/v1/apps/" + s.createPrivateApp("racing-db")
	before := s.get(rival, session)
	release()
	blocked := s.waitForSetup(path, session, "blocked")
	if !strings.Contains(blocked.body, "Internal name racing-db") {
		t.Fatalf("missing conflict for second Database: %s", blocked.body)
	}
	progress := decode[domain.TemplateSetup](t, blocked)
	if len(progress.Apps) != 2 || len(progress.Databases) != 2 {
		t.Fatalf("blocked Setup lost planned App or Database information: %s", blocked.body)
	}
	for _, app := range progress.Apps {
		if app.ID != "" {
			t.Fatalf("blocked Setup exposed rolled-back App %s", app.Key)
		}
	}
	for _, db := range progress.Databases {
		if db.ID != "" {
			t.Fatalf("blocked Setup exposed rolled-back Database %s", db.Key)
		}
	}
	if got := s.get("/api/v1/databases?project_id="+project, session); strings.Contains(got.body, "workbench-db") {
		t.Fatalf("name race partially inserted Databases: %s", got.body)
	}
	if got := s.get("/api/v1/apps?project_id="+project, session); strings.Contains(got.body, `"name":"workbench"`) || strings.Contains(got.body, `"name":"worker"`) {
		t.Fatalf("name race partially inserted Apps: %s", got.body)
	}
	if got := s.get(rival, session); got.body != before.body {
		t.Fatalf("name race changed the existing workload: %s", got.body)
	}
}
