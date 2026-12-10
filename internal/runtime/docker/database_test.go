package docker

import (
	"context"
	"os/exec"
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
			if err := r.EnsureNetwork(t.Context(), spec.Network, nil); err != nil {
				t.Fatalf("EnsureNetwork: %v", err)
			}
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

// startHealthy starts db's container and waits up to 3 minutes for its
// health check to pass.
func startHealthy(t *testing.T, r *Runtime, db domain.Database) service.Container {
	t.Helper()
	ctr, err := r.Start(t.Context(), service.DatabaseContainer(db))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		code, out, err := r.Exec(t.Context(), ctr.ID, service.DatabaseHealthCheck(db))
		if err == nil && code == 0 {
			return ctr
		}
		if time.Now().After(deadline) {
			logs, _ := r.Logs(t.Context(), ctr.ID, 20)
			t.Fatalf("health check still failing after 3m: %d %q, %v; logs:\n%s", code, out, err, logs)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
