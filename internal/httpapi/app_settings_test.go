package httpapi_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// The create form and the edit form send an App's settings; these are the
// rules the API applies to them.

func TestTheAdminCreatesAnAppFromTheDashboard(t *testing.T) {
	s := newSeam(t)
	session := s.signedIn()

	got := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","branch":"release","build_type":"dockerfile","port":3000}`,
		withSession(session))

	if got.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/apps = %d %q, want 201", got.status, got.body)
	}
	id, _ := field(t, got, "id").(string)
	if id == "" {
		t.Fatalf("the created App has no id: %s", got.body)
	}
	want := map[string]any{
		"name": "shop", "repo_url": "https://example.test/acme/shop.git", "branch": "release",
		"build_type": "dockerfile", "port": 3000.0, "node_id": "node",
	}
	for path, v := range want {
		if field(t, got, path) != v {
			t.Errorf("created App %s = %v, want %v", path, field(t, got, path), v)
		}
	}
	if field(t, got, "state") != "not_deployed" {
		t.Errorf("created App state = %v, want not_deployed", field(t, got, "state"))
	}
	if read := s.get("/api/v1/apps/"+id, withSession(session)); read.status != http.StatusOK || field(t, read, "name") != "shop" {
		t.Errorf("GET the created App = %d %q, want 200 with it", read.status, read.body)
	}
}

func TestAppHealthCheckSettings(t *testing.T) {
	s := newSeam(t)
	token := withToken(adminToken)
	body := func(name, extra string) string {
		return `{"project_id":"` + s.project() + `","name":` + asJSON(t, name) + `,"repo_url":"https://example.test/shop.git"` + extra + `}`
	}
	const (
		pathField    = "http_health_path"
		timeoutField = "http_health_timeout_seconds"
		graceField   = "http_health_grace_seconds"
	)
	assertPolicy := func(r response, status int, path, timeout, grace any) {
		t.Helper()
		if r.status != status || field(t, r, pathField) != path || field(t, r, timeoutField) != timeout || field(t, r, graceField) != grace {
			t.Fatalf("health settings response = %d %s, want %d with path %v, timeout %v, grace %v", r.status, r.body, status, path, timeout, grace)
		}
	}
	longest := "/" + strings.Repeat("a", 1023)
	created := s.do(http.MethodPost, "/api/v1/apps", body("shop", `,"http_health_path":`+asJSON(t, longest)+`,"http_health_timeout_seconds":600,"http_health_grace_seconds":300`), token)
	assertPolicy(created, http.StatusCreated, longest, 600.0, 300.0)
	url := "/api/v1/apps/" + field(t, created, "id").(string)
	put := func(extra string) response { return s.do(http.MethodPut, url, body("shop", extra), token) }
	assertPolicy(s.get(url, token), http.StatusOK, longest, 600.0, 300.0)
	assertPolicy(put(`,"http_health_timeout_seconds":1`), http.StatusOK, longest, 1.0, 300.0)
	assertPolicy(put(`,"http_health_path":"/"`), http.StatusOK, "/", 1.0, 300.0)
	assertPolicy(put(""), http.StatusOK, "/", 1.0, 300.0)

	for key, badValues := range map[string][]string{
		pathField: {
			`"https://example.test/ready"`, `"//ready"`, `"ready"`, `"/ready?x=1"`, `"/ready#x"`,
			`"/not ready"`, `"/%20"`, `"/café"`, `null`, asJSON(t, longest+"a"),
		},
		timeoutField: {"0", "-1", "601", "1.5", "null"},
		graceField:   {"-1", "301", "0.5", "null"},
	} {
		for _, bad := range badValues {
			extra := `,"` + key + `":` + bad
			for _, r := range []response{
				s.do(http.MethodPost, "/api/v1/apps", body("invalid", extra), token),
				put(extra),
			} {
				if r.status != http.StatusBadRequest || field(t, r, "field") != key {
					t.Fatalf("%s = %s: response %d %s, want 400 with field %q", key, bad, r.status, r.body, key)
				}
			}
			assertPolicy(s.get(url, token), http.StatusOK, "/", 1.0, 300.0)
		}
	}

	for _, r := range []response{
		put(`,"http_health_path":"","http_health_timeout_seconds":60,"http_health_grace_seconds":0`),
		s.get(url, token),
	} {
		if r.status != http.StatusOK {
			t.Fatalf("reset health settings = %d %s", r.status, r.body)
		}
		policy := decode[domain.App](t, r).HealthCheck()
		if policy.Path != "" || policy.GraceSeconds != 0 || (policy.TimeoutSeconds != 0 && policy.TimeoutSeconds != 60) {
			t.Fatalf("reset health settings = %+v, want the defaults", policy)
		}
	}
	if got := s.scheduler.take(); len(got) != 0 {
		t.Fatalf("saving health settings queued a Deployment: %v", got)
	}
}

func TestQueuedDeploymentKeepsHealthPolicyAcrossRestartAndRollbackUsesCurrentSettings(t *testing.T) {
	s := newSeam(t)
	token := withToken(adminToken)
	base := `{"project_id":"` + s.project() + `","name":"shop","repo_url":"https://example.test/shop.git"`
	created := s.do(http.MethodPost, "/api/v1/apps", base+`,"http_health_path":"/queued","http_health_timeout_seconds":90,"http_health_grace_seconds":30}`, token)
	if created.status != http.StatusCreated {
		t.Fatalf("create App = %d %s", created.status, created.body)
	}
	app := field(t, created, "id").(string)
	queued := s.deploy(app, "")
	updated := s.do(http.MethodPut, "/api/v1/apps/"+app, base+`,"http_health_path":"/current","http_health_timeout_seconds":25,"http_health_grace_seconds":5}`, token)
	if updated.status != http.StatusOK {
		t.Fatalf("update health settings = %d %s", updated.status, updated.body)
	}
	s.scheduler.take()
	s.restartWithReopenedStore()
	assertPolicy := func(id string, status domain.DeploymentStatus, want domain.HTTPHealthCheck) {
		t.Helper()
		dep, err := s.store.GetDeployment(t.Context(), id)
		if err != nil || dep.Status != status || dep.HTTPHealthCheck != want {
			t.Fatalf("Deployment %s: status=%q, health=%+v, err=%v; want %q and %+v", id, dep.Status, dep.HTTPHealthCheck, err, status, want)
		}
	}
	queuedPolicy := domain.HTTPHealthCheck{Path: "/queued", TimeoutSeconds: 90, GraceSeconds: 30}
	assertPolicy(queued, domain.DeploymentQueued, queuedPolicy)
	s.runQueued()
	assertPolicy(queued, domain.DeploymentLive, queuedPolicy)
	if got := s.health.calls(); !slices.Equal(got, []string{s.upstreamOf(app, queued) + "/queued"}) {
		t.Fatalf("restored Deployment probed %v, want the queued path", got)
	}

	current := domain.HTTPHealthCheck{Path: "/current", TimeoutSeconds: 25, GraceSeconds: 5}
	rollback := decodeDeployment(t, "redeploy", s.redeploy(app, queued, token), http.StatusAccepted)
	assertPolicy(rollback.ID, domain.DeploymentQueued, current)
	assertPolicy(s.deploy(app, ""), domain.DeploymentQueued, current)
}

func TestAppRateLimitSettings(t *testing.T) {
	s := newSeam(t)
	base := `{"project_id":"` + s.project() + `","name":"shop","repo_url":"https://example.test/shop.git"`
	token := withToken(adminToken)
	assertPolicy := func(r response, status int, want map[string]any) {
		t.Helper()
		if r.status != status {
			t.Fatalf("status = %d, want %d: %s", r.status, status, r.body)
		}
		policy := field(t, r, "rate_limit")
		if want == nil {
			if policy != nil {
				t.Fatalf("unexpected rate limit: %v", policy)
			}
			return
		}
		got, ok := policy.(map[string]any)
		if !ok || len(got) != len(want) || got["requests_per_second"] != want["requests_per_second"] || got["burst"] != want["burst"] {
			t.Fatalf("rate limit = %v, want %v", policy, want)
		}
	}
	created := s.do(http.MethodPost, "/api/v1/apps", base+`}`, token)
	assertPolicy(created, http.StatusCreated, nil)
	path := "/api/v1/apps/" + field(t, created, "id").(string)
	put := func(extra string) response { return s.do(http.MethodPut, path, base+extra+`}`, token) }
	for _, tc := range []struct {
		extra       string
		rate, burst float64
	}{
		{`,"rate_limit":{}`, 20, 60},
		{`,"rate_limit":{"burst":3}`, 20, 3},
		{`,"rate_limit":{"requests_per_second":7}`, 7, 60},
		{`,"rate_limit":{"requests_per_second":7,"burst":3}`, 7, 3},
		{"", 7, 3},
	} {
		want := map[string]any{"requests_per_second": tc.rate, "burst": tc.burst}
		assertPolicy(put(tc.extra), http.StatusOK, want)
		assertPolicy(s.get(path, token), http.StatusOK, want)
	}
	for _, value := range []string{`false`, `[]`, `{"requests_per_second":0}`, `{"burst":-1}`, `{"burst":1.5}`, `{"burst":null}`, `{"burst":null,"burst":0}`, `{"burst":"2"}`, `{"burst":9223372036854775808}`, `{"unknown":1}`} {
		if got := put(`,"rate_limit":` + value); got.status != http.StatusBadRequest {
			t.Fatalf("PUT rate_limit %s = %d %s, want 400", value, got.status, got.body)
		}
		assertPolicy(s.get(path, token), http.StatusOK, map[string]any{"requests_per_second": 7.0, "burst": 3.0})
	}
	assertPolicy(put(`,"rate_limit":null`), http.StatusOK, nil)
	assertPolicy(s.get(path, token), http.StatusOK, nil)

	created = s.do(http.MethodPost, "/api/v1/apps", `{"project_id":"`+s.project()+`","name":"blog","repo_url":"https://example.test/blog.git","rate_limit":{"burst":5}}`, token)
	assertPolicy(created, http.StatusCreated, map[string]any{"requests_per_second": 20.0, "burst": 5.0})
	assertPolicy(s.get("/api/v1/apps/"+field(t, created, "id").(string), token), http.StatusOK, map[string]any{"requests_per_second": 20.0, "burst": 5.0})
}

func TestAppIPBanSettingsRequireRateLimitingAndStayOptedIn(t *testing.T) {
	s := newSeam(t)
	token := withToken(adminToken)
	base := `{"project_id":"` + s.project() + `","name":"shop","repo_url":"https://example.test/shop.git"`
	created := s.do(http.MethodPost, "/api/v1/apps", base+`,"rate_limit":{}}`, token)
	path := "/api/v1/apps/" + field(t, created, "id").(string)
	want := func(r response, enabled bool) {
		t.Helper()
		if got := field(t, r, "ip_bans"); got != enabled {
			t.Fatalf("ip_bans = %v, want %v: %s", got, enabled, r.body)
		}
	}
	put := func(extra string) response { return s.do(http.MethodPut, path, base+extra+`}`, token) }
	want(created, false)
	want(put(`,"ip_bans":true`), true)
	want(put(""), true)
	want(s.get(path, token), true)
	want(put(`,"rate_limit":null`), false)
	if r := put(`,"ip_bans":true`); r.status != http.StatusBadRequest {
		t.Fatalf("opt-in without rate limiting = %d: %s", r.status, r.body)
	}
	want(put(`,"rate_limit":{}`), false)
}

func TestACreatedAppDefaultsToBranchMainAndADockerfile(t *testing.T) {
	s := newSeam(t)

	got := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","port":3000}`,
		withToken(adminToken))

	if got.status != http.StatusCreated || field(t, got, "branch") != "main" || field(t, got, "build_type") != "dockerfile" {
		t.Errorf("POST /api/v1/apps without branch or build_type = %d %q, want 201 with main and dockerfile", got.status, got.body)
	}
}

func TestAnUpdateChangesTheSettingsAndKeepsTheIDCreationTimeAndEnv(t *testing.T) {
	s := newSeam(t)
	session := s.signedIn()
	created := s.do(http.MethodPost, "/api/v1/apps",
		`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","port":3000,"env":{"DATABASE_URL":"postgres://db"}}`,
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("create = %d %q, want 201", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	createdAt := field(t, created, "created_at")
	nodeID := field(t, created, "node_id").(string)

	got := s.do(http.MethodPut, "/api/v1/apps/"+id,
		`{"project_id":"`+s.project()+`","name":"store","repo_url":"https://example.test/acme/store.git","branch":"release","build_type":"dockerfile","port":8080,"dockerfile_path":"web/Dockerfile","docker_context":".","build_stage":"prod"}`,
		withSession(session))

	want := `{"id":"` + id + `","project_id":"` + s.project() + `","name":"store","internal_name":"store","repo_url":"https://example.test/acme/store.git","branch":"release",` +
		`"build_type":"dockerfile","image":"","registry_username":"","port":8080,"dockerfile_path":"web/Dockerfile","docker_context":".","build_stage":"prod",` +
		`"cpu_limit":null,"memory_limit_mb":null,"ip_bans":false,"state":"not_deployed","node_id":` + asJSON(t, nodeID) + `,` +
		`"domains":[],"volumes":[],"env_names":["DATABASE_URL"],"created_at":` + asJSON(t, createdAt)
	assertJSON(t, "PUT /api/v1/apps/{id}", got, http.StatusOK, want+`}`)
	assertJSON(t, "GET the updated App", s.get("/api/v1/apps/"+id, withSession(session)), http.StatusOK,
		want+`,"deployment_summary":{"active":[],"recent":[],"total":0}}`)
	assertJSON(t, "GET the updated App's env", s.get("/api/v1/apps/"+id+"/env", withSession(session)), http.StatusOK, `{"env":"DATABASE_URL=postgres://db\n"}`)
}

func TestEditingAnAppNeverStartsADeployment(t *testing.T) {
	s := newSeam(t)
	id := s.createApp("shop")

	got := s.do(http.MethodPut, "/api/v1/apps/"+id,
		`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","branch":"next","port":8080}`,
		withToken(adminToken))
	if got.status != http.StatusOK {
		t.Fatalf("PUT = %d %q, want 200", got.status, got.body)
	}

	assertJSON(t, "GET deployments after an edit", s.get("/api/v1/apps/"+id+"/deployments", withToken(adminToken)), http.StatusOK, `[]`)
}

func TestUpdatingAnUnknownAppIsNotFound(t *testing.T) {
	s := newSeam(t)

	got := s.do(http.MethodPut, "/api/v1/apps/nosuchapp",
		`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","port":8080}`,
		withSession(s.signedIn()))

	if got.status != http.StatusNotFound {
		t.Errorf("PUT /api/v1/apps/nosuchapp = %d %q, want 404", got.status, got.body)
	}
	if msg, _ := field(t, got, "error").(string); msg == "" {
		t.Errorf("PUT /api/v1/apps/nosuchapp body = %q, want an {\"error\"} message", got.body)
	}
	if got := s.listApps(withToken(adminToken)); len(got) != 0 {
		t.Errorf("updating an unknown App created %+v, want no Apps", got)
	}
}

func TestAnEditCannotChangeEnvVarsOrTheIDOrCreationTime(t *testing.T) {
	for name, extra := range map[string]string{
		"env":        `,"env":{"A":"1"}`,
		"id":         `,"id":"other"`,
		"created_at": `,"created_at":"2020-01-01T00:00:00Z"`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			id := s.createApp("shop")
			before := s.get("/api/v1/apps/"+id, withToken(adminToken))

			got := s.do(http.MethodPut, "/api/v1/apps/"+id,
				`{"project_id":"`+s.project()+`","name":"store","repo_url":"https://example.test/acme/shop.git","port":8080`+extra+`}`,
				withToken(adminToken))

			if got.status != http.StatusBadRequest {
				t.Errorf("PUT with %s = %d %q, want 400", name, got.status, got.body)
			}
			assertJSON(t, "GET after a refused edit", s.get("/api/v1/apps/"+id, withToken(adminToken)), http.StatusOK, before.body)
		})
	}
}

// Each broken rule answers with the field it is about, so the form can
// show the message beside that field.
func TestEachValidationErrorNamesItsField(t *testing.T) {
	valid := map[string]string{
		"project_id":      "", // the seam's own (see body)
		"name":            `"shop"`,
		"repo_url":        `"https://example.test/acme/shop.git"`,
		"branch":          `"main"`,
		"build_type":      `"dockerfile"`,
		"port":            `8080`,
		"dockerfile_path": `"docker/Dockerfile"`,
		"docker_context":  `"."`,
		"build_stage":     `"runtime"`,
	}
	cases := []struct {
		name   string
		field  string
		value  string
		status int
	}{
		{"no Project", "project_id", `""`, http.StatusBadRequest},
		{"a blank name", "name", `"  "`, http.StatusBadRequest},
		{"a repository starting with a dash", "repo_url", `"-oProxyCommand=x"`, http.StatusBadRequest},
		{"a missing repository", "repo_url", `""`, http.StatusBadRequest},
		{"a branch starting with a dash", "branch", `"-x"`, http.StatusBadRequest},
		{"an unknown build type", "build_type", `"buildpacks"`, http.StatusBadRequest},
		{"nixpacks, which is gone", "build_type", `"nixpacks"`, http.StatusBadRequest},
		{"an absolute Dockerfile path", "dockerfile_path", `"/etc/Dockerfile"`, http.StatusBadRequest},
		{"a Dockerfile path leaving the checkout", "dockerfile_path", `"../Dockerfile"`, http.StatusBadRequest},
		{"an absolute context", "docker_context", `"/"`, http.StatusBadRequest},
		{"a context leaving the checkout", "docker_context", `"app/../.."`, http.StatusBadRequest},
		{"a build stage starting with a dash", "build_stage", `"-x"`, http.StatusBadRequest},
		{"a negative port", "port", `-1`, http.StatusBadRequest},
		{"a port too high", "port", `65536`, http.StatusBadRequest},
		{"a port that is not a number", "port", `"8080"`, http.StatusBadRequest},
	}
	body := func(s *seam, field, value string) string {
		out := "{"
		for _, k := range []string{"project_id", "name", "repo_url", "branch", "build_type", "port", "dockerfile_path", "docker_context", "build_stage"} {
			v := valid[k]
			if k == "project_id" {
				v = `"` + s.project() + `"`
			}
			if k == field {
				v = value
			}
			if out != "{" {
				out += ","
			}
			out += `"` + k + `":` + v
		}
		return out + "}"
	}
	check := func(t *testing.T, what string, got response, status int, wantField string) {
		t.Helper()
		if got.status != status {
			t.Fatalf("%s = %d %q, want %d", what, got.status, got.body, status)
		}
		if f := fieldOf(t, got); f != wantField {
			t.Errorf("%s field = %q, want %q (body %s)", what, f, wantField, got.body)
		}
		if msg, _ := field(t, got, "error").(string); msg == "" {
			t.Errorf("%s body = %q, want an {\"error\"} message", what, got.body)
		}
	}

	for _, tc := range cases {
		t.Run("create with "+tc.name, func(t *testing.T) {
			s := newSeam(t)
			s.createApp("taken")
			got := s.do(http.MethodPost, "/api/v1/apps", body(s, tc.field, tc.value), withSession(s.signedIn()))
			check(t, "POST /api/v1/apps", got, tc.status, tc.field)
		})
		t.Run("update with "+tc.name, func(t *testing.T) {
			s := newSeam(t)
			s.createApp("taken")
			id := s.createApp("shop")
			got := s.do(http.MethodPut, "/api/v1/apps/"+id, body(s, tc.field, tc.value), withSession(s.signedIn()))
			check(t, "PUT /api/v1/apps/{id}", got, tc.status, tc.field)
		})
	}

	t.Run("create with a bad env name", func(t *testing.T) {
		s := newSeam(t)
		got := s.do(http.MethodPost, "/api/v1/apps",
			`{"project_id":"`+s.project()+`","name":"shop","repo_url":"https://example.test/acme/shop.git","port":8080,"env":{"A=B":"1"}}`,
			withToken(adminToken))
		check(t, "POST /api/v1/apps", got, http.StatusBadRequest, "env")
	})
}

// fieldOf is the "field" of an error body, "" when it has none.
func fieldOf(t *testing.T, got response) string {
	t.Helper()
	f, _ := field(t, got, "field").(string)
	return f
}
