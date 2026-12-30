package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// These tests open the store with stand-in migrations: the snapshot rules
// only show once a database is behind by at least one real release.

// migrationsUpTo returns migrations 1..n, each creating table tN.
func migrationsUpTo(n int) fstest.MapFS {
	fsys := fstest.MapFS{}
	for v := 1; v <= n; v++ {
		fsys[fmt.Sprintf("%04d_t%d.sql", v, v)] = &fstest.MapFile{Data: fmt.Appendf(nil, "CREATE TABLE t%d (x TEXT);", v)}
	}
	return fsys
}

func openWith(t *testing.T, dir string, n int) {
	t.Helper()
	s, err := open(t.Context(), dir, migrationsUpTo(n))
	if err != nil {
		t.Fatalf("open with %d migrations: %v", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func schemaVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func snapshots(t *testing.T, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, FileName+".bak-*"))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	slices.Sort(names)
	return names
}

func TestOpenCurrentDoesNotMigrateOrCreateAnInstallation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if store, err := OpenCurrent(t.Context(), dir); err == nil {
		store.Close()
		t.Fatal("opened a missing installation")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening a missing installation created a database: %v", err)
	}
	openWith(t, dir, 1)
	if store, err := OpenCurrent(t.Context(), dir); err == nil {
		store.Close()
		t.Fatal("opened an old schema for backup writes")
	}
	if got := schemaVersion(t, path); got != 1 {
		t.Fatalf("backup open migrated the old schema to %d", got)
	}
	if got := snapshots(t, dir); len(got) != 0 {
		t.Fatalf("backup open wrote migration snapshots: %v", got)
	}
}

func TestPendingMigrationSnapshotsTheDatabaseAtItsOldVersionFirst(t *testing.T) {
	dir := t.TempDir()
	openWith(t, dir, 1)

	openWith(t, dir, 2)

	snap := filepath.Join(dir, FileName+".bak-1")
	if _, err := os.Stat(snap); err != nil {
		t.Fatalf("no snapshot before migrating: %v (have %v)", err, snapshots(t, dir))
	}
	if info, err := os.Stat(snap); err == nil && info.Mode().Perm() != 0o600 {
		t.Errorf("snapshot mode = %o, want 600 like the database", info.Mode().Perm())
	}
	if v := schemaVersion(t, snap); v != 1 {
		t.Errorf("snapshot user_version = %d, want 1", v)
	}
	if v := schemaVersion(t, filepath.Join(dir, FileName)); v != 2 {
		t.Errorf("database user_version = %d, want 2", v)
	}
}

func TestOnlyTheTwoNewestSnapshotsAreKept(t *testing.T) {
	dir := t.TempDir()
	// Eleven releases, so snapshot versions cross into two digits.
	for n := 1; n <= 11; n++ {
		openWith(t, dir, n)
	}

	want := []string{FileName + ".bak-10", FileName + ".bak-9"}
	if got := snapshots(t, dir); !slices.Equal(got, want) {
		t.Errorf("snapshots = %v, want %v", got, want)
	}
}

func TestAFailingMigrationLeavesTheDatabaseAsItWas(t *testing.T) {
	dir := t.TempDir()
	broken := migrationsUpTo(1)
	broken["0002_broken.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE t2 (x TEXT); NOT SQL;")}

	if _, err := open(t.Context(), dir, broken); err == nil {
		t.Fatal("open with a broken migration succeeded")
	}

	path := filepath.Join(dir, FileName)
	if v := schemaVersion(t, path); v != 0 {
		t.Errorf("user_version = %d, want 0", v)
	}
	// Migration 1 ran in the same transaction, so a fixed release starts
	// from scratch rather than tripping over a half-built schema.
	openWith(t, dir, 2)
	if v := schemaVersion(t, path); v != 2 {
		t.Errorf("user_version after the fixed release = %d, want 2", v)
	}
}

// The CLI (admin create) and serve may open a brand-new database at the
// same moment: each must wait out the other's migration, not fail with
// SQLITE_BUSY.
func TestOpeningsRacingOnABrandNewDatabaseAllSucceed(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		const racers = 4
		errs := make(chan error, racers)
		start := make(chan struct{})
		for range racers {
			go func() {
				<-start
				s, err := Open(t.Context(), dir)
				if err == nil {
					// Writing too, as admin create does right after.
					_, err = s.db.ExecContext(t.Context(), `DELETE FROM sessions`)
					err = errors.Join(err, s.Close())
				}
				errs <- err
			}()
		}
		close(start)
		for range racers {
			if err := <-errs; err != nil {
				t.Fatalf("open racing others on a new database: %v", err)
			}
		}
	}
}

func TestUpToDateDatabaseIsNotSnapshotted(t *testing.T) {
	dir := t.TempDir()
	openWith(t, dir, 1)
	openWith(t, dir, 2)

	openWith(t, dir, 2)

	if got, want := snapshots(t, dir), []string{FileName + ".bak-1"}; !slices.Equal(got, want) {
		t.Errorf("snapshots = %v, want %v", got, want)
	}
}

// releasedMigrations returns the real migrations up to and including
// version n, as a release that shipped them embedded them.
func releasedMigrations(t *testing.T, n int) fstest.MapFS {
	t.Helper()
	all, err := fs.Sub(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := loadMigrations(all)
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for _, step := range steps[:n] {
		fsys[step.name] = &fstest.MapFile{Data: []byte(step.sql)}
	}
	return fsys
}

func TestUpgradingToProjectsDeletesAppsAndDeploymentsButKeepsTheAdminAndSessions(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 2))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO admin (id, username, password_hash, created_at, password_changed_at)
			VALUES (1, 'alice', 'hash', '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO sessions (token_hash, created_at, last_seen_at)
			VALUES ('tok', '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, name, repo_url, branch, build_type, domain, port, created_at)
			VALUES ('app1', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 'web.example.test', 8080, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO deployments (id, app_id, ref, status, created_at)
			VALUES ('dep1', 'app1', 'main', 'live', '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := open(t.Context(), dir, releasedMigrations(t, 81)) // Before the intentional MFA session invalidation.
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()

	if admin, err := s.GetAdmin(t.Context()); err != nil || admin.Username != "alice" {
		t.Errorf("Admin after the upgrade = %+v, %v; want alice kept", admin, err)
	}
	if _, err := s.GetSession(t.Context(), "tok"); err != nil {
		t.Errorf("session after the upgrade: %v, want it kept", err)
	}
	if apps, err := s.ListApps(t.Context()); err != nil || len(apps) != 0 {
		t.Errorf("Apps after the upgrade = %+v, %v; want none", apps, err)
	}
	if deps, err := s.LatestDeployments(t.Context()); err != nil || len(deps) != 0 {
		t.Errorf("Deployments after the upgrade = %+v, %v; want none", deps, err)
	}
	if projects, err := s.ListProjects(t.Context()); err != nil || len(projects) != 0 {
		t.Errorf("Projects after the upgrade = %+v, %v; want none yet", projects, err)
	}
}

func TestFirstMFAUpgradeKeepsTheAdminButInvalidatesPasswordOnlySessions(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	old, err := open(ctx, dir, releasedMigrations(t, 81))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := old.CreateAdmin(ctx, domain.Admin{Username: "alice", PasswordHash: "legacy", CreatedAt: at, PasswordChangedAt: at}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, created_at, last_seen_at) VALUES (?, ?, ?)`, "password-only", formatTime(at), formatTime(at)); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.GetSession(ctx, "password-only"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("legacy session lookup = %v, want not found", err)
	}
	admin, err := store.GetAdmin(ctx)
	if err != nil || admin.Username != "alice" || admin.PasswordHash != "legacy" {
		t.Fatal("the Upgrade did not preserve the Admin's password")
	}
}

func TestUpgradingGitDeploymentsRequiresUnambiguousManagedImageIdentity(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	old, err := open(ctx, dir, releasedMigrations(t, 78))
	if err != nil {
		t.Fatal(err)
	}
	const node = domain.FirstNodeID
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(old.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	must(old.CreateApp(ctx, domain.App{ID: "web", ProjectID: "p", NodeID: node, Name: "web", CreatedAt: at}))
	const previous = "previous"
	must(old.AddNode(ctx, domain.Node{ID: previous, Name: previous, Role: domain.NodeRoleApp, State: domain.NodeReady}, "previous-secret"))
	known := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)
	remoteID := "sha256:" + strings.Repeat("c", 64)
	for _, tc := range []struct {
		deployment, container string
		managed               []string
	}{
		{deployment: "proven", managed: []string{known}},
		{deployment: "ambiguous", managed: []string{known, other}},
		{deployment: "tag-only"},
		{deployment: "container", container: "exact-old-container"},
		{deployment: "remote", managed: []string{remoteID}},
	} {
		deploymentNode := node
		if tc.deployment == "remote" {
			deploymentNode = previous
		}
		image := "pantalan/web:" + tc.deployment
		_, err := old.db.ExecContext(ctx, `INSERT INTO deployments
			(id, app_id, ref, status, build_type, node_id, image, container_id, created_at)
			VALUES (?, 'web', 'main', 'superseded', 'railpack', ?, ?, ?, ?)`,
			tc.deployment, deploymentNode, image, tc.container, formatTime(at))
		must(err)
		for _, id := range tc.managed {
			_, err := old.db.ExecContext(ctx, `INSERT INTO managed_local_images (node_id, image_id, tag) VALUES (?, ?, ?)`,
				deploymentNode, id, "docker.io/"+image)
			must(err)
		}
	}
	must(old.Close())
	upgraded, err := Open(ctx, dir)
	must(err)
	defer upgraded.Close()
	for _, name := range []string{"proven", "ambiguous", "tag-only", "container"} {
		dep, err := upgraded.GetDeployment(ctx, name)
		must(err)
		var wantID string
		if name == "proven" {
			wantID = known
		}
		if dep.ImageID != wantID || dep.ImageRetained != (name == "proven") ||
			dep.RollbackAvailable != (name == "proven" || name == "container") {
			t.Errorf("%s after migration: %+v", name, dep)
		}
	}

	retained, err := upgraded.LocalImageRetained(ctx, node, remoteID)
	must(err)
	if !retained {
		t.Fatal("upgrade did not reserve a retention slot for an image known only on the previous Node")
	}
	remote, err := upgraded.GetDeployment(ctx, "remote")
	must(err)
	if remote.ImageRetained || !remote.RollbackAvailable {
		t.Fatalf("remote history after upgrade: %+v, want rollback eligible without observed local presence", remote)
	}

	must(upgraded.AddNode(ctx, domain.Node{ID: "new", Role: domain.NodeRoleApp, State: domain.NodeReady}, "secret"))
	must(upgraded.SetAppNode(ctx, "web", "new"))
	dep, err := upgraded.GetDeployment(ctx, "container")
	must(err)
	if dep.RollbackAvailable {
		t.Fatal("historical container on previous Node became a rollback target")
	}
	dep, err = upgraded.GetDeployment(ctx, "proven")
	must(err)
	if dep.ImageRetained || !dep.RollbackAvailable {
		t.Fatalf("after Node assignment changes: %+v, want rollback eligible without observed local presence", dep)
	}
	retained, err = upgraded.LocalImageRetained(ctx, "new", known)
	must(err)
	if !retained {
		t.Fatal("migrated identity did not reserve a retention slot on the assigned Node")
	}
}

func TestUpgradingToDeploymentSourcesGivesEachDeploymentItsAppsSource(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at) VALUES ('p1', 'shop', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, domain, port, dockerfile_path, docker_context, build_stage, created_at)
			VALUES ('app1', 'p1', 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 'web.example.test', 8080, 'docker/Dockerfile', 'src', 'prod', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO deployments (id, app_id, ref, commit_sha, status, created_at)
			VALUES ('dep1', 'app1', 'main', 'abc123', 'live', '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()

	dep, err := s.GetDeployment(t.Context(), "dep1")
	if err != nil {
		t.Fatal(err)
	}
	if dep.BuildType != "dockerfile" || dep.RepoURL != "https://example.test/web.git" ||
		dep.DockerfilePath != "docker/Dockerfile" || dep.DockerContext != "src" || dep.BuildStage != "prod" {
		t.Errorf("the Deployment after the upgrade = %+v, want its App's Source, so it can roll back", dep)
	}
}

func TestUpgradingToDomainsGivesEachAppOneDomainWithItsOldHostname(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at) VALUES ('p1', 'shop', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, domain, port, env, created_at)
			VALUES ('app1', 'p1', 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 'Web.Example.Test', 8080, '{"A":"1"}', '2026-01-02T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, domain, port, created_at)
			VALUES ('app2', 'p1', 'api', 'api', 'https://example.test/api.git', 'main', 'dockerfile', 'api.example.test', 0, '2026-01-03T00:00:00.000000000Z')`,
		`INSERT INTO deployments (id, app_id, ref, commit_sha, status, created_at, build_type)
			VALUES ('dep1', 'app1', 'main', 'abc123', 'live', '2026-01-04T00:00:00.000000000Z', 'dockerfile')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()

	app, err := s.GetApp(t.Context(), "app1")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Domain{{Hostname: "web.example.test", Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt, CreatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}}
	if !slices.Equal(app.Domains, want) || app.Port != 8080 || app.Env["A"] != "1" {
		t.Errorf("app1 after the upgrade = %+v, want its settings kept and Domains %v", app, want)
	}
	if dep, err := s.GetDeployment(t.Context(), "dep1"); err != nil || dep.Commit != "abc123" || dep.BuildType != "dockerfile" {
		t.Errorf("dep1 after the upgrade = %+v, %v; want it kept", dep, err)
	}
	err = s.AddDomain(t.Context(), "app2", domain.Domain{Hostname: "WEB.example.test", CreatedAt: time.Now()})
	if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "used by app web") {
		t.Errorf("add app1's hostname to app2 = %v, want a conflict naming web", err)
	}
	if err := s.DeleteApp(t.Context(), "app1"); err != nil {
		t.Fatalf("delete app1: %v", err)
	}
	if err := s.AddDomain(t.Context(), "app2", domain.Domain{Hostname: "web.example.test", CreatedAt: time.Now()}); err != nil {
		t.Errorf("add app1's hostname to app2 once app1 is deleted: %v", err)
	}
}

func TestUpgradingToCertificateAuthoritiesPutsEachDomainOnLetsEncrypt(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 8))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at) VALUES ('p1', 'shop', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at)
			VALUES ('app1', 'p1', 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 8080, '2026-01-02T00:00:00.000000000Z')`,
		`INSERT INTO domains (hostname, app_id, enabled, created_at) VALUES ('web.example.test', 'app1', 0, '2026-01-03T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()

	app, err := s.GetApp(t.Context(), "app1")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Domain{{Hostname: "web.example.test", CertificateAuthority: domain.AuthorityLetsEncrypt, CreatedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)}}
	if !slices.Equal(app.Domains, want) {
		t.Errorf("Domains after the upgrade = %+v, want %+v", app.Domains, want)
	}
	staging := domain.Domain{Hostname: "staging.example.test", CertificateAuthority: domain.AuthorityLetsEncryptStaging, CreatedAt: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)}
	if err := s.AddDomain(t.Context(), "app1", staging); err != nil {
		t.Fatal(err)
	}
	if app, err = s.GetApp(t.Context(), "app1"); err != nil || !slices.Equal(app.Domains, append(want, staging)) {
		t.Errorf("Domains = %+v, %v; want %s kept on staging", app.Domains, err, staging.Hostname)
	}
}

func TestUpgradingToLimitsLeavesEveryAppWithNone(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 21))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at) VALUES ('p1', 'shop', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at)
			VALUES ('app1', 'p1', 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 8080, '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()
	app, err := s.GetApp(t.Context(), "app1")
	if err != nil || app.CPULimit != nil || app.MemoryLimitMB != nil {
		t.Errorf("the App after the upgrade = %+v, %v; want it with no Limits", app, err)
	}
}

func TestAFreshInstallAndAnUpgradeBothHaveTheNodePantalanIsInstalledOnAsTheOneAppNode(t *testing.T) {
	upgraded := t.TempDir()
	old, err := open(t.Context(), upgraded, releasedMigrations(t, 30))
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	for name, dir := range map[string]string{"fresh install": t.TempDir(), "upgrade": upgraded} {
		s, err := Open(t.Context(), dir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		nodes, err := s.ListNodes(t.Context())
		if want := []domain.Node{{ID: "node", Role: domain.NodeRoleApp, State: domain.NodeReady}}; err != nil || !slices.Equal(nodes, want) {
			t.Errorf("%s: Nodes = %+v, %v; want %+v", name, nodes, err, want)
		}
		s.Close()
	}
}

func TestUpgradePreservesQueuedTemplateReadiness(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	old, err := open(ctx, dir, releasedMigrations(t, 77))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at) VALUES ('p1', 'shop', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at, http_health_path)
			VALUES ('app1', 'p1', 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 8080, '2026-01-01T00:00:00.000000000Z', '/template-ready')`,
		`INSERT INTO deployments (id, app_id, ref, status, created_at)
			VALUES ('queued', 'app1', 'main', 'queued', '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()
	want := domain.HTTPHealthCheck{Path: "/template-ready"}
	if app, err := s.GetApp(ctx, "app1"); err != nil || app.HealthCheck() != want {
		t.Fatalf("App health policy = %+v, %v; want %+v", app.HealthCheck(), err, want)
	}
	if dep, err := s.GetDeployment(ctx, "queued"); err != nil || dep.HTTPHealthCheck != want {
		t.Fatalf("queued Deployment health policy = %+v, %v; want %+v", dep.HTTPHealthCheck, err, want)
	}
}

func TestUpgradeKeepsWorkloadAssignmentsSeparateFromLivePlacement(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	old, err := open(ctx, dir, releasedMigrations(t, 51))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO nodes (id, name, role) VALUES ('remote', 'node-b', 'app')`,
		`INSERT INTO projects (id, name, node_id, created_at) VALUES
			('local', 'Here', 'node', '2026-01-01T00:00:00.000000000Z'),
			('legacy', 'Also here', '', '2026-01-01T00:00:00.000000000Z'),
			('added', 'There', 'remote', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO apps (id, project_id, name, internal_name, repo_url, branch, build_type, port, created_at)
			SELECT 'app-' || id, id, 'web', 'web', 'https://example.test/web.git', 'main', 'dockerfile', 8080, created_at FROM projects`,
		`INSERT INTO databases (id, project_id, name, internal_name, engine, version, size, username, database_name, password, state, created_at)
			SELECT 'db-' || id, id, 'db', 'db', 'postgresql', '17', 'small', 'shop', 'shop', 'Secret123abc', 'running', created_at FROM projects`,
		`INSERT INTO deployments (id, app_id, ref, status, node_id, container_id, upstream, created_at)
			VALUES ('live', 'app-added', 'main', 'live', 'node', 'original-container', '127.0.0.1:8080', '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := old.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()
	for project, legacyNode := range map[string]string{"local": "node", "legacy": "", "added": "remote"} {
		node := legacyNode
		if node == "" {
			node = "node"
		}
		app, err := s.GetApp(ctx, "app-"+project)
		if err != nil || app.NodeID != node {
			t.Errorf("%s: App on %q (%v), want assigned to %q", project, app.NodeID, err, node)
		}
		db, err := s.GetDatabase(ctx, "db-"+project)
		if err != nil || db.NodeID != node || db.State != domain.DatabaseRunning || db.Password != "Secret123abc" {
			t.Errorf("%s: Database on %q, state %q (%v), want assigned to %q and still running with its original credentials", project, db.NodeID, db.State, err, node)
		}
		p, err := s.GetProject(ctx, project)
		if err != nil || p.ID != project || p.UploadLimitMB != 512 {
			t.Errorf("%s: Project = %+v (%v), want its identity and Upload limit kept", project, p, err)
		}
	}
	live, err := s.LiveDeployment(ctx, "app-added")
	if err != nil || live.ID != "live" || live.NodeID != "node" || live.ContainerID != "original-container" || live.Upstream != "127.0.0.1:8080" {
		t.Errorf("live Deployment after Upgrade = %+v (%v), want unchanged on the original Node", live, err)
	}
}

func TestUpgradingToNodeNamesNamesEachAddedNodeByItsHostnameElseItsAddress(t *testing.T) {
	dir := t.TempDir()
	old, err := open(t.Context(), dir, releasedMigrations(t, 37))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO nodes (id, role, hostname, address) VALUES ('b1', 'build', 'build-1', '10.0.0.5')`,
		`INSERT INTO nodes (id, role, hostname, address) VALUES ('b2', 'build', '', '10.0.0.6')`,
	} {
		if _, err := old.db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("plant old state: %v", err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()
	if err := s.NameFirstNode(t.Context(), "BUILD-1"); err != nil {
		t.Fatal(err)
	}

	nodes, err := s.ListNodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	if want := []string{"BUILD-1 (Pantalan)", "build-1", "10.0.0.6"}; !slices.Equal(names, want) {
		t.Errorf("Node names after the upgrade = %q, want %q", names, want)
	}
}
