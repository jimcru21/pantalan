package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestCatalogRefreshReplacesOnlyTheAcceptedSnapshot(t *testing.T) {
	failures := []struct {
		name, reason string
		err          error
		content      string
	}{
		{name: "discovery", reason: "could not check GitHub", err: domain.ErrCatalogDiscovery},
		{name: "download", reason: "could not download", err: domain.ErrCatalogDownload},
		{name: "verification", reason: "could not verify", err: domain.ErrCatalogUnverified},
		{name: "validation", reason: "unsupported format", content: `{"schemaVersion":2,"templates":[]}`},
	}

	revised := strings.NewReplacer(`"revision":1`, `"revision":2`, "An operator workbench.", "A revised operator workbench.").Replace(catalogEntry)
	added := strings.NewReplacer("workbench", "notebook", "Workbench", "Notebook").Replace(catalogEntry)
	snapshot := func(tag, hash, content string) domain.CatalogSnapshot {
		return domain.CatalogSnapshot{Repository: "jimcru21/pantalan-templates", Tag: tag, SHA256: strings.Repeat(hash, 64), Bytes: []byte(content)}
	}
	first := snapshot("catalog-v1.2.3", "a", wrapCatalogEntries(catalogEntry))
	next := snapshot("catalog-v1.2.4", "b", wrapCatalogEntries(revised+","+added))
	started := make(chan struct{})
	release := make(chan struct{})
	unhold := sync.OnceFunc(func() { close(release) })
	defer unhold()
	var calls atomic.Int32
	s := newSeam(t, func(c *seamConfig) {
		c.catalogReleases = catalogReleaseFunc(func(ctx context.Context, cachedTag string) (domain.CatalogSnapshot, error) {
			switch call := int(calls.Add(1)); call {
			case 1:
				return first, nil
			case 2:
				close(started)
				select {
				case <-release:
					return next, nil
				case <-ctx.Done():
					return domain.CatalogSnapshot{}, ctx.Err()
				}
			case 3:
				if cachedTag != next.Tag {
					return first, nil
				}
				return domain.CatalogSnapshot{Repository: next.Repository, Tag: next.Tag}, nil
			default:
				if call-4 >= len(failures) {
					return domain.CatalogSnapshot{}, domain.ErrCatalogDiscovery
				}
				failure := failures[call-4]
				if failure.err != nil {
					return domain.CatalogSnapshot{}, errors.Join(failure.err, errors.New("private upstream detail"))
				}
				return snapshot("catalog-v1.2.5", "c", failure.content), nil
			}
		})
	})
	token := withToken(adminToken)
	appID := s.createApp("catalog-app")
	s.mustAddVolume(appID, "/data")
	s.deployNow(appID, "")
	app := "/api/v1/apps/" + appID
	dbID := s.createDatabase("catalog-db")
	s.waitForDatabase(dbID)
	db := "/api/v1/databases/" + dbID
	resources := make(map[string]string)
	for _, path := range []string{app, app + "/volumes", app + "/deployments", db} {
		got := s.get(path, token)
		if got.status != http.StatusOK {
			t.Fatalf("read fixture %s = %d %s", path, got.status, got.body)
		}
		resources[path] = got.body
	}

	refresh := func(opts ...option) response {
		return s.do(http.MethodPost, catalogURL+"/refresh", "", append(opts, token)...)
	}
	accepted := refresh()
	if accepted.status != http.StatusOK || !strings.Contains(accepted.body, `"tag":"catalog-v1.2.3"`) {
		t.Fatalf("initial refresh = %d %s", accepted.status, accepted.body)
	}

	updated := make(chan response, 1)
	go func() { updated <- refresh() }()
	select {
	case <-started:
	case got := <-updated:
		t.Fatalf("refresh never checked the new release: %d %s", got.status, got.body)
	}
	secondSent := make(chan struct{})
	checked := make(chan response, 1)
	go func() {
		checked <- refresh(func(r *http.Request) {
			sent := sync.OnceFunc(func() { close(secondSent) })
			trace := &httptrace.ClientTrace{WroteRequest: func(httptrace.WroteRequestInfo) { sent() }}
			*r = *r.WithContext(httptrace.WithClientTrace(r.Context(), trace))
		})
	}()
	<-secondSent
	select {
	case got := <-checked:
		t.Fatalf("second refresh returned while the first was still checking: %d %s", got.status, got.body)
	case <-time.After(100 * time.Millisecond):
	}
	if got := s.get(catalogURL, token); got.status != accepted.status || got.body != accepted.body {
		t.Fatalf("read during refresh = %d %s, want the previous Catalog", got.status, got.body)
	}
	unhold()

	replacement := <-updated
	if replacement.status != http.StatusOK {
		t.Fatalf("replacement refresh = %d %s", replacement.status, replacement.body)
	}
	for _, want := range []string{`"tag":"catalog-v1.2.4"`, `"sha256":"` + next.SHA256 + `"`, "A revised operator workbench.", `"name":"Notebook"`} {
		if !strings.Contains(replacement.body, want) {
			t.Fatalf("replacement lacks %q: %s", want, replacement.body)
		}
	}
	if got := <-checked; got.status != replacement.status || got.body != replacement.body {
		t.Fatalf("concurrent check = %d %s, want the newly accepted Catalog unchanged", got.status, got.body)
	}
	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			got := refresh()
			if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, failure.reason) || strings.Contains(got.body, "private upstream detail") {
				t.Fatalf("failed refresh = %d %s, want safe feedback about %s", got.status, got.body, failure.name)
			}
			if got := s.get(catalogURL, token); got.status != replacement.status || got.body != replacement.body {
				t.Fatalf("failed refresh replaced accepted Catalog: %d %s", got.status, got.body)
			}
		})
	}
	for path, before := range resources {
		if got := s.get(path, token); got.status != http.StatusOK || got.body != before {
			t.Errorf("refresh changed %s: before %s, after %d %s", path, before, got.status, got.body)
		}
	}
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
	if got := s.get(catalogURL, token); got.status != replacement.status || got.body != replacement.body || calls.Load() != 7 {
		t.Fatalf("reopened cache = %d %s, calls = %d; want the replacement without checking GitHub", got.status, got.body, calls.Load())
	}
}

const catalogEntry = `{"definition":{"schemaVersion":1,"slug":"workbench","revision":1,"applicationVersion":"1.0.0",
		"name":"Workbench","category":"Productivity","description":"An operator workbench.",
		"icon":{"file":"icon.svg","license":"MIT","attribution":"Workbench contributors"},"guide":"guide.md",
		"upstream":{"repository":"https://example.test/workbench","documentation":"https://example.test/workbench/docs"},
		"project":"project","inputs":[{"name":"project","type":"project","required":true},{"name":"app-node","type":"app-node","required":true}],
		"apps":[{"name":"workbench","image":"example/workbench:1.0.0","node":"app-node","volumes":[{"name":"data","mountPath":"/data"}]}]},
		"iconSvg":"<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0h3v3z\"/></svg>",
		"guideMarkdown":"# Getting started"}`

func wrapCatalogEntries(entries string) string {
	return `{"schemaVersion":1,"templates":[` + entries + `]}`
}

func TestCatalogRejectsInvalidStagedContent(t *testing.T) {
	const entry = catalogEntry
	wrap := wrapCatalogEntries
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
