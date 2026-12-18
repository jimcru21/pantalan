package docker

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Against the Docker on this machine, when there is one: a PostgreSQL
// Database run as Pantalan runs it, on each of the image's two data
// layouts (17 and earlier, 18 and later).
func TestAPostgreSQLDatabaseGetsHealthyAndKeepsItsDataInANewContainer(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, version := range []string{"17", "18"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			r := New()
			db := domain.Database{ID: domain.NewID(), ProjectID: "test-" + domain.NewID(), Name: "main", Engine: domain.EnginePostgreSQL, Version: version,
				Username: "shop", DatabaseName: "shop", Password: "Secret123abc"}
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			psql := func(sql string) string {
				t.Helper()
				code, out, err := r.Exec(t.Context(), spec.Name, []string{"psql", "-U", "shop", "-d", "shop", "-tAc", sql})
				if err != nil || code != 0 {
					t.Fatalf("psql %q = %d %q, %v", sql, code, out, err)
				}
				return strings.TrimSpace(out)
			}

			ctr := startHealthy(t, r, db)
			if ctr.Upstream != "" {
				t.Errorf("Upstream = %q, want none: a Database publishes no port", ctr.Upstream)
			}
			if out, _ := exec.Command("docker", "port", spec.Name).Output(); len(out) != 0 {
				t.Errorf("docker port = %q, want nothing published", out)
			}
			if logs, err := r.Logs(t.Context(), spec.Name, 50); err != nil || !strings.Contains(logs, "database system is ready to accept connections") {
				t.Errorf("Logs = %q, %v; want the engine saying it is ready", logs, err)
			}
			if code, _, err := r.Exec(t.Context(), spec.Name, []string{"sh", "-c", "exit 3"}); err != nil || code != 3 {
				t.Errorf("Exec of exit 3 = %d, %v; want 3", code, err)
			}
			psql("CREATE TABLE kept (v text); INSERT INTO kept VALUES ('still here')")

			if err := r.Remove(t.Context(), spec.Name); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			startHealthy(t, r, db)
			if got := psql("SELECT v FROM kept"); got != "still here" {
				t.Errorf("in a new container on the same volume, SELECT = %q, want still here", got)
			}

			if out, _ := exec.Command("docker", "inspect", "--format", "{{.Config.StopTimeout}} {{.HostConfig.RestartPolicy.Name}}", spec.Name).Output(); strings.TrimSpace(string(out)) != "120 unless-stopped" {
				t.Errorf("stop timeout and restart policy = %q, want 120 unless-stopped", out)
			}
			if err := r.Stop(t.Context(), spec.Name); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if running, err := r.Running(t.Context(), spec.Name); err != nil || running {
				t.Errorf("Running after Stop = %v, %v; want false", running, err)
			}
			if logs, _ := r.Logs(t.Context(), spec.Name, 20); !strings.Contains(logs, "database system is shut down") {
				t.Errorf("Logs after Stop = %q, want a clean shutdown", logs)
			}
			if err := r.Remove(t.Context(), spec.Name); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			for range 2 { // the second time, there is none
				if err := r.Stop(t.Context(), spec.Name); err != nil {
					t.Errorf("Stop of no container: %v", err)
				}
				if err := r.RemoveVolume(t.Context(), spec.Mounts[0].Volume); err != nil {
					t.Errorf("RemoveVolume: %v", err)
				}
			}
			if exec.Command("docker", "volume", "inspect", spec.Mounts[0].Volume).Run() == nil {
				t.Error("the volume is still there after RemoveVolume")
			}
		})
	}
}

// Against the Docker on this machine, when there is one: a MariaDB
// Database run as Pantalan runs it, on the oldest and newest versions
// Pantalan supports.
func TestAMariaDBDatabaseGetsHealthyAndKeepsItsDataInANewContainer(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, version := range []string{"10.11", "13.1"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			r := New()
			db := domain.Database{ID: domain.NewID(), ProjectID: "test-" + domain.NewID(), Name: "main", Engine: domain.EngineMariaDB, Version: version,
				Username: "shop", DatabaseName: "shop", Password: "Secret123abc", RootPassword: "Root123abc"}
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			// sql runs statements as user over TCP, as an App would, and
			// returns their output and exit code.
			sql := func(user, password, stmt string) (int, string) {
				t.Helper()
				code, out, err := r.Exec(t.Context(), spec.Name, []string{"mariadb", "-h127.0.0.1", "-u" + user, "-p" + password, "-D", "shop", "-NBe", stmt})
				if err != nil {
					t.Fatalf("mariadb %q: %v", stmt, err)
				}
				return code, strings.TrimSpace(out)
			}

			ctr := startHealthy(t, r, db)
			if ctr.Upstream != "" {
				t.Errorf("Upstream = %q, want none: a Database publishes no port", ctr.Upstream)
			}
			if out, _ := exec.Command("docker", "port", spec.Name).Output(); len(out) != 0 {
				t.Errorf("docker port = %q, want nothing published", out)
			}
			if code, out := sql("shop", "Secret123abc", "CREATE TABLE kept (v text); INSERT INTO kept VALUES ('still here')"); code != 0 {
				t.Fatalf("CREATE TABLE as the user = %d %q", code, out)
			}
			if code, _ := sql("shop", "Secret123abc", "CREATE DATABASE other"); code == 0 {
				t.Error("the user created another database, want it limited to its own")
			}
			if code, _ := sql("root", "Root123abc", "SELECT 1"); code == 0 {
				t.Error("root logged in over TCP, want root only through the container's socket")
			}
			if code, out, err := r.Exec(t.Context(), spec.Name, []string{"mariadb", "-uroot", "-pRoot123abc", "-NBe", "SELECT 1"}); err != nil || code != 0 || strings.TrimSpace(out) != "1" {
				t.Errorf("root inside the container = %d %q, %v; want it logged in", code, out, err)
			}

			if err := r.Remove(t.Context(), spec.Name); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			startHealthy(t, r, db)
			if code, got := sql("shop", "Secret123abc", "SELECT v FROM kept"); code != 0 || got != "still here" {
				t.Errorf("in a new container on the same volume, SELECT = %d %q, want still here", code, got)
			}
			// From another container on the Project's network, as an App
			// reaches it: its Internal name, port 3306.
			if out, err := exec.Command("docker", "run", "--rm", "--network", spec.Network, spec.Image,
				"mariadb", "-h"+spec.Alias, "-P3306", "-ushop", "-pSecret123abc", "-D", "shop", "-NBe", "SELECT v FROM kept").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "still here" {
				t.Errorf("from the Project's network at %s:3306, SELECT = %q, %v; want still here", spec.Alias, out, err)
			}
			if err := r.Stop(t.Context(), spec.Name); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if logs, _ := r.Logs(t.Context(), spec.Name, 20); !strings.Contains(logs, "Shutdown complete") {
				t.Errorf("Logs after Stop = %q, want a clean shutdown", logs)
			}
		})
	}
}

// Against the Docker on this machine, when there is one: a Redis Database
// with Persistence on run as Pantalan runs it, on the oldest and newest
// versions Pantalan supports.
func TestARedisDatabaseGetsHealthyAndKeepsItsDataInANewContainer(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, version := range []string{"8.4", "8.12"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			r := New()
			persistence := true
			db := domain.Database{ID: domain.NewID(), ProjectID: "test-" + domain.NewID(), Name: "main", Engine: domain.EngineRedis, Version: version,
				Size: domain.SizeSmall, Password: "Secret123abc", Persistence: &persistence}
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			redis := func(args ...string) string {
				t.Helper()
				code, out, err := r.Exec(t.Context(), spec.Name, append([]string{"redis-cli", "--no-auth-warning", "-a", "Secret123abc"}, args...))
				if err != nil || code != 0 {
					t.Fatalf("redis-cli %q = %d %q, %v", args, code, out, err)
				}
				return strings.TrimSpace(out)
			}
			healthy := func(db domain.Database) bool {
				t.Helper()
				code, _, err := r.Exec(t.Context(), spec.Name, service.DatabaseHealthCheck(db))
				if err != nil {
					t.Fatalf("health check: %v", err)
				}
				return code == 0
			}

			if ctr := startHealthy(t, r, db); ctr.Upstream != "" {
				t.Errorf("Upstream = %q, want none: a Database publishes no port", ctr.Upstream)
			}
			if out, _ := exec.Command("docker", "port", spec.Name).Output(); len(out) != 0 {
				t.Errorf("docker port = %q, want nothing published", out)
			}
			refused := db
			refused.Password = "Wrong123abc"
			if healthy(refused) {
				t.Error("the health check passed with a password Redis refuses")
			}
			if code, out, err := r.Exec(t.Context(), spec.Name, []string{"redis-cli", "GET", "kept"}); err != nil || !strings.Contains(out, "NOAUTH") {
				t.Errorf("GET with no password = %d %q, %v; want it refused", code, out, err)
			}

			// 200 keys, then rewritten into one file, whose loading can be
			// slowed down per key.
			redis("EVAL", "for i = 1, 200 do redis.call('SET', 'k' .. i, string.rep('x', 1000)) end", "0")
			redis("BGREWRITEAOF")
			deadline := time.Now().Add(30 * time.Second)
			for info := ""; !strings.Contains(info, "aof_rewrite_in_progress:0") || !strings.Contains(info, "aof_rewrite_scheduled:0"); info = redis("INFO", "persistence") {
				if time.Now().After(deadline) {
					t.Fatalf("the rewrite hasn't ended after 30s: %s", info)
				}
				time.Sleep(100 * time.Millisecond)
			}
			redis("SET", "kept", "still here")
			if err := r.Remove(t.Context(), spec.Name); err != nil {
				t.Fatalf("Remove: %v", err)
			}

			slow := spec
			slow.Args = append(slices.Clone(spec.Args), "--key-load-delay", "50000", "--loading-process-events-interval-bytes", "1024")
			if _, err := r.Start(t.Context(), slow); err != nil {
				t.Fatalf("Start: %v", err)
			}
			deadline = time.Now().Add(30 * time.Second)
			for {
				// The check first: what is still loading after it was during it.
				passed := healthy(db)
				_, out, _ := r.Exec(t.Context(), spec.Name, []string{"redis-cli", "--no-auth-warning", "-a", "Secret123abc", "PING"})
				if strings.Contains(out, "LOADING") {
					if passed {
						t.Error("the health check passed while Redis was loading its data")
					}
					break
				}
				if passed || time.Now().After(deadline) {
					t.Fatalf("PING = %q, want to see Redis loading its data", out)
				}
				time.Sleep(50 * time.Millisecond)
			}
			if err := r.Remove(t.Context(), spec.Name); err != nil {
				t.Fatalf("Remove: %v", err)
			}

			startHealthy(t, r, db)
			if got := redis("GET", "kept"); got != "still here" {
				t.Errorf("in a new container on the same volume, GET = %q, want still here", got)
			}
			if got := redis("DBSIZE"); got != "201" {
				t.Errorf("in a new container on the same volume, DBSIZE = %q, want 201", got)
			}
			// From another container on the Project's network, as an App
			// reaches it: its Connection URL.
			if out, err := exec.Command("docker", "run", "--rm", "--network", spec.Network, spec.Image,
				"redis-cli", "--no-auth-warning", "-u", service.ConnectionURL(db), "GET", "kept").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "still here" {
				t.Errorf("from the Project's network at the Connection URL, GET = %q, %v; want still here", out, err)
			}
			if err := r.Stop(t.Context(), spec.Name); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if logs, _ := r.Logs(t.Context(), spec.Name, 20); !strings.Contains(logs, "ready to exit, bye bye") {
				t.Errorf("Logs after Stop = %q, want a clean shutdown", logs)
			}
		})
	}
}

// Against the Docker on this machine, when there is one: a Redis Database
// with Persistence off comes back empty, in the same container as after a
// Crash and in a new one, and leaves no volume. 8.4's image, unlike the
// later ones, declares a volume at /data: Docker gives its container an
// anonymous one, which has to stay empty and go with the container.
func TestARedisDatabaseWithPersistenceOffKeepsNothing(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, version := range []string{"8.4", "8.12"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			r := New()
			persistence := false
			db := domain.Database{ID: domain.NewID(), ProjectID: "test-" + domain.NewID(), Name: "main", Engine: domain.EngineRedis, Version: version,
				Size: domain.SizeSmall, Password: "Secret123abc", Persistence: &persistence}
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.RemoveLabelled(cleanup, domain.DatabaseLabel, db.ID)
				_ = r.RemoveVolume(cleanup, spec.Name)
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			run := func(want string, cmd ...string) {
				t.Helper()
				if code, out, err := r.Exec(t.Context(), spec.Name, cmd); err != nil || code != 0 || strings.TrimSpace(out) != want {
					t.Fatalf("%q = %d %q, %v; want %q", cmd, code, out, err, want)
				}
			}
			redis := func(want string, args ...string) {
				t.Helper()
				run(want, append([]string{"redis-cli", "--no-auth-warning", "-a", "Secret123abc"}, args...)...)
			}

			startHealthy(t, r, db)
			for name, value := range map[string]string{"appendonly": "no", "save": "", "maxmemory": "201326592", "maxmemory-policy": "allkeys-lru", "maxclients": "30"} {
				redis(strings.TrimSpace(name+"\n"+value), "CONFIG", "GET", name)
			}
			redis("OK", "SET", "kept", "gone")
			if err := r.Stop(t.Context(), spec.Name); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if err := r.Resume(t.Context(), spec.Name); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			waitHealthy(t, r, db, spec.Name)
			redis("0", "DBSIZE")
			run("", "ls", "-A", "/data")

			redis("OK", "SET", "kept", "gone")
			mounted, err := exec.Command("docker", "inspect", "--format", "{{range .Mounts}}{{.Name}} {{end}}", spec.Name).Output()
			if err != nil {
				t.Fatalf("inspect: %v", err)
			}
			if version != "8.4" && len(strings.Fields(string(mounted))) != 0 {
				t.Errorf("mounts = %q, want none", mounted)
			}
			if err := r.RemoveLabelled(t.Context(), domain.DatabaseLabel, db.ID); err != nil {
				t.Fatalf("RemoveLabelled: %v", err)
			}
			for _, volume := range append(strings.Fields(string(mounted)), spec.Name) {
				if exec.Command("docker", "volume", "inspect", volume).Run() == nil {
					t.Errorf("volume %s is there after its container went, want none", volume)
				}
			}
			// As Delete and a start after a failed first one do.
			if err := r.RemoveVolume(t.Context(), spec.Name); err != nil {
				t.Errorf("RemoveVolume with no volume = %v, want no error", err)
			}
			startHealthy(t, r, db)
			redis("0", "DBSIZE")
		})
	}
}

// Against the Docker on this machine, when there is one: a Backup's dump
// of each engine, streamed out of the container as Pantalan takes it,
// is a whole dump of the Database's data that passes Pantalan's check.
func TestABackupOfEitherEngineStreamsAValidDump(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, db := range []domain.Database{
		{Engine: domain.EnginePostgreSQL, Version: "18"},
		{Engine: domain.EngineMariaDB, Version: "13.1", RootPassword: "Root123abc"},
	} {
		t.Run(string(db.Engine), func(t *testing.T) {
			t.Parallel()
			r := New()
			db.ID, db.ProjectID, db.Name = domain.NewID(), "test-"+domain.NewID(), "main"
			db.Username, db.DatabaseName, db.Password = "shop", "shop", "Secret123abc"
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			startHealthy(t, r, db)
			insert := []string{"psql", "-U", "shop", "-d", "shop", "-c", "CREATE TABLE kept (v text); INSERT INTO kept VALUES ('still here')"}
			if db.Engine == domain.EngineMariaDB {
				insert = []string{"mariadb", "-h127.0.0.1", "-ushop", "-pSecret123abc", "-D", "shop", "-e", "CREATE TABLE kept (v text); INSERT INTO kept VALUES ('still here')"}
			}
			if code, out, err := r.Exec(t.Context(), spec.Name, insert); err != nil || code != 0 {
				t.Fatalf("insert = %d %q, %v", code, out, err)
			}

			var dump bytes.Buffer
			code, stderr, err := r.ExecStream(t.Context(), spec.Name, service.BackupCommand(db), nil, &dump)
			if err != nil || code != 0 {
				t.Fatalf("ExecStream of the dump = %d %q, %v; want exit 0", code, stderr, err)
			}
			if !service.ValidDump(db.Engine, dump.Bytes()) {
				t.Errorf("the dump fails Pantalan's check; it ends %q", dump.Bytes()[max(0, dump.Len()-200):])
			}
			if db.Engine == domain.EngineMariaDB {
				if !strings.Contains(dump.String(), "still here") || !strings.Contains(dump.String(), "CREATE DATABASE") {
					t.Errorf("the dump = %q, want the database created and its row", dump.String())
				}
				return
			}
			// pg_restore reads the archive whole, table data included,
			// into a script.
			list := exec.Command("docker", "exec", "-i", spec.Name, "pg_restore", "--file=-")
			list.Stdin = &dump
			if out, err := list.CombinedOutput(); err != nil || !strings.Contains(string(out), "still here") {
				t.Errorf("pg_restore of the dump = %q, %v; want the row in it", out, err)
			}

			if code, stderr, _ := r.ExecStream(t.Context(), spec.Name, []string{"sh", "-c", "echo out; echo err >&2; exit 3"}, nil, &dump); code != 3 || stderr != "err\n" {
				t.Errorf("ExecStream of exit 3 = %d %q, want 3 and its stderr apart", code, stderr)
			}
		})
	}
}

// Against the Docker on this machine, when there is one: a restore of
// each engine, fed a dump on stdin as Pantalan feeds a Backup, brings the
// old data back; a PostgreSQL restore made to fail leaves the data as it
// was.
func TestARestoreOfEitherEngineBringsTheOldDataBack(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, db := range []domain.Database{
		{Engine: domain.EnginePostgreSQL, Version: "18"},
		{Engine: domain.EngineMariaDB, Version: "13.1", RootPassword: "Root123abc"},
	} {
		t.Run(string(db.Engine), func(t *testing.T) {
			t.Parallel()
			r := New()
			db.ID, db.ProjectID, db.Name = domain.NewID(), "test-"+domain.NewID(), "main"
			db.Username, db.DatabaseName, db.Password = "shop", "shop", "Secret123abc"
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			startHealthy(t, r, db)
			sql := func(query string) string {
				t.Helper()
				cmd := []string{"psql", "-U", "shop", "-d", "shop", "-tAc", query}
				if db.Engine == domain.EngineMariaDB {
					cmd = []string{"mariadb", "-h127.0.0.1", "-ushop", "-pSecret123abc", "-D", "shop", "-NBe", query}
				}
				code, out, err := r.Exec(t.Context(), spec.Name, cmd)
				if err != nil || code != 0 {
					t.Fatalf("%s = %d %q, %v", query, code, out, err)
				}
				return strings.TrimSpace(out)
			}
			sql("CREATE TABLE kept (v text); INSERT INTO kept VALUES ('old')")
			var dump bytes.Buffer
			if code, stderr, err := r.ExecStream(t.Context(), spec.Name, service.BackupCommand(db), nil, &dump); err != nil || code != 0 {
				t.Fatalf("dump = %d %q, %v", code, stderr, err)
			}
			sql("UPDATE kept SET v = 'new'")

			if code, stderr, err := r.ExecStream(t.Context(), spec.Name, service.RestoreCommand(db), bytes.NewReader(dump.Bytes()), io.Discard); err != nil || code != 0 {
				t.Fatalf("restore = %d %q, %v; want exit 0", code, stderr, err)
			}
			if got := sql("SELECT v FROM kept"); got != "old" {
				t.Errorf("after the restore, SELECT = %q, want old", got)
			}
			if db.Engine == domain.EngineMariaDB {
				return
			}

			sql("UPDATE kept SET v = 'new'")
			cut := dump.Bytes()[:dump.Len()*2/3]
			code, stderr, err := r.ExecStream(t.Context(), spec.Name, service.RestoreCommand(db), bytes.NewReader(cut), io.Discard)
			if err != nil || code == 0 {
				t.Fatalf("restore of a cut dump = %d %q, %v; want it to fail", code, stderr, err)
			}
			if got := sql("SELECT v FROM kept"); got != "new" {
				t.Errorf("after a failed restore, SELECT = %q, want new, untouched", got)
			}
			if got := sql("SELECT count(*) FROM pg_database WHERE datname LIKE 'pantalan%'"); got != "0" {
				t.Errorf("scratch databases left after a failed restore: %s, want none", got)
			}
		})
	}
}

// startHealthy starts db's container and waits up to 3 minutes for its
// health check to pass.
func startHealthy(t *testing.T, r *Runtime, db domain.Database) service.Container {
	t.Helper()
	ctr, err := r.Start(t.Context(), service.DatabaseContainer(db))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHealthy(t, r, db, ctr.ID)
	return ctr
}

// waitHealthy waits up to 3 minutes for the health check of db, which
// runs in the container, to pass.
func waitHealthy(t *testing.T, r *Runtime, db domain.Database, container string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		code, out, err := r.Exec(t.Context(), container, service.DatabaseHealthCheck(db))
		if err == nil && code == 0 {
			return
		}
		if time.Now().After(deadline) {
			logs, _ := r.Logs(t.Context(), container, 20)
			t.Fatalf("health check still failing after 3m: %d %q, %v; logs:\n%s", code, out, err, logs)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
