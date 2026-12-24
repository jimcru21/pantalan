package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

const catalogURL = "/api/v1/catalog"

func TestCatalogFirstFetchAndRestart(t *testing.T) {
	var calls atomic.Int32
	var available atomic.Bool
	s := newSeam(t, func(c *seamConfig) {
		c.catalogReleases = catalogReleaseFunc(func(context.Context, string) (domain.CatalogSnapshot, error) {
			calls.Add(1)
			if !available.Load() {
				return domain.CatalogSnapshot{}, errors.Join(domain.ErrCatalogDiscovery, errors.New("private upstream detail"))
			}
			return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.3", SHA256: strings.Repeat("a", 64), Bytes: []byte(`{"schemaVersion":1,"templates":[]}`)}, nil
		})
	})
	appID := s.createApp("catalog-neighbor")
	admin := withSession(s.signedIn())
	deployments := "/api/v1/apps/" + appID + "/deployments"
	before := s.get(deployments, admin)
	for _, req := range []struct{ method, path string }{{http.MethodGet, catalogURL}, {http.MethodPost, catalogURL + "/refresh"}} {
		if got := s.do(req.method, req.path, ""); got.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", req.method, req.path, got.status)
		}
	}
	if got := s.get(catalogURL, admin); got.status != http.StatusNoContent || calls.Load() != 0 {
		t.Fatalf("fresh cache = %d, upstream calls = %d; want 204 and no calls", got.status, calls.Load())
	}
	if got := s.do(http.MethodPost, catalogURL+"/refresh", "", admin); got.status != http.StatusServiceUnavailable || strings.Contains(got.body, "private upstream detail") || !strings.Contains(got.body, "could not check GitHub") {
		t.Fatalf("failed first fetch = %d %s", got.status, got.body)
	}
	if got := s.get(catalogURL, admin); got.status != http.StatusNoContent {
		t.Fatalf("failed fetch populated cache: %d %s", got.status, got.body)
	}
	available.Store(true)
	accepted := s.do(http.MethodPost, catalogURL+"/refresh", "", admin)
	if accepted.status != http.StatusOK || !strings.Contains(accepted.body, `"templates":[]`) || !strings.Contains(accepted.body, `"tag":"catalog-v1.2.3"`) {
		t.Fatalf("retry = %d %s, want a verified empty Catalog", accepted.status, accepted.body)
	}
	available.Store(false)
	s.stop()
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	disk, err := sqlite.Open(t.Context(), s.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { disk.Close() })
	s.edges.Store = disk
	s.start()
	t.Cleanup(func() { s.stop() })
	if got := s.get(catalogURL, admin); got.status != http.StatusOK || got.body != accepted.body || calls.Load() != 2 {
		t.Fatalf("restarted cache = %d %s, calls = %d; want the accepted Catalog without checking GitHub", got.status, got.body, calls.Load())
	}
	if got := s.get(deployments, admin); got.status != before.status || got.body != before.body {
		t.Fatalf("browsing changed the App's Deployments: before %d %s, after %d %s", before.status, before.body, got.status, got.body)
	}
}

func TestCatalogRejectsInvalidStagedContent(t *testing.T) {
	const entry = `{"definition":{"schemaVersion":1,"slug":"workbench","revision":1,"applicationVersion":"1.0.0",
		"name":"Workbench","category":"Productivity","description":"An operator workbench.",
		"icon":{"file":"icon.svg","license":"MIT","attribution":"Workbench contributors"},"guide":"guide.md",
		"upstream":{"repository":"https://example.test/workbench","documentation":"https://example.test/workbench/docs"},
		"project":"project","inputs":[{"name":"project","type":"project","required":true},{"name":"app-node","type":"app-node","required":true}],
		"apps":[{"name":"workbench","image":"example/workbench:1.0.0","node":"app-node","volumes":[{"name":"data","mountPath":"/data"}]}]},
		"iconSvg":"<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0h3v3z\"/></svg>",
		"guideMarkdown":"# Getting started"}`
	wrap := func(entries string) string { return `{"schemaVersion":1,"templates":[` + entries + `]}` }
	var candidate atomic.Pointer[string]
	s := newSeam(t, func(c *seamConfig) {
		c.catalogReleases = catalogReleaseFunc(func(context.Context, string) (domain.CatalogSnapshot, error) {
			return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: "catalog-v1.2.3", SHA256: strings.Repeat("a", 64), Bytes: []byte(*candidate.Load())}, nil
		})
	})
	token := withToken(adminToken)
	for _, tc := range []struct{ name, json, reason string }{
		{"missing snapshot version", `{"templates":[]}`, "invalid content"},
		{"unsupported version", `{"schemaVersion":2,"templates":[]}`, "unsupported format"},
		{"malformed", wrap(entry) + "trailing", "invalid content"},
		{"duplicate slug", wrap(entry + "," + entry), "invalid content"},
		{"missing description", wrap(strings.Replace(entry, `"description":"An operator workbench.",`, "", 1)), "invalid content"},
		{"nested schema violation", wrap(strings.Replace(entry, `/data`, `/../data`, 1)), "invalid content"},
		{"unpinned Image", wrap(strings.Replace(entry, `workbench:1.0.0`, `workbench:latest`, 1)), "invalid content"},
		{"wrong guide filename", wrap(strings.Replace(entry, `"guide.md"`, `"/guide.md"`, 1)), "invalid content"},
		{"empty guide payload", wrap(strings.Replace(entry, `# Getting started`, `  `, 1)), "invalid content"},
		{"nonstatic SVG", wrap(strings.Replace(entry, `<path`, `<script/><path`, 1)), "invalid content"},
		{"oversized Catalog", wrap(entry) + strings.Repeat(" ", domain.MaxCatalogBytes), "invalid content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate.Store(&tc.json)
			got := s.do(http.MethodPost, catalogURL+"/refresh", "", token)
			if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, tc.reason) {
				t.Fatalf("refresh = %d %s, want unavailable with %q", got.status, got.body, tc.reason)
			}
			if got := s.get(catalogURL, token); got.status != http.StatusNoContent {
				t.Fatalf("invalid staged Catalog was published: %d %s", got.status, got.body)
			}
		})
	}
	valid := wrap(entry)
	candidate.Store(&valid)
	got := s.do(http.MethodPost, catalogURL+"/refresh", "", token)
	if got.status != http.StatusOK || !strings.Contains(got.body, `"name":"Workbench","category":"Productivity","description":"An operator workbench."`) || !strings.Contains(got.body, `"guide_markdown":"# Getting started"`) {
		t.Fatalf("refresh = %d %s, want browsable Template metadata and embedded content", got.status, got.body)
	}
}

type catalogReleaseFunc func(context.Context, string) (domain.CatalogSnapshot, error)

func (f catalogReleaseFunc) FetchCatalog(ctx context.Context, cachedTag string) (domain.CatalogSnapshot, error) {
	return f(ctx, cachedTag)
}
