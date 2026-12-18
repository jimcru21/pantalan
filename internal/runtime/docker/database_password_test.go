package docker

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Against the Docker on this machine, when there is one: a password
// changed as Pantalan changes it, inside the container, takes effect for
// an App on the Project's network: the old one is refused, the new one
// accepted.
func TestAPasswordChangeTakesEffectForEitherEngine(t *testing.T) {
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
			db.Username, db.DatabaseName, db.Password = "shop", "shop", "Old123abc"
			spec := service.DatabaseContainer(db)
			cleanup := context.WithoutCancel(t.Context())
			ensureNetworks(t, r, spec)
			t.Cleanup(func() {
				_ = r.Remove(cleanup, spec.Name)
				_ = exec.Command("docker", "volume", "rm", spec.Mounts[0].Volume).Run()
				_ = r.RemoveNetwork(cleanup, spec.Network)
			})
			startHealthy(t, r, db)
			// connects says whether password logs in as the user from
			// another container on the Project's network, as an App does.
			connects := func(password string) bool {
				t.Helper()
				cmd := []string{"psql", "postgresql://shop:" + password + "@" + spec.Alias + ":5432/shop", "-c", "SELECT 1"}
				if db.Engine == domain.EngineMariaDB {
					cmd = []string{"mariadb", "-h" + spec.Alias, "-P3306", "-ushop", "-p" + password, "-D", "shop", "-e", "SELECT 1"}
				}
				out, err := exec.Command("docker", append([]string{"run", "--rm", "--network", spec.Network, spec.Image}, cmd...)...).CombinedOutput()
				if err != nil && !strings.Contains(string(out), "ccess denied") && !strings.Contains(string(out), "authentication failed") {
					t.Fatalf("connect with %s: %v: %s", password, err, out)
				}
				return err == nil
			}
			if !connects("Old123abc") {
				t.Fatal("the first password is refused before any change")
			}

			if code, out, err := r.Exec(t.Context(), spec.Name, service.PasswordCommand(db, "New456def")); err != nil || code != 0 {
				t.Fatalf("the password change = %d %q, %v; want exit 0", code, out, err)
			}
			if connects("Old123abc") {
				t.Error("the old password still logs in after the change")
			}
			if !connects("New456def") {
				t.Error("the new password is refused after the change")
			}
		})
	}
}

// Against the Docker on this machine, when there is one: a Redis
// Database's password changed as Pantalan changes it takes effect in the
// container already running, keeps what it holds with Persistence off too,
// and holds when Docker starts that container again, as after a Crash or a
// restart of the Node, and in the next container.
func TestARedisPasswordChangeTakesEffectWithoutARestartAndHolds(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	const first, second, third = "Old123abc", "New456def", "Newer789ghi"
	// One Project for them all: each Project takes two of Docker's networks.
	r, project := New(), "test-"+domain.NewID()
	ensureNetworks(t, r, service.DatabaseContainer(domain.Database{ProjectID: project, Engine: domain.EnginePostgreSQL}))
	for _, version := range []string{"8.4", "8.12"} {
		for _, persistence := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s persistence %t", version, persistence), func(t *testing.T) {
				t.Parallel()
				db := domain.Database{ID: domain.NewID(), ProjectID: project, Name: fmt.Sprintf("main %s %t", version, persistence), Engine: domain.EngineRedis, Version: version,
					Size: domain.SizeSmall, Password: first, Persistence: &persistence}
				spec := service.DatabaseContainer(db)
				cleanup := context.WithoutCancel(t.Context())
				t.Cleanup(func() {
					_ = r.RemoveLabelled(cleanup, domain.DatabaseLabel, db.ID)
					_ = r.RemoveVolume(cleanup, spec.Name)
				})
				with := func(password string) domain.Database {
					db := db
					db.Password = password
					return db
				}
				// redis runs a command from another container on the Project's
				// network, at the Connection URL password gives, as an App does.
				redis := func(password string, args ...string) string {
					t.Helper()
					cmd := append([]string{"run", "--rm", "--network", spec.Network, spec.Image, "redis-cli", "--no-auth-warning", "-u", service.ConnectionURL(with(password))}, args...)
					out, err := exec.Command("docker", cmd...).CombinedOutput()
					if err != nil && !strings.Contains(string(out), "WRONGPASS") {
						t.Fatalf("redis-cli %q with %s: %v: %s", args, password, err, out)
					}
					return strings.TrimSpace(string(out))
				}
				// only wants password, and not old, to be taken by Redis and to
				// pass the health check.
				only := func(when, password, old string) {
					t.Helper()
					if got := redis(password, "PING"); got != "PONG" {
						t.Errorf("%s, PING with the new password = %q, want PONG", when, got)
					}
					if got := redis(old, "PING"); !strings.Contains(got, "WRONGPASS") {
						t.Errorf("%s, PING with the old password = %q, want it refused", when, got)
					}
					for pass, healthy := range map[string]bool{password: true, old: false} {
						if code, out, err := r.Exec(t.Context(), spec.Name, service.DatabaseHealthCheck(with(pass))); err != nil || (code == 0) != healthy {
							t.Errorf("%s, the health check with %s = %d %q, %v; want it to pass: %t", when, pass, code, out, err, healthy)
						}
					}
				}
				change := func(from, to string) int {
					t.Helper()
					code, out, err := r.Exec(t.Context(), spec.Name, service.PasswordCommand(with(from), to))
					if err != nil {
						t.Fatalf("the password change: %v", err)
					}
					t.Logf("the password change from %s to %s = %d %q", from, to, code, out)
					return code
				}
				container := func() string {
					t.Helper()
					out, err := exec.Command("docker", "inspect", "--format", "{{.Id}} {{.State.StartedAt}} {{.RestartCount}}", spec.Name).Output()
					if err != nil {
						t.Fatalf("inspect: %v", err)
					}
					return string(out)
				}

				startHealthy(t, r, db)
				redis(first, "SET", "kept", "still here")
				started := container()
				if change("Wrong123abc", third) == 0 {
					t.Error("a change Redis refused exited 0")
				}
				only("after a refused change", first, third)
				if change(first, second) != 0 {
					t.Fatal("the password change failed")
				}
				only("after the change", second, first)
				if got := redis(second, "GET", "kept"); got != "still here" {
					t.Errorf("GET after the change = %q, want the data kept", got)
				}
				if got := container(); got != started {
					t.Errorf("the container after the change = %s, want the one from before, not restarted: %s", got, started)
				}

				if err := r.Stop(t.Context(), spec.Name); err != nil {
					t.Fatalf("Stop: %v", err)
				}
				if err := r.Resume(t.Context(), spec.Name); err != nil {
					t.Fatalf("Resume: %v", err)
				}
				waitHealthy(t, r, with(second), spec.Name)
				only("once Docker started the container again", second, first)

				if change(second, third) != 0 {
					t.Fatal("the second password change failed")
				}
				only("after the second change", third, second)
				if err := r.RemoveLabelled(t.Context(), domain.DatabaseLabel, db.ID); err != nil {
					t.Fatalf("RemoveLabelled: %v", err)
				}
				next := with(third)
				next.Size = domain.SizeMedium
				startHealthy(t, r, next)
				only("in a new container at another Size", third, second)
			})
		}
	}
}
