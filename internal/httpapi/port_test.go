package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An App saved with port 0 has its port detected at each Deployment,
// which records the port it used and tells the container through PORT.
func TestADeploymentOfAnAppWithNoPortDetectsIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		exposed []int
		want    float64
	}{
		{"from the App's PORT env var", "PORT=5000\n", []int{8080}, 5000},
		{"from the image's single exposed port", "", []int{8080}, 8080},
		{"as 3000 when nothing says", "", nil, 3000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeam(t)
			s.runtime.exposes(tc.exposed...)
			got := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(
				`{"project_id":%q,"name":"shop","repo_url":"https://example.test/acme/shop.git","port":0}`,
				s.project()), withToken(adminToken))
			if got.status != http.StatusCreated {
				t.Fatalf("create App with port 0 = %d %q, want 201", got.status, got.body)
			}
			app := field(t, got, "id").(string)
			if port := field(t, got, "port"); port != 0.0 {
				t.Errorf("App port = %v, want 0", port)
			}
			if tc.env != "" {
				if got := s.do(http.MethodPut, "/api/v1/apps/"+app+"/env", envBody(t, tc.env), withToken(adminToken)); got.status != http.StatusOK {
					t.Fatalf("PUT env = %d %q", got.status, got.body)
				}
			}
			dep := s.deploy(app, "")
			s.runQueued()

			got = s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken))
			if status := field(t, got, "status"); status != "live" {
				t.Fatalf("Deployment = %s, want live", got.body)
			}
			if port := field(t, got, "port"); port != tc.want {
				t.Errorf("Deployment port = %v, want %v", port, tc.want)
			}
			if env := s.runtime.envOf(s.runtime.containersOf(app)[0]); env["PORT"] != fmt.Sprint(tc.want) {
				t.Errorf("container PORT = %q, want %v", env["PORT"], tc.want)
			}
		})
	}
}

func TestInvalidPORTDoesNotLeakInDeploymentStatusOrLog(t *testing.T) {
	for _, port := range []int{0, 8080} {
		t.Run(fmt.Sprint(port), func(t *testing.T) {
			s := newSeam(t)
			session := withSession(s.signedIn())
			const secret = "invalid-port-credential"
			created := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(
				`{"project_id":%q,"name":"shop","repo_url":"https://example.test/acme/shop.git","port":%d}`, s.project(), port), session)
			appID := field(t, created, "id").(string)
			app := "/api/v1/apps/" + appID
			if got := s.do(http.MethodPut, app+"/env", envBody(t, "PORT="+secret+"\n"), session); got.status != http.StatusOK {
				t.Fatalf("save Env = %d", got.status)
			}
			dep := app + "/deployments/" + s.deploy(appID, "")
			s.runQueued()
			if got := s.get(dep, session); field(t, got, "status") != "failed" {
				t.Fatalf("Deployment status = %d", got.status)
			}
			for _, auth := range []option{session, withToken(adminToken)} {
				for _, path := range []string{app, app + "/deployments", dep, dep + "/log"} {
					got := s.get(path, auth)
					if got.status != http.StatusOK || strings.Contains(got.body, secret) {
						t.Fatalf("%s returned %d or exposed PORT", path, got.status)
					}
					if (path == dep || path == dep+"/log") && !strings.Contains(got.body, "PORT env var") {
						t.Fatalf("%s did not explain the invalid PORT", path)
					}
				}
			}
		})
	}
}

func TestAnAppsOwnPortWinsOverDetection(t *testing.T) {
	s := newSeam(t)
	s.runtime.exposes(9999)
	app := s.createApp("shop") // port 8080
	dep := s.deploy(app, "")
	s.runQueued()

	got := s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken))
	if port := field(t, got, "port"); port != 8080.0 {
		t.Errorf("Deployment port = %v, want 8080", port)
	}
}

func TestAnImageExposingSeveralPortsFailsTheDeploymentAskingForThePort(t *testing.T) {
	s := newSeam(t)
	s.runtime.exposes(80, 443)
	got := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(
		`{"project_id":%q,"name":"shop","repo_url":"https://example.test/acme/shop.git"}`,
		s.project()), withToken(adminToken))
	if got.status != http.StatusCreated {
		t.Fatalf("create App with no port = %d %q, want 201", got.status, got.body)
	}
	app := field(t, got, "id").(string)
	dep := s.deploy(app, "")
	s.runQueued()

	got = s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken))
	msg, _ := field(t, got, "error").(string)
	if field(t, got, "status") != "failed" || !strings.Contains(msg, "set the App's port") {
		t.Errorf("Deployment = %s, want failed asking to set the App's port", got.body)
	}
	if ctrs := s.runtime.containersOf(app); len(ctrs) != 0 {
		t.Errorf("containers = %v, want none", ctrs)
	}
}
