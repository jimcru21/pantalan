package docker

import (
	"context"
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
			if err := r.EnsureNetwork(t.Context(), spec.Network, nil); err != nil {
				t.Fatalf("EnsureNetwork: %v", err)
			}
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
