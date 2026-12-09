package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// An App whose Source is an Image is pulled instead of fetched and built,
// then started and served like any other App.

// imageApp creates an App named name, in the seam's Project, whose Source
// is image, and returns its ID. It sets no port, so the port is detected.
func (s *seam) imageApp(name, image string) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"build_type":"image","image":%q,"domain":"%s.example.test"}`,
		s.project(), name, image, name)
	got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create Image App %s = %d %q, want 201", name, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

func TestAnImageAppNeedsNoRepositoryAndDeploysByPullingTheImage(t *testing.T) {
	s := newSeam(t)
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"db-ui","build_type":"image","image":"ghcr.io/acme/db-ui:1.4","domain":"db-ui.example.test"}`,
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/apps with an Image = %d %q, want 201", created.status, created.body)
	}
	for path, want := range map[string]any{"build_type": "image", "image": "ghcr.io/acme/db-ui:1.4", "repo_url": "", "branch": ""} {
		if got := field(t, created, path); got != want {
			t.Errorf("the created App's %s = %v, want %q", path, got, want)
		}
	}
	app := field(t, created, "id").(string)

	id, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("Deployment = %s %q, want live", status, failure)
	}
	dep := s.get("/api/v1/apps/"+app+"/deployments/"+id, withToken(adminToken))
	if got := field(t, dep, "ref"); got != "ghcr.io/acme/db-ui:1.4" {
		t.Errorf("ref = %v, want the image reference", got)
	}
	if got := field(t, dep, "commit"); got != s.runtime.digestOf("ghcr.io/acme/db-ui:1.4") {
		t.Errorf("commit = %v, want the digest the pull resolved, %s", got, s.runtime.digestOf("ghcr.io/acme/db-ui:1.4"))
	}
	if got := s.builder.requests(); len(got) != 0 {
		t.Errorf("builds = %v, want none: an Image is pulled", got)
	}
	if got := s.router.table()["db-ui.example.test"]; got == "" {
		t.Errorf("routes = %v, want db-ui.example.test served", s.router.table())
	}
	if log := s.plainLog(app, id); !strings.Contains(log, "==> pulling ghcr.io/acme/db-ui:1.4\n") || strings.Contains(log, "==> fetching") {
		t.Errorf("Deployment Log = %q, want the pull", log)
	}
}

func TestAnImageMustBeOneReferenceThatIsNotAFlag(t *testing.T) {
	for name, image := range map[string]string{"an empty Image": `""`, "an Image with a space": `"nginx latest"`, "an Image starting with a dash": `"-oProxy"`} {
		body := func(s *seam) string {
			return `{"project_id":"` + s.project() + `","name":"shop","build_type":"image","image":` + image + `,"domain":"shop.example.test"}`
		}
		t.Run("create with "+name, func(t *testing.T) {
			s := newSeam(t)
			got := s.do(http.MethodPost, "/api/v1/apps", body(s), withToken(adminToken))
			if got.status != http.StatusBadRequest || fieldOf(t, got) != "image" {
				t.Errorf("POST /api/v1/apps = %d %q, want 400 about image", got.status, got.body)
			}
		})
		t.Run("update with "+name, func(t *testing.T) {
			s := newSeam(t)
			id := s.imageApp("shop", "nginx")
			got := s.do(http.MethodPut, "/api/v1/apps/"+id, body(s), withToken(adminToken))
			if got.status != http.StatusBadRequest || fieldOf(t, got) != "image" {
				t.Errorf("PUT /api/v1/apps/{id} = %d %q, want 400 about image", got.status, got.body)
			}
		})
	}
}

func TestAnImageWithNoTagOrPinnedToADigestIsAccepted(t *testing.T) {
	s := newSeam(t)
	for name, image := range map[string]string{
		"untagged": "nginx",
		"pinned":   "ghcr.io/acme/api@sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4",
	} {
		id := s.imageApp(name, image)
		if got := field(t, s.get("/api/v1/apps/"+id, withToken(adminToken)), "image"); got != image {
			t.Errorf("the %s App's image = %v, want %s", name, got, image)
		}
	}
}

func TestEachSourceStoresNoneOfTheOthersSettings(t *testing.T) {
	s := newSeam(t)
	git := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://example.test/acme/web.git","image":"nginx","domain":"web.example.test"}`,
		withToken(adminToken))
	if git.status != http.StatusCreated || field(t, git, "image") != "" || field(t, git, "build_type") != "dockerfile" {
		t.Errorf("a git App given an Image = %d %q, want 201 with no image", git.status, git.body)
	}
	image := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"db","build_type":"image","image":"postgres:17","repo_url":"https://example.test/acme/db.git","branch":"main","dockerfile_path":"Dockerfile","docker_context":".","build_stage":"prod","domain":"db.example.test"}`,
		withToken(adminToken))
	if image.status != http.StatusCreated {
		t.Fatalf("an Image App given git settings = %d %q, want 201", image.status, image.body)
	}
	for _, path := range []string{"repo_url", "branch", "dockerfile_path", "docker_context", "build_stage"} {
		if got := field(t, image, path); got != "" {
			t.Errorf("the Image App's %s = %v, want it empty", path, got)
		}
	}
}

func TestAnImageDeploymentIsBuildingWhilePulling(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "nginx")
	pulls := s.runtime.holdPulls()
	dep := s.deploy(app, "")
	ran := s.runQueuedInBackground()
	pulls.started(t)

	if got := field(t, s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken)), "status"); got != "building" {
		t.Errorf("status while pulling = %v, want building", got)
	}
	if log := s.plainLog(app, dep); !strings.Contains(log, "==> pulling nginx\nnginx: Pulling from registry\n") {
		t.Errorf("Deployment Log while pulling = %q, want the pull", log)
	}
	pulls.finish()
	<-ran
}

func TestAFailedPullFailsTheDeploymentWithTheRegistrysMessageAndTheLiveOneKeepsServing(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "acme/web:1")
	live, _, _ := s.deployed(app)
	route := s.router.table()["web.example.test"]
	registry := "pull access denied for acme/web, repository does not exist or may require 'docker login'"
	s.runtime.failPulls(registry)

	id, status, failure := s.deployed(app)

	if status != "failed" || !strings.Contains(failure, registry) {
		t.Errorf("Deployment = %s %q, want failed with the registry's message", status, failure)
	}
	if log := s.plainLog(app, id); !strings.Contains(log, registry) {
		t.Errorf("Deployment Log = %q, want the registry's message", log)
	}
	if got := field(t, s.get("/api/v1/apps/"+app+"/deployments/"+live, withToken(adminToken)), "status"); got != "live" {
		t.Errorf("the earlier Deployment is %v, want still live", got)
	}
	if got := s.router.table()["web.example.test"]; got != route || route == "" {
		t.Errorf("web.example.test routes to %q, want still %q", got, route)
	}
}

func TestAnImageAppIsStartedLikeABuiltOne(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("Admin.UI", "adminer")
	if got := s.do(http.MethodPut, "/api/v1/apps/"+app+"/env", envBody(t, "ADMINER_DESIGN=dracula\n"), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("PUT env = %d %q", got.status, got.body)
	}
	s.runtime.exposes(8080)

	id, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("Deployment = %s %q, want live", status, failure)
	}
	if got := field(t, s.get("/api/v1/apps/"+app+"/deployments/"+id, withToken(adminToken)), "port"); got != 8080.0 {
		t.Errorf("port = %v, want 8080, the one the Image exposes", got)
	}
	ctr := s.liveContainer(app)
	if env := s.runtime.envOf(ctr); env["ADMINER_DESIGN"] != "dracula" || env["PORT"] != "8080" {
		t.Errorf("the container's env = %v, want the App's env vars and PORT=8080", env)
	}
	if network, alias := s.runtime.networkOf(ctr); network == "" || alias != "admin-ui" {
		t.Errorf("the container is on %q as %q, want its Project's network as admin-ui", network, alias)
	}
}

func TestDeletingAnImageAppRemovesTheImagesItPulled(t *testing.T) {
	s := newSeam(t)
	kept := s.createApp("kept")
	s.deployed(kept)
	keptImages := s.runtime.images()
	app := s.imageApp("web", "nginx")
	s.deployed(app)
	s.deployed(app)

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q, want 204", got.status, got.body)
	}
	if got := s.runtime.images(); !slices.Equal(got, keptImages) {
		t.Errorf("images after the delete = %v, want only kept's %v", got, keptImages)
	}
}

func TestAPushNeverDeploysAnImageApp(t *testing.T) {
	s := newSeam(t)
	s.appOn("web", "https://github.com/alice/web")
	s.imageApp("img", "ghcr.io/alice/web:main")

	got := s.deliver(delivery{event: "push", body: pushToMain, secret: nodeWebhookSecret})

	if got.status != http.StatusAccepted || deployments(t, got) != 1 {
		t.Errorf("%d %s, want 202 starting only the git App's Deployment", got.status, got.body)
	}
}

func TestAnImageAppDeploysOnlyItsImage(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "nginx")
	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/deployments", `{"ref":"evil/miner:latest"}`, withToken(adminToken))
	if got.status != http.StatusBadRequest {
		t.Errorf("deploy with a ref = %d %q, want 400", got.status, got.body)
	}
	if got := s.runtime.pulls(); len(got) != 0 {
		t.Errorf("pulls = %v, want none", got)
	}
}

func TestASavedAppSwitchesBetweenGitAndAnImageAtItsNextDeployment(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.deployed(app)
	ctr := s.liveContainer(app)
	route := s.router.table()["web.example.test"]

	toImage := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"web","build_type":"image","image":"nginx","domain":"web.example.test","port":8080}`,
		withToken(adminToken))
	if toImage.status != http.StatusOK || field(t, toImage, "image") != "nginx" || field(t, toImage, "repo_url") != "" || field(t, toImage, "branch") != "" {
		t.Fatalf("PUT to an Image = %d %q, want 200 with the Image and no repository or branch", toImage.status, toImage.body)
	}
	if s.liveContainer(app) != ctr || s.router.table()["web.example.test"] != route {
		t.Errorf("the switch touched the live container or route, want it left alone until the next Deployment")
	}
	if _, status, failure := s.deployed(app); status != "live" || !slices.Equal(s.runtime.pulls(), []string{"nginx"}) {
		t.Errorf("the next Deployment = %s %q after pulls %v, want live from a pull of nginx", status, failure, s.runtime.pulls())
	}

	toGit := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://example.test/acme/web.git","build_type":"railpack","domain":"web.example.test","port":8080}`,
		withToken(adminToken))
	if toGit.status != http.StatusOK || field(t, toGit, "image") != "" || field(t, toGit, "branch") != "main" {
		t.Fatalf("PUT back to git = %d %q, want 200 with no Image and branch main", toGit.status, toGit.body)
	}
	builds := len(s.builder.requests())
	if _, status, failure := s.deployed(app); status != "live" || len(s.builder.requests()) != builds+1 {
		t.Errorf("the next Deployment = %s %q, want live from a build", status, failure)
	}
}
