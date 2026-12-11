package docker

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Against the Docker on this machine, when there is one: each engine's
// usage query, run as Pantalan runs it, counts a connection held open
// and the data written, and its output parses.
func TestADatabasesUsageQueryCountsItsOpenConnectionsAndDataSize(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for _, tc := range []struct {
		engine  domain.Engine
		version string
		// hold keeps a connection open as the user; fill writes about
		// 2 MB of data.
		hold, fill []string
	}{
		{domain.EnginePostgreSQL, "17",
			[]string{"psql", "-U", "shop", "-d", "shop", "-c", "SELECT pg_sleep(120)"},
			[]string{"psql", "-U", "shop", "-d", "shop", "-c", "CREATE TABLE big AS SELECT repeat('x', 1000) AS v FROM generate_series(1, 2000)"}},
		{domain.EngineMariaDB, "13.1",
			[]string{"mariadb", "-h127.0.0.1", "-ushop", "-pSecret123abc", "-D", "shop", "-e", "SELECT SLEEP(120)"},
			[]string{"mariadb", "-h127.0.0.1", "-ushop", "-pSecret123abc", "-D", "shop", "-e",
				"CREATE TABLE big (v TEXT) SELECT REPEAT('x', 1000) AS v FROM seq_1_to_2000; ANALYZE TABLE big"}},
	} {
		t.Run(string(tc.engine), func(t *testing.T) {
			t.Parallel()
			r := New()
			db := domain.Database{ID: domain.NewID(), ProjectID: "test-" + domain.NewID(), Name: "main", Engine: tc.engine, Version: tc.version, Size: domain.SizeSmall,
				Username: "shop", DatabaseName: "shop", Password: "Secret123abc", RootPassword: "Root123abc"}
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
			})
			usage := func() (connections, data uint64) {
				t.Helper()
				code, out, err := r.Exec(t.Context(), spec.Name, service.DatabaseUsageCommand(db))
				if err != nil || code != 0 {
					t.Fatalf("usage query = %d %q, %v", code, out, err)
				}
				connections, data, err = service.ParseDatabaseUsage(out)
				if err != nil {
					t.Fatal(err)
				}
				return connections, data
			}
			startHealthy(t, r, db)
			idle, empty := usage()
			if idle != 0 || empty == 0 {
				t.Errorf("before = %d connections, %d bytes; want none open, its own left out, and some data", idle, empty)
			}

			if code, out, err := r.Exec(t.Context(), spec.Name, tc.fill); err != nil || code != 0 {
				t.Fatalf("fill = %d %q, %v", code, out, err)
			}
			go func() { _, _, _ = r.Exec(cleanup, spec.Name, tc.hold) }() // ends with the container
			deadline := time.Now().Add(30 * time.Second)
			for {
				connections, data := usage()
				if connections == 1 && data >= empty+2_000_000 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("after = %d connections, %d bytes; want 1, and at least 2 MB more than %d", connections, data, empty)
				}
				time.Sleep(200 * time.Millisecond)
			}
		})
	}
}
