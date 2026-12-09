package proxy_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/proxy"
)

func TestProxyRoutesByHostAndPreservesHostHeader(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Host)
	}))
	defer backend.Close()

	p := proxy.New(slog.New(slog.DiscardHandler))
	p.SetRoute("App.Example.test", strings.TrimPrefix(backend.URL, "http://"))

	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://app.example.test:8080/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "app.example.test:8080" {
		t.Errorf("upstream saw Host %q, want the public host", got)
	}

	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://unknown.test/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown host status = %d, want 404", rec.Code)
	}
}

func TestAnAppSeesHTTPSAsTheForwardedSchemeOfARequestOverHTTPS(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Header.Get("X-Forwarded-Proto"))
	}))
	defer backend.Close()
	p := proxy.New(slog.New(slog.DiscardHandler))
	p.SetRoute("app.example.test", strings.TrimPrefix(backend.URL, "http://"))
	front := httptest.NewTLSServer(p)
	defer front.Close()

	req, _ := http.NewRequest(http.MethodGet, front.URL+"/", nil)
	req.Host = "app.example.test"
	resp, err := front.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "https" {
		t.Errorf("the App saw X-Forwarded-Proto %q, want https", got)
	}
}

func TestRemoveRoutesToRemovesEveryHostOfThatUpstreamOnly(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer backend.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()

	p := proxy.New(slog.New(slog.DiscardHandler))
	p.SetRoute("old.example.test", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("new.example.test", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("other.example.test", strings.TrimPrefix(other.URL, "http://"))

	p.RemoveRoutesTo(strings.TrimPrefix(backend.URL, "http://"))

	for host, want := range map[string]int{
		"old.example.test":   http.StatusNotFound,
		"new.example.test":   http.StatusNotFound,
		"other.example.test": http.StatusOK,
	} {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
		if rec.Code != want {
			t.Errorf("%s status = %d, want %d", host, rec.Code, want)
		}
	}
}

func TestARedirectAnswers308ToTheTargetKeepingThePathAndQuery(t *testing.T) {
	p := proxy.New(slog.New(slog.DiscardHandler))
	p.SetRedirect("Example.test", "www.example.test")

	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://example.TEST:8080/cart/items?id=7&q=a+b", nil))
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rec.Code)
	}
	if got, want := rec.Header().Get("Location"), "http://www.example.test/cart/items?id=7&q=a+b"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}

	p.RemoveRoute("example.test")
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status after RemoveRoute = %d, want 404", rec.Code)
	}
}
