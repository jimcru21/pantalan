package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// An Image App deploys its saved Image, or one digest of that Image's
// repository, and rolls back to the exact digest an earlier Deployment
// pulled.

// aDigest is a digest no fake pull resolves on its own.
const aDigest = "sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4"

func TestAnImageAppDeploysADigestOfItsOwnRepository(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "localhost:5000/acme/web:1.4")

	id := s.deploy(app, aDigest)
	s.runQueued()

	d := decodeDeployment(t, "GET the Deployment", s.get("/api/v1/apps/"+app+"/deployments/"+id, withToken(adminToken)), http.StatusOK)
	want := "localhost:5000/acme/web@" + aDigest
	if d.Status != "live" || d.Ref != want || d.Commit != aDigest {
		t.Errorf("the Deployment = %+v, want live with ref %s and commit %s", d, want, aDigest)
	}
	if got := s.runtime.pulls(); !slices.Equal(got, []string{want}) {
		t.Errorf("pulls = %v, want only %s", got, want)
	}
}

func TestAnImageAppRefusesAnyOtherRefAndPullsNothing(t *testing.T) {
	for name, ref := range map[string]string{
		"another image":                 "evil/miner:latest",
		"a branch":                      "main",
		"another repository's digest":   "evil/miner@" + aDigest,
		"its own repository's digest":   "nginx@" + aDigest,
		"a short digest":                "sha256:a46257e06c82",
		"a digest in capitals":          "sha256:" + strings.ToUpper(aDigest[len("sha256:"):]),
		"a digest of another algorithm": "sha512:" + aDigest[len("sha256:"):],
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			app := s.imageApp("web", "nginx")
			got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/deployments", `{"ref":"`+ref+`"}`, withToken(adminToken))
			if got.status != http.StatusBadRequest {
				t.Errorf("deploy %s = %d %q, want 400", ref, got.status, got.body)
			}
			s.runQueued()
			if got := s.runtime.pulls(); len(got) != 0 {
				t.Errorf("pulls = %v, want none", got)
			}
		})
	}
}

func TestRollingBackAnImageAppDeploysTheEarlierDeploymentsDigest(t *testing.T) {
	s := newSeam(t)
	session := s.signedIn()
	app := s.imageApp("web", "acme/web:latest")
	earlier, _, _ := s.deployed(app)
	s.deployed(app)
	digest := s.runtime.digestOf("acme/web:latest")

	d := decodeDeployment(t, "roll back", s.redeploy(app, earlier, withSession(session)), http.StatusAccepted)
	s.runQueued()

	if d.Ref != "acme/web@"+digest {
		t.Errorf("the rollback's ref = %q, want acme/web@%s", d.Ref, digest)
	}
	got := decodeDeployment(t, "GET the rollback", s.get("/api/v1/apps/"+app+"/deployments/"+d.ID, withSession(session)), http.StatusOK)
	if got.Status != "live" || got.Commit != digest {
		t.Errorf("the rollback = %+v, want live at %s", got, digest)
	}
	if pulls := s.runtime.pulls(); pulls[len(pulls)-1] != "acme/web@"+digest {
		t.Errorf("pulls = %v, want the rollback to pull acme/web@%s from the registry", pulls, digest)
	}
	var deps []deployment
	if h := s.get("/api/v1/apps/"+app+"/deployments", withSession(session)); json.Unmarshal([]byte(h.body), &deps) != nil ||
		len(deps) != 3 || deps[0].ID != d.ID || deps[2].ID != earlier {
		t.Errorf("history = %+v, want the rollback newest and the earlier Deployment still there", deps)
	}
}

func TestRollingBackToADigestTheRegistryNoLongerHasFailsWithTheRegistrysMessage(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "acme/web:latest")
	earlier, _, _ := s.deployed(app)
	registry := `failed to resolve reference "docker.io/acme/web@sha256:…": not found`
	s.runtime.failPulls(registry)

	d := decodeDeployment(t, "roll back", s.redeploy(app, earlier, withToken(adminToken)), http.StatusAccepted)
	s.runQueued()

	got := decodeDeployment(t, "GET the rollback", s.get("/api/v1/apps/"+app+"/deployments/"+d.ID, withToken(adminToken)), http.StatusOK)
	if got.Status != "failed" || !strings.Contains(got.Error, registry) {
		t.Errorf("the rollback = %+v, want failed with the registry's message", got)
	}
	if pulls := s.runtime.pulls(); pulls[len(pulls)-1] != d.Ref {
		t.Errorf("pulls = %v, want the rollback to have pulled %s rather than use a local copy", pulls, d.Ref)
	}
}

func TestAnImageDeploymentThatNeverResolvedADigestCannotBeRolledBack(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "acme/web:latest")
	s.runtime.failPulls("pull access denied for acme/web")
	failed, _, _ := s.deployed(app)

	got := s.redeploy(app, failed, withToken(adminToken))

	if got.status != http.StatusConflict {
		t.Fatalf("roll back = %d %q, want 409", got.status, got.body)
	}
	if msg, _ := field(t, got, "error").(string); !strings.Contains(msg, "never resolved a digest") {
		t.Errorf("roll back error = %q, want it to say the Deployment never resolved a digest", msg)
	}
}

func TestAfterASourceChangeAnEarlierDeploymentRollsBackToWhatItRan(t *testing.T) {
	t.Run("a git Deployment, once the App is an Image", func(t *testing.T) {
		s := newSeam(t)
		created := s.do(http.MethodPost, "/api/v1/apps",
			`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://example.test/acme/web.git","branch":"main","dockerfile_path":"docker/Dockerfile","docker_context":"src","build_stage":"prod","domain":"web.example.test","port":8080}`,
			withToken(adminToken))
		if created.status != http.StatusCreated {
			t.Fatalf("create = %d %q", created.status, created.body)
		}
		app := field(t, created, "id").(string)
		earlier, _, _ := s.deployed(app)
		s.toImage(app, "nginx")
		s.deployed(app)
		builds := len(s.builder.requests())

		d := decodeDeployment(t, "roll back", s.redeploy(app, earlier, withToken(adminToken)), http.StatusAccepted)
		s.runQueued()

		got := decodeDeployment(t, "GET the rollback", s.get("/api/v1/apps/"+app+"/deployments/"+d.ID, withToken(adminToken)), http.StatusOK)
		if got.Status != "live" || got.Commit != "commit-of-main" {
			t.Fatalf("the rollback = %+v, want live at commit-of-main", got)
		}
		if repo := s.source.lastRepo(); repo != "https://example.test/acme/web.git" {
			t.Errorf("the rollback fetched %q, want the repository the earlier Deployment ran", repo)
		}
		reqs := s.builder.requests()
		if len(reqs) != builds+1 {
			t.Fatalf("builds = %d, want one more than %d", len(reqs), builds)
		}
		if r := reqs[len(reqs)-1]; r.DockerfilePath != "docker/Dockerfile" || r.DockerContext != "src" || r.BuildStage != "prod" {
			t.Errorf("the rollback built with %+v, want the earlier Deployment's Dockerfile settings", r)
		}
		if pulls := s.runtime.pulls(); len(pulls) != 1 {
			t.Errorf("pulls = %v, want only the Image Deployment's", pulls)
		}
	})
	for name, change := range map[string]func(s *seam, app string){
		"an Image Deployment, once the App is git":          func(s *seam, app string) { s.toGit(app) },
		"an Image Deployment, once the App has another one": func(s *seam, app string) { s.toImage(app, "ghcr.io/acme/other:2") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			app := s.imageApp("web", "acme/web:1")
			earlier, _, _ := s.deployed(app)
			change(s, app)
			s.deployed(app)
			digest := s.runtime.digestOf("acme/web:1")

			d := decodeDeployment(t, "roll back", s.redeploy(app, earlier, withToken(adminToken)), http.StatusAccepted)
			s.runQueued()

			got := decodeDeployment(t, "GET the rollback", s.get("/api/v1/apps/"+app+"/deployments/"+d.ID, withToken(adminToken)), http.StatusOK)
			if got.Status != "live" || got.Ref != "acme/web@"+digest || got.Commit != digest {
				t.Errorf("the rollback = %+v, want live from acme/web@%s", got, digest)
			}
			if pulls := s.runtime.pulls(); pulls[len(pulls)-1] != "acme/web@"+digest {
				t.Errorf("pulls = %v, want the rollback to pull acme/web@%s", pulls, digest)
			}
		})
	}
}

// toImage makes the Source of the App with ID app the Image image.
func (s *seam) toImage(app, image string) {
	s.t.Helper()
	got := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"web","build_type":"image","image":"`+image+`","domain":"web.example.test","port":8080}`,
		withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("PUT to an Image = %d %q, want 200", got.status, got.body)
	}
}

// toGit makes the Source of the App with ID app a git repository.
func (s *seam) toGit(app string) {
	s.t.Helper()
	got := s.do(http.MethodPut, "/api/v1/apps/"+app,
		`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://example.test/acme/other.git","domain":"web.example.test","port":8080}`,
		withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("PUT to git = %d %q, want 200", got.status, got.body)
	}
}
