package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestInternalNamePreviewUsesWorkloadRulesAndRequiresAuthentication(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	const path = "/api/v1/internal-name-preview"
	const unicodeName = `{"name":" İCE  Kelvin Χ North! "}`
	if got := s.do(http.MethodPost, path, unicodeName); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview = %d", got.status)
	}
	if got := s.do(http.MethodPost, path, unicodeName, session, s.adminToolOrigin()); got.status != http.StatusForbidden {
		t.Fatalf("cross-origin preview = %d", got.status)
	}
	for body, want := range map[string]string{unicodeName: "ice-kelvin-north", `{"name":"!!!"}`: ""} {
		if got := s.do(http.MethodPost, path, body, session); got.status != http.StatusOK || field(t, got, "internal_name") != want {
			t.Fatalf("preview = %d %s, want %q", got.status, got.body, want)
		}
	}
}

func TestTemplateReviewUsesAcceptedCatalogInTheSelectedProject(t *testing.T) {
	entry := strings.NewReplacer(
		`{"name":"app-node","type":"app-node","required":true}`, `{"name":"app-node","type":"app-node","required":true},
			{"name":"db-node","type":"app-node","required":true},{"name":"hostname","type":"hostname","required":true},
			{"name":"db-password","type":"secret","required":true},{"name":"smtp-user","type":"string","required":false,"group":"advanced","requiredWith":"smtp-password"},
			{"name":"smtp-password","type":"secret","required":false,"group":"advanced","requiredWith":"smtp-user"},
			{"name":"smtp-port","type":"port","required":false,"group":"advanced","default":587}`,
		`"volumes":[`, `"httpPort":80,"domains":[{"name":"public","scheme":"https","hostname":"hostname"}],"volumes":[`,
		`"mountPath":"/data"}]}]`, `"mountPath":"/data"}]}],"databases":[{"name":"workbench-db","engine":"postgresql","version":"17","node":"db-node","passwordInput":"db-password","username":"workbench","databaseName":"workbench"}]`,
		`# Getting started`, `# Pretend guide App`,
	).Replace(catalogEntry)
	first := domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.3", SHA256: strings.Repeat("a", 64), Bytes: []byte(wrapCatalogEntries(entry))}
	second := domain.CatalogSnapshot{Repository: first.Repository, Tag: "catalog-v1.2.4", SHA256: strings.Repeat("b", 64), Bytes: []byte(wrapCatalogEntries(strings.Replace(entry, `"revision":1`, `"revision":2`, 1)))}
	var calls atomic.Int32
	s := newSeam(t, func(c *seamConfig) {
		c.catalogReleases = catalogReleaseFunc(func(_ context.Context, tag string) (domain.CatalogSnapshot, error) {
			calls.Add(1)
			if tag == "" {
				return first, nil
			}
			return second, nil
		})
	})
	projectID := s.createProject("Review destination")
	appID := s.createApp("neighbor")
	remote, _, _ := s.readyAppNode("review-app-node")
	build, _ := s.addNodeOf(domain.NodeRoleBuild)
	pending, _ := s.addAppNode()
	path := "/api/v1/projects/" + projectID + "/templates/workbench/review"
	session := withSession(s.signedIn())
	review := func(path string) response { return s.do(http.MethodPost, path, "", session, s.dashboardOrigin()) }
	if got := s.do(http.MethodPost, path, ""); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated review = %d %s", got.status, got.body)
	}
	if got := s.do(http.MethodPost, path, "", session, s.adminToolOrigin()); got.status != http.StatusForbidden {
		t.Fatalf("cross-origin review = %d %s", got.status, got.body)
	}
	if got := review(path); got.status != http.StatusNotFound || calls.Load() != 0 {
		t.Fatalf("review without accepted Catalog = %d %s, %d fetches", got.status, got.body, calls.Load())
	}
	resources := map[string]string{}
	for _, resource := range []string{"/api/v1/projects", "/api/v1/apps", "/api/v1/databases", "/api/v1/apps/" + appID + "/volumes", "/api/v1/apps/" + appID, "/api/v1/apps/" + appID + "/deployments"} {
		got := s.get(resource, session)
		if got.status != http.StatusOK {
			t.Fatalf("GET %s = %d %s", resource, got.status, got.body)
		}
		resources[resource] = got.body
	}
	refresh := func() {
		t.Helper()
		if got := s.do(http.MethodPost, catalogURL+"/refresh", "", session); got.status != http.StatusOK {
			t.Fatalf("refresh = %d %s", got.status, got.body)
		}
	}
	refresh()
	if got := review(strings.Replace(path, projectID, "missing-project", 1)); got.status != http.StatusNotFound {
		t.Fatalf("review in a missing Project = %d %s", got.status, got.body)
	}
	if got := review(strings.Replace(path, "workbench", "missing-template", 1)); got.status != http.StatusNotFound {
		t.Fatalf("review for a missing Template = %d %s", got.status, got.body)
	}
	got := s.do(http.MethodPost, path, `{"project":{"name":"Client destination"},"apps":[]}`, session)
	if got.status != http.StatusOK {
		t.Fatalf("review = %d %s", got.status, got.body)
	}
	for _, want := range []string{first.Repository, first.Tag, first.SHA256, `"slug":"workbench"`, `"revision":1`, `"name":"Review destination"`, `"name":"workbench"`, `"name":"workbench-db"`, `"mountPath":"/data"`, `"hostname":"hostname"`, `"node":"app-node"`, `"node":"db-node"`, `"type":"secret"`, `"requiredWith":"smtp-user"`, `"group":"advanced"`, `"default":587`, remote, domain.FirstNodeID} {
		if !strings.Contains(got.body, want) {
			t.Errorf("review omits %q: %s", want, got.body)
		}
	}
	for _, notWanted := range []string{"Client destination", "Pretend guide App", build, pending, `"node_id"`} {
		if strings.Contains(got.body, notWanted) {
			t.Errorf("review exposes %q: %s", notWanted, got.body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("review fetched upstream: %d calls", calls.Load())
	}
	refresh()
	if got := review(path); got.status != http.StatusOK || !strings.Contains(got.body, second.SHA256) || !strings.Contains(got.body, `"revision":2`) {
		t.Errorf("review after refresh = %d %s", got.status, got.body)
	}
	for _, id := range []string{domain.FirstNodeID, remote} {
		if err := s.store.SetNodeState(t.Context(), id, domain.NodeSettingUp); err != nil {
			t.Fatal(err)
		}
	}
	if got := review(path); got.status != http.StatusOK || !strings.Contains(got.body, `"app_nodes":[]`) {
		t.Errorf("review with no eligible App Node = %d %s", got.status, got.body)
	}
	for resource, before := range resources {
		if got := s.get(resource, session); got.status != http.StatusOK || got.body != before {
			t.Errorf("review or refresh changed %s: before %s, after %d %s", resource, before, got.status, got.body)
		}
	}
}
