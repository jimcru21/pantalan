package httpapi_test

import (
	"maps"
	"net/http"
	"testing"
)

// Every build's request carries the App's ID and all its env vars,
// whichever way it builds.

func TestARailpackBuildGetsAllTheAppsEnvVars(t *testing.T) {
	s := newSeam(t)
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"web","repo_url":"https://example.test/acme/web.git","build_type":"railpack"}`,
		withToken(adminToken))
	if created.status != http.StatusCreated || field(t, created, "build_type") != "railpack" {
		t.Fatalf("POST /api/v1/apps with build_type railpack = %d %q, want 201 with railpack", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	env := map[string]string{"API_KEY": "s3cret", "RAILPACK_NODE_VERSION": "22"}
	if got := s.do(http.MethodPut, "/api/v1/apps/"+id+"/env", envBody(t, "API_KEY=s3cret\nRAILPACK_NODE_VERSION=22\n"), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("PUT env = %d %q", got.status, got.body)
	}

	s.deploy(id, "")
	s.runQueued()

	reqs := s.builder.requests()
	if len(reqs) != 1 {
		t.Fatalf("builds = %d, want 1", len(reqs))
	}
	if !maps.Equal(reqs[0].Env, env) {
		t.Errorf("the Railpack build's env = %v, want %v", reqs[0].Env, env)
	}
	if reqs[0].AppID != id {
		t.Errorf("the Railpack build's App ID = %q, want %q", reqs[0].AppID, id)
	}
}

func TestADockerfileBuildsRequestCarriesTheAppsEnvVarsAndID(t *testing.T) {
	s := newSeam(t)
	id := s.createApp("shop")
	if got := s.do(http.MethodPut, "/api/v1/apps/"+id+"/env", envBody(t, "API_KEY=s3cret\n"), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("PUT env = %d %q", got.status, got.body)
	}

	s.deploy(id, "")
	s.runQueued()

	reqs := s.builder.requests()
	if len(reqs) != 1 {
		t.Fatalf("builds = %d, want 1", len(reqs))
	}
	if want := map[string]string{"API_KEY": "s3cret"}; !maps.Equal(reqs[0].Env, want) {
		t.Errorf("the Dockerfile build's env = %v, want %v", reqs[0].Env, want)
	}
	if reqs[0].AppID != id {
		t.Errorf("the Dockerfile build's App ID = %q, want %q", reqs[0].AppID, id)
	}
}
