package httpapi_test

import (
	"net/http"
	"testing"
)

// An App can build from a Dockerfile in a subfolder, with another build
// context, up to a named stage.

func TestADeploymentBuildsWithTheAppsDockerfilePathContextAndStage(t *testing.T) {
	s := newSeam(t)
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"api","repo_url":"https://example.test/acme/mono.git","domain":"api.example.test","port":8080,`+
			`"dockerfile_path":"services/api/Dockerfile","docker_context":".","build_stage":"runtime"}`,
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/apps = %d %q, want 201", created.status, created.body)
	}
	for path, want := range map[string]string{"dockerfile_path": "services/api/Dockerfile", "docker_context": ".", "build_stage": "runtime"} {
		if got := field(t, created, path); got != want {
			t.Errorf("created App %s = %v, want %q", path, got, want)
		}
	}

	s.deploy(field(t, created, "id").(string), "")
	s.runQueued()

	reqs := s.builder.requests()
	if len(reqs) != 1 {
		t.Fatalf("builds = %d, want 1", len(reqs))
	}
	got := reqs[0]
	if got.DockerfilePath != "services/api/Dockerfile" || got.DockerContext != "." || got.BuildStage != "runtime" {
		t.Errorf("build request = path %q, context %q, stage %q; want services/api/Dockerfile, ., runtime",
			got.DockerfilePath, got.DockerContext, got.BuildStage)
	}
}

func TestAnAppWithoutDockerfileSettingsBuildsWithNone(t *testing.T) {
	s := newSeam(t)
	s.deploy(s.createApp("shop"), "")
	s.runQueued()

	reqs := s.builder.requests()
	if len(reqs) != 1 {
		t.Fatalf("builds = %d, want 1", len(reqs))
	}
	if got := reqs[0]; got.DockerfilePath != "" || got.DockerContext != "" || got.BuildStage != "" {
		t.Errorf("build request = path %q, context %q, stage %q; want all empty (the builder's defaults)",
			got.DockerfilePath, got.DockerContext, got.BuildStage)
	}
}
