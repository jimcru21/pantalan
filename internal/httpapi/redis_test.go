package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// Redis Databases: the same create path as the other engines, with
// Persistence, and no username or database name.

func redisBody(project, name string, overrides ...string) string {
	return databaseBody(project, name, append([]string{"engine", `"redis"`, "version", `"8.12"`, "username", "", "database_name", "", "persistence", "true"}, overrides...)...)
}

// persistenceOff is redisBody's override for a Database that keeps nothing.
var persistenceOff = []string{"persistence", "false"}

func TestARedisDatabaseWithPersistenceOffRunsWithNoDataMountAtEverySize(t *testing.T) {
	for _, size := range []struct {
		name, maxMemory, clients string
		memory                   int64
	}{
		{"small", "192mb", "30", 256 << 20},
		{"medium", "384mb", "50", 512 << 20},
		{"large", "768mb", "100", 1 << 30},
		{"xlarge", "1536mb", "150", 2 << 30},
		{"2xlarge", "3072mb", "200", 4 << 30},
	} {
		t.Run(size.name, func(t *testing.T) {
			s := newSeam(t)
			created := s.do(http.MethodPost, "/api/v1/databases", redisBody(s.project(), "main", append(persistenceOff, "size", fmt.Sprintf("%q", size.name))...), withToken(adminToken))
			if created.status != http.StatusCreated || field(t, created, "persistence") != false {
				t.Fatalf("POST = %d %q, want 201, persistence false", created.status, created.body)
			}
			id := field(t, created, "id").(string)
			if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "persistence") != false {
				t.Errorf("GET = %q, want running, persistence false", got.body)
			}
			c, ok := s.runtime.databaseContainer(id)
			if !ok || len(c.mounts) != 0 || c.memory != size.memory || c.port != 0 {
				t.Errorf("container = %+v, want no mount, %d bytes of memory and no published port", c, size.memory)
			}
			for _, want := range [][]string{
				{"--requirepass", "Secret123abc"},
				{"--appendonly", "no"},
				{"--save", ""},
				{"--maxmemory", size.maxMemory},
				{"--maxmemory-policy", "allkeys-lru"},
				{"--maxclients", size.clients},
			} {
				if !containsRun(c.args, want) {
					t.Errorf("args = %q, want %q among them", c.args, want)
				}
			}
		})
	}
}

func TestARedisDatabaseWithPersistenceRunsTheOfficialImageAtEverySize(t *testing.T) {
	for _, size := range []struct {
		name, maxMemory, clients string
		memory                   int64
	}{
		{"small", "192mb", "30", 256 << 20},
		{"medium", "384mb", "50", 512 << 20},
		{"large", "768mb", "100", 1 << 30},
		{"xlarge", "1536mb", "150", 2 << 30},
		{"2xlarge", "3072mb", "200", 4 << 30},
	} {
		t.Run(size.name, func(t *testing.T) {
			s := newSeam(t)
			created := s.do(http.MethodPost, "/api/v1/databases", redisBody(s.project(), "Shop Cache", "size", fmt.Sprintf("%q", size.name)), withToken(adminToken))
			if created.status != http.StatusCreated || field(t, created, "state") != "starting" || field(t, created, "persistence") != true {
				t.Fatalf("POST = %d %q, want 201, starting, persistence true", created.status, created.body)
			}
			id := field(t, created, "id").(string)
			got := s.waitForDatabase(id)
			if field(t, got, "state") != "running" || field(t, got, "engine") != "redis" || field(t, got, "version") != "8.12" || field(t, got, "persistence") != true {
				t.Errorf("GET = %q, want a running redis 8.12, persistence true", got.body)
			}
			c, ok := s.runtime.databaseContainer(id)
			switch {
			case !ok:
				t.Fatalf("no container runs Database %s", id)
			case c.image != "redis:8.12":
				t.Errorf("image = %q, want redis:8.12", c.image)
			case c.port != 0:
				t.Errorf("published port %d, want none", c.port)
			case c.network != "pantalan-"+s.project() || c.alias != "shop-cache":
				t.Errorf("on %q as %q, want the Project's network as shop-cache", c.network, c.alias)
			case len(c.mounts) != 1 || c.mounts[0].Path != "/data" || c.mounts[0].Volume == "":
				t.Errorf("mounts = %+v, want one named volume at /data", c.mounts)
			case c.memory != size.memory:
				t.Errorf("memory = %d, want %d", c.memory, size.memory)
			}
			for _, want := range [][]string{
				{"--requirepass", "Secret123abc"},
				{"--appendonly", "yes"},
				{"--appendfsync", "everysec"},
				{"--save", ""},
				{"--maxmemory", size.maxMemory},
				{"--maxmemory-policy", "noeviction"},
				{"--maxclients", size.clients},
			} {
				if !containsRun(c.args, want) {
					t.Errorf("args = %q, want %q among them", c.args, want)
				}
			}
			conn := s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken))
			if field(t, conn, "url") != "redis://default:Secret123abc@shop-cache:6379" || field(t, conn, "password") != "Secret123abc" {
				t.Errorf("GET connection = %q, want the redis URL on port 6379", conn.body)
			}
		})
	}
}

func TestARedisDatabasesSettingsAreChecked(t *testing.T) {
	s := newSeam(t)
	for _, tc := range []struct{ desc, body, field, says string }{
		{"no persistence", redisBody(s.project(), "main", "persistence", ""), "persistence", "required"},
		{"a null persistence", redisBody(s.project(), "main", "persistence", "null"), "persistence", "required"},
		{"a username", redisBody(s.project(), "main", "username", `"shop"`), "username", "Redis"},
		{"a database name", redisBody(s.project(), "main", "database_name", `"shop"`), "database_name", "Redis"},
		{"Redis 7.4", redisBody(s.project(), "main", "version", `"7.4"`), "version", "8.4, 8.6, 8.8, 8.10, 8.12"},
		{"a PostgreSQL version", redisBody(s.project(), "main", "version", `"17"`), "version", "8.4, 8.6, 8.8, 8.10, 8.12"},
		{"a password with a quote", redisBody(s.project(), "main", "password", `"Secret123'"`), "password", "letters and digits"},
		{"no password", redisBody(s.project(), "main", "password", ""), "password", "letters and digits"},
		{"persistence on PostgreSQL", databaseBody(s.project(), "main", "persistence", "true"), "persistence", "Redis"},
		{"persistence off on PostgreSQL", databaseBody(s.project(), "main", "persistence", "false"), "persistence", "Redis"},
		{"persistence on MariaDB", mariaDBBody(s.project(), "main", "persistence", "true"), "persistence", "Redis"},
		{"an unknown engine", databaseBody(s.project(), "main", "engine", `"valkey"`), "engine", "redis"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			got := s.do(http.MethodPost, "/api/v1/databases", tc.body, withToken(adminToken))
			if got.status != http.StatusBadRequest || fieldOf(t, got) != tc.field || !strings.Contains(field(t, got, "error").(string), tc.says) {
				t.Errorf("POST with %s = %d %q, want 400 about %s saying %q", tc.desc, got.status, got.body, tc.field, tc.says)
			}
		})
	}
	if got := s.get("/api/v1/databases", withToken(adminToken)); got.body != "[]\n" {
		t.Errorf("GET /api/v1/databases after refusals = %q, want []", got.body)
	}
}

func TestPersistenceIsAbsentFromThePostgreSQLAndMariaDBDatabasesJSON(t *testing.T) {
	s := newSeam(t)
	for engine, body := range map[string]string{"postgresql": databaseBody(s.project(), "pg"), "mariadb": mariaDBBody(s.project(), "maria")} {
		created := s.do(http.MethodPost, "/api/v1/databases", body, withToken(adminToken))
		got := s.waitForDatabase(field(t, created, "id").(string))
		if strings.Contains(created.body+got.body, "persistence") {
			t.Errorf("a %s Database's JSON = %q, want no persistence", engine, got.body)
		}
	}
}

// runningRedis creates a Redis Database named main and waits for it to run.
func (s *seam) runningRedis(overrides ...string) string {
	s.t.Helper()
	return s.runningDatabaseFrom(redisBody(s.project(), "main", overrides...))
}

func TestARedisDatabaseStopsStartsRestartsAndChangesSizeOnItsVolumeAndIsDeletedWithIt(t *testing.T) {
	s := newSeam(t)
	id := s.runningRedis()
	volume := s.volumeOf(id)
	s.runtime.writeVolume(volume, "orders")

	s.databaseAction(id, "stop")
	s.databaseAction(id, "start")
	s.waitForDatabase(id)
	s.databaseAction(id, "restart")
	s.waitForDatabase(id)
	if got := s.changeSize(id, "medium"); got.status != http.StatusOK {
		t.Fatalf("PUT size = %d %q, want 200", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "persistence") != true {
		t.Errorf("GET after all of them = %q, want running, persistence true", got.body)
	}
	if c, _ := s.runtime.databaseContainer(id); !containsRun(c.args, []string{"--maxmemory", "384mb"}) || s.volumeOf(id) != volume {
		t.Errorf("args = %q on %q, want Medium's memory limit on the same volume", c.args, s.volumeOf(id))
	}
	if data := s.runtime.volume(volume); data != "orders" {
		t.Errorf("volume = %q, want the data kept", data)
	}

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE = %d %q, want 204", got.status, got.body)
	}
	if data := s.runtime.volume(volume); data != "" {
		t.Errorf("volume after Delete = %q, want it removed", data)
	}
}

func TestARedisDatabaseWithPersistenceOffStopsStartsRestartsChangesSizeAndIsDeletedWithNoVolume(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseFrom(redisBody(s.project(), "main", persistenceOff...))

	s.databaseAction(id, "stop")
	s.databaseAction(id, "start")
	s.waitForDatabase(id)
	s.databaseAction(id, "restart")
	s.waitForDatabase(id)
	if got := s.do(http.MethodPut, "/api/v1/databases/"+id+"/size", `{"size":"medium","persistence":true}`, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("PUT size with persistence = %d %q, want 400: nothing changes it", got.status, got.body)
	}
	if got := s.changeSize(id, "medium"); got.status != http.StatusOK {
		t.Fatalf("PUT size = %d %q, want 200", got.status, got.body)
	}
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" || field(t, got, "persistence") != false {
		t.Errorf("GET after all of them = %q, want running, persistence false", got.body)
	}
	if c, _ := s.runtime.databaseContainer(id); !containsRun(c.args, []string{"--maxmemory", "384mb"}) || len(c.mounts) != 0 {
		t.Errorf("args = %q with mounts %+v, want Medium's memory limit and no mount", c.args, c.mounts)
	}
	if got := s.get("/api/v1/databases/"+id+"/storage", withToken(adminToken)); got.status != http.StatusOK || field(t, got, "used") != float64(0) {
		t.Errorf("GET storage = %d %q, want 200 and none used", got.status, got.body)
	}
	if s.runtime.hasVolume("pantalan-db-" + id) {
		t.Error("a volume exists for it, want none")
	}

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE = %d %q, want 204", got.status, got.body)
	}
	if _, ok := s.runtime.databaseContainer(id); ok {
		t.Error("its container is still there after Delete")
	}
}

func TestARedisDatabaseWithPersistenceOffThatFailedItsFirstStartStartsAgain(t *testing.T) {
	s := newSeam(t)
	s.runtime.crashSaying("Fatal: can't open the log file\n")
	created := s.do(http.MethodPost, "/api/v1/databases", redisBody(s.project(), "main", persistenceOff...), withToken(adminToken))
	id := field(t, created, "id").(string)
	if got := s.waitForDatabase(id); field(t, got, "state") != "failed" {
		t.Fatalf("GET = %q, want failed", got.body)
	}
	s.runtime.stopCrashing()

	s.databaseAction(id, "start")
	if got := s.waitForDatabase(id); field(t, got, "state") != "running" {
		t.Errorf("GET after Start = %q, want running", got.body)
	}
}

func TestARedisDatabaseThatNeverAnswersFailsWithItsLogsLastLines(t *testing.T) {
	s := newSeam(t)
	s.runtime.execAnswers(1, "")
	created := s.do(http.MethodPost, "/api/v1/databases", redisBody(s.project(), "main"), withToken(adminToken))
	id := field(t, created, "id").(string)
	s.clock.waitForTimer(t)
	s.runtime.printErr("pantalan-db-"+id, "Loading DB in memory...\n")
	s.clock.advance(2 * time.Minute)
	if got := s.waitForDatabase(id); field(t, got, "state") != "failed" || !strings.Contains(field(t, got, "error").(string), "Loading DB in memory...") {
		t.Errorf("GET after 2 minutes = %q, want failed with the log's last lines", got.body)
	}
}

func TestEveryBackupRouteRefusesARedisDatabase(t *testing.T) {
	s := newSeam(t)
	id := s.runningRedis()
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/backups", ""},
		{http.MethodGet, "/backups", ""},
		{http.MethodGet, "/backups/b1/download", ""},
		{http.MethodPost, "/backups/b1/restore", ""},
		{http.MethodDelete, "/backups/b1", ""},
		{http.MethodPut, "/backup-schedule", `{"daily_backups":true,"keep_backups":7}`},
		{http.MethodPut, "/backup-schedule", `{"daily_backups":false,"keep_backups":0}`},
	} {
		got := s.do(tc.method, "/api/v1/databases/"+id+tc.path, tc.body, withToken(adminToken))
		if got.status != http.StatusConflict || !strings.Contains(got.body, "a Redis Database has no Backups") {
			t.Errorf("%s %s %s = %d %q, want 409 saying a Redis Database has no Backups", tc.method, tc.path, tc.body, got.status, got.body)
		}
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "daily_backups") != false {
		t.Errorf("GET after the refusals = %q, want daily_backups false", got.body)
	}
}

func TestTheDailyScheduleSkipsARedisDatabaseWithNoNotification(t *testing.T) {
	s := newSeam(t)
	redis, pg := s.runningRedis(), s.runningDatabaseID("pg")
	// No route switches it on, so the store does.
	if err := s.store.SetDatabaseBackupSchedule(t.Context(), redis, true, 7); err != nil {
		t.Fatal(err)
	}
	tick(s.backupTicks)
	s.databaseAction(redis, "stop")
	s.advanceTo(3, 2, 0)
	tick(s.backupTicks)

	s.wantScheduled(pg, "beside a Redis Database", "2026-01-03T02:00:00Z done", "2026-01-02T03:04:05Z done")
	if ns := s.listNotifications(); len(ns) != 0 {
		t.Errorf("Notifications = %+v, want none", ns)
	}
	if bs, err := s.store.ListBackups(t.Context(), redis); err != nil || len(bs) != 0 {
		t.Errorf("the Redis Database's Backups = %+v, %v; want none", bs, err)
	}
}

func TestAProjectWithOnlyRedisDatabasesHasNoAdminTool(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningRedis()
	for _, path := range []string{pgAdminPath(s.project()), phpMyAdminPath(s.project())} {
		if got := s.toolGet(path, session); got.status != http.StatusNotFound {
			t.Errorf("GET %s = %d %q, want 404", path, got.status, got.body)
		}
	}
}

func TestTheAdminToolsLeaveOutTheProjectsRedisDatabases(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabaseFrom(databaseBody(s.project(), "orders"))
	s.runningDatabaseFrom(mariaDBBody(s.project(), "blog"))
	s.runningDatabaseFrom(redisBody(s.project(), "cache", "password", `"Redis789ghi"`))

	for _, tool := range []struct{ path, label, lists string }{
		{pgAdminPath(s.project()), "pantalan.pgadmin", "orders"},
		{phpMyAdminPath(s.project()), "pantalan.phpmyadmin", "blog"},
	} {
		s.openedTool(tool.path, session)
		config := s.toolConfig(tool.label)
		if !strings.Contains(config, tool.lists) || strings.Contains(config, "cache") || strings.Contains(config, "Redis789ghi") {
			t.Errorf("%s's config = %s, want %s and no Redis Database", tool.label, config, tool.lists)
		}
	}
}

func TestARedisDatabaseHasNoAdminTool(t *testing.T) {
	s := newSeam(t)
	id := s.runningRedis()
	if got := s.get("/api/v1/databases/"+id+"/admin-tool", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "no admin tool") {
		t.Errorf("GET admin-tool = %d %q, want 409 saying it has no admin tool", got.status, got.body)
	}
}

func TestChangingARedisDatabasesPasswordKeepsItsContainerAndHoldsInTheNextOne(t *testing.T) {
	for name, persistence := range map[string][]string{"Persistence on": nil, "Persistence off": persistenceOff} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			id := s.runningDatabaseFrom(redisBody(s.project(), "main", persistence...))
			started, _ := s.runtime.databaseContainer(id)
			const next = "N3wPassword"

			s.runtime.execAnswers(0, "OK\n")
			if got := s.changePassword(id, next); got.status != http.StatusNoContent {
				t.Fatalf("POST password = %d %q, want 204", got.status, got.body)
			}
			got := s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken))
			if field(t, got, "password") != next || field(t, got, "url") != "redis://default:"+next+"@main:6379" {
				t.Errorf("GET connection after the change = %q, want the new password, in the URL too", got.body)
			}
			now, _ := s.runtime.databaseContainer(id)
			if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "state") != "running" || now.id != started.id {
				t.Errorf("GET after the change = %q in container %s, want running in %s still", got.body, now.id, started.id)
			}

			s.databaseAction(id, "restart")
			s.waitForDatabase(id)
			if c, _ := s.runtime.databaseContainer(id); !containsRun(c.args, []string{"--requirepass", next}) {
				t.Errorf("args after a Restart = %q, want the new password", c.args)
			}
			s.changeSize(id, "medium")
			s.waitForDatabase(id)
			if c, _ := s.runtime.databaseContainer(id); !containsRun(c.args, []string{"--requirepass", next}) || !containsRun(c.args, []string{"--maxmemory", "384mb"}) {
				t.Errorf("args after a Size change = %q, want the new password at Medium", c.args)
			}
		})
	}
}

func TestARedisDatabasesPasswordChangeIsRefusedUnlessItRunsAndRedisTakesIt(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	id := s.runningRedis()
	const next = "N3wPassword"

	if got := s.changePassword(id, "not-alphanumeric!"); got.status != http.StatusBadRequest || !strings.Contains(got.body, "letters and digits") {
		t.Errorf("POST a password with symbols = %d %q, want 400 naming the rule", got.status, got.body)
	}
	s.appNode(node).execAnswers(1, "NOAUTH Authentication required.")
	if got := s.changePassword(id, next); got.status/100 != 5 {
		t.Errorf("POST password Redis refuses = %d %q, want a server error", got.status, got.body)
	}
	s.appNode(node).execAnswers(0, "")

	upgrade := s.startRefresh(agent)
	if got := s.changePassword(id, next); got.status != http.StatusConflict || !strings.Contains(got.body, "node-b") {
		t.Errorf("POST password during a Node refresh = %d %q, want 409 naming node-b", got.status, got.body)
	}
	close(upgrade.release)
	s.waitRefreshed(node)

	s.databaseAction(id, "stop")
	if got := s.changePassword(id, next); got.status != http.StatusConflict || !strings.Contains(got.body, "isn't running") {
		t.Errorf("POST password of a stopped Database = %d %q, want 409, not running", got.status, got.body)
	}
	if got := s.passwordOf(id); got != "Secret123abc" {
		t.Errorf("password after the refused changes = %q, want it as it was", got)
	}
}

func TestARedisDatabasesUsageHasItsOpenConnectionsAndDataSizeWithPersistenceOnAndOff(t *testing.T) {
	for _, persistence := range []string{"true", "false"} {
		t.Run(persistence, func(t *testing.T) {
			s := newSeam(t)
			id := s.runningRedis("persistence", persistence, "size", `"medium"`)
			s.docker.change(func(d *fakeDocker) {
				d.summary.Containers = []nodeinfo.Container{{ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: id}}}
				d.stats = map[string]nodeinfo.ContainerStats{"c-db": {MemUsed: 50 << 20, MemLimit: 512 << 20}}
			})
			s.runtime.execAnswers(0, "12 3000000\n")
			s.usageMinute()

			for _, rng := range []string{"1h", "7d"} {
				u := s.usage("/api/v1/databases/"+id+"/usage", rng)
				b := u.Buckets[len(u.Buckets)-1]
				if u.MaxConnections != 50 || val(b.Connections) != 12 || val(b.DataBytes) != 3000000 || val(b.MemoryUsed) != 50<<20 {
					t.Errorf("%s: the last group = %v of %d connections, %v bytes, %v memory; want 12 of 50, 3000000 and 50 MiB",
						rng, val(b.Connections), u.MaxConnections, val(b.DataBytes), val(b.MemoryUsed))
				}
			}
		})
	}
}

func TestARedisDatabasesSizeCountsInItsNodesCommittedMemory(t *testing.T) {
	s := newSeam(t)
	s.runningRedis("size", `"medium"`)
	if got := s.get(capacityOf(s.project()), withToken(adminToken)); field(t, got, "committed_memory") != float64(512<<20) {
		t.Errorf("GET capacity = %d %q, want the Medium Redis Database's 512 MB committed", got.status, got.body)
	}
}
