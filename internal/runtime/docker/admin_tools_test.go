package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// ensureNetworks makes the networks spec joins, removed again after the
// test (and after its containers, removed by cleanups registered later).
func ensureNetworks(t *testing.T, r *Runtime, spec service.ContainerSpec) {
	t.Helper()
	for _, network := range []string{spec.Network, spec.AlsoNetwork} {
		if network == "" {
			continue
		}
		if err := r.EnsureNetwork(t.Context(), network, nil); err != nil {
			t.Fatalf("EnsureNetwork %s: %v", network, err)
		}
		t.Cleanup(func() { _ = r.RemoveNetwork(context.WithoutCancel(t.Context()), network) })
	}
}

// Against the Docker on this machine, when there is one: a Project's
// pgAdmin, run as Pantalan runs it, lists both of the Project's
// PostgreSQL Databases and connects to each with no password asked, and
// no container on the Project's own network (an App) reaches it.
func TestPgAdminListsTheProjectsDatabasesAndConnectsToEachWithNoPassword(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	r := New()
	project := "test-" + domain.NewID()
	cleanup := context.WithoutCancel(t.Context())
	dbs := []domain.Database{
		{ID: domain.NewID(), ProjectID: project, Name: "Shop DB", Engine: domain.EnginePostgreSQL, Version: "17", Size: domain.SizeSmall, Username: "shop", DatabaseName: "shop", Password: "Secret123abc"},
		{ID: domain.NewID(), ProjectID: project, Name: "blog", Engine: domain.EnginePostgreSQL, Version: "18", Size: domain.SizeSmall, Username: "writer", DatabaseName: "posts", Password: "Other456def"},
	}
	ensureNetworks(t, r, service.DatabaseContainer(dbs[0]))
	var wg sync.WaitGroup
	for _, db := range dbs {
		spec := service.DatabaseContainer(db)
		t.Cleanup(func() {
			_ = r.Remove(cleanup, spec.Name)
			_ = r.RemoveVolume(cleanup, spec.Mounts[0].Volume)
		})
		wg.Go(func() { startHealthy(t, r, db) })
	}
	wg.Wait()

	spec := service.PgAdminContainer(project, dbs)
	t.Cleanup(func() { _ = r.Remove(cleanup, spec.Name) })
	ctr, err := r.Start(t.Context(), spec)
	if err != nil {
		t.Fatalf("Start pgAdmin: %v", err)
	}
	if !strings.HasPrefix(ctr.Upstream, "127.0.0.1:") {
		t.Errorf("pgAdmin's Upstream = %q, want a port on the Node's loopback", ctr.Upstream)
	}
	base := "http://" + ctr.Upstream + service.PgAdminPath(project)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	get := func(method, path, token string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, base+path, nil)
		req.Header.Set("X-pgA-CSRFToken", token)
		res, err := client.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	// About 45 s from a new container, more on a slow Node.
	deadline := time.Now().Add(4 * time.Minute)
	for {
		code, page := get(http.MethodGet, "browser/", "")
		if code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := r.Logs(t.Context(), spec.Name, 30)
			t.Fatalf("pgAdmin didn't answer within 4 minutes: %d %.200s; logs:\n%s", code, page, logs)
		}
		time.Sleep(time.Second)
	}
	_, utils := get(http.MethodGet, "browser/js/utils.js", "")
	m := regexp.MustCompile(`'csrf_token'\] = '([^']+)'`).FindStringSubmatch(utils)
	if m == nil {
		t.Fatalf("no CSRF token in pgAdmin's utils.js: %.300s", utils)
	}
	token := m[1]

	code, list := get(http.MethodGet, "browser/server_group/children/1", token)
	var servers struct {
		Data []struct {
			ID    string `json:"_id"`
			Label string `json:"label"`
			Host  string `json:"host"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(list), &servers); err != nil || code != http.StatusOK || len(servers.Data) != 2 {
		t.Fatalf("pgAdmin's servers = %d %.500s, want both Databases", code, list)
	}
	for _, s := range servers.Data {
		code, out := get(http.MethodPost, "browser/server/connect/1/"+s.ID, token)
		if code != http.StatusOK || !strings.Contains(out, "Server connected.") {
			t.Errorf("connect to %s at %s = %d %.300s, want it connected with no password asked", s.Label, s.Host, code, out)
		}
	}

	// An App, on the Project's own network, can't even resolve it.
	app := service.DatabaseContainer(dbs[0]).Network
	if out, err := exec.Command("docker", "run", "--rm", "--network", app, "postgres:17", "getent", "hosts", "pgadmin").CombinedOutput(); err == nil {
		t.Errorf("from the Project's network, pgadmin resolves to %q; want it unreachable", out)
	}
}
