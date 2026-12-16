package httpapi_test

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The admin tools are served on a second port of the Dashboard (ADR
// 0008), so a page there shares the session cookie's host. A browser
// marks its requests as another origin: an Origin naming the other port,
// and Sec-Fetch-Site "same-site", not "same-origin".

// adminToolOrigin is the Dashboard's own scheme and host on another port.
func (s *seam) adminToolOrigin() option {
	s.t.Helper()
	u, err := url.Parse(s.srv.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		s.t.Fatal(err)
	}
	other := u.Scheme + "://" + net.JoinHostPort(u.Hostname(), strconv.Itoa(port+1))
	return func(r *http.Request) {
		r.Header.Set("Origin", other)
		r.Header.Set("Sec-Fetch-Site", "same-site")
	}
}

// dashboardOrigin marks a request as the Dashboard's own page sends it.
func (s *seam) dashboardOrigin() option {
	return func(r *http.Request) {
		r.Header.Set("Origin", s.srv.URL)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

// stateChangingRoutes reads every POST, PUT, PATCH and DELETE pattern
// under /api the package registers, so a route added later is covered
// without anyone listing it here.
func stateChangingRoutes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`"((?:POST|PUT|PATCH|DELETE) /api/[^"]*)"`)
	var routes []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pattern.FindAllStringSubmatch(string(src), -1) {
			routes = append(routes, m[1])
		}
	}
	if len(routes) == 0 {
		t.Fatal("found no state-changing route under /api: the route pattern no longer matches how routes are registered")
	}
	return routes
}

var wildcard = regexp.MustCompile(`\{[^}]*\}`)

func TestEveryStateChangingRouteRefusesACrossOriginSession(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	origins := map[string]option{"admin tool's port": s.adminToolOrigin()}
	for name, from := range crossOrigin {
		origins[name] = from
	}

	for _, route := range stateChangingRoutes(t) {
		method, pattern, _ := strings.Cut(route, " ")
		path := wildcard.ReplaceAllString(pattern, "x")
		t.Run(route, func(t *testing.T) {
			for name, from := range origins {
				if got := s.do(method, path, "{}", session, from); got.status != http.StatusForbidden {
					t.Errorf("%s %s with a session cookie from %s = %d %q, want 403", method, path, name, got.status, got.body)
				}
			}
			// So the 403 above is the origin check's, not the route's own.
			if got := s.do(method, path, "{}", session, s.dashboardOrigin()); got.status == http.StatusForbidden {
				t.Errorf("%s %s with a session cookie from the Dashboard = 403 %q, want the route's own answer", method, path, got.body)
			}
		})
	}
}

func TestTheAdminToolsPortCannotCreateUpdateOrDeleteWithTheSession(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	id := s.createProject("Shop")

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/projects", `{"name":"Evil"}`},
		{http.MethodPut, "/api/v1/projects/" + id, `{"name":"Evil","upload_limit_mb":512}`},
		{http.MethodDelete, "/api/v1/projects/" + id, ""},
	} {
		if got := s.do(tc.method, tc.path, tc.body, session, s.adminToolOrigin()); got.status != http.StatusForbidden {
			t.Errorf("%s %s from the admin tool's port = %d %q, want 403", tc.method, tc.path, got.status, got.body)
		}
	}
	if got := s.get("/api/v1/projects", session); got.status != http.StatusOK || strings.Contains(got.body, "Evil") || !strings.Contains(got.body, `"name":"Shop"`) {
		t.Errorf("GET /api/v1/projects after refused requests = %d %q, want Shop alone, unchanged", got.status, got.body)
	}
}

func TestTheDashboardsOwnOriginCreatesUpdatesAndDeletesWithTheSession(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())

	created := s.do(http.MethodPost, "/api/v1/projects", `{"name":"Shop"}`, session, s.dashboardOrigin())
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/projects from the Dashboard = %d %q, want 201", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	if got := s.do(http.MethodPut, "/api/v1/projects/"+id, `{"name":"Store","upload_limit_mb":512}`, session, s.dashboardOrigin()); got.status != http.StatusOK {
		t.Errorf("PUT /api/v1/projects/%s from the Dashboard = %d %q, want 200", id, got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+id, "", session, s.dashboardOrigin()); got.status != http.StatusNoContent {
		t.Errorf("DELETE /api/v1/projects/%s from the Dashboard = %d %q, want 204", id, got.status, got.body)
	}
}

func TestTheAdminTokenCreatesUpdatesAndDeletesFromAnyOrigin(t *testing.T) {
	s := newSeam(t)
	token := withToken(adminToken)

	created := s.do(http.MethodPost, "/api/v1/projects", `{"name":"Shop"}`, token, s.adminToolOrigin())
	if created.status != http.StatusCreated {
		t.Fatalf("POST /api/v1/projects with the Admin Token from another origin = %d %q, want 201", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	if got := s.do(http.MethodPut, "/api/v1/projects/"+id, `{"name":"Store","upload_limit_mb":512}`, token, s.adminToolOrigin()); got.status != http.StatusOK {
		t.Errorf("PUT /api/v1/projects/%s with the Admin Token from another origin = %d %q, want 200", id, got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+id, "", token, s.adminToolOrigin()); got.status != http.StatusNoContent {
		t.Errorf("DELETE /api/v1/projects/%s with the Admin Token from another origin = %d %q, want 204", id, got.status, got.body)
	}
}
