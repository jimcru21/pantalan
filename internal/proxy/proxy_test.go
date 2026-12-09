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

// noCertificates is the hosts that have a Certificate: none.
func noCertificates(string) bool { return false }

// certificates says which hosts have a Certificate, by lowercased host;
// set it to change which ones do.
type certificates map[string]bool

func (c certificates) has(host string) bool { return c[host] }

// get requests url with host as Host from client, without following a
// redirect.
func get(t *testing.T, client *http.Client, url, host string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestPlainHTTPOnAHostWithACertificateGets308ToHTTPSKeepingThePathAndQuery(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer backend.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), certificates{"shop.example.test": true}.has)
	p.SetRoute("shop.example.test", strings.TrimPrefix(backend.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	resp := get(t, front.Client(), front.URL+"/cart/items?id=7&q=a+b", "Shop.example.test")
	if resp.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", resp.StatusCode)
	}
	if got, want := resp.Header.Get("Location"), "https://shop.example.test/cart/items?id=7&q=a+b"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
	if hsts := resp.Header.Get("Strict-Transport-Security"); hsts != "" {
		t.Errorf("Strict-Transport-Security = %q, want none", hsts)
	}
}

func TestAHostServesPlainHTTPUntilItsCertificateAppearsThenRedirectsToHTTPS(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "the app")
	}))
	defer backend.Close()
	certs := certificates{}
	p := proxy.New(slog.New(slog.DiscardHandler), certs.has)
	p.SetRoute("shop.example.test", strings.TrimPrefix(backend.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	if resp := get(t, front.Client(), front.URL+"/", "shop.example.test"); resp.StatusCode != http.StatusOK {
		t.Fatalf("plain HTTP without a Certificate = %d, want 200 from the App", resp.StatusCode)
	}
	certs["shop.example.test"] = true
	resp := get(t, front.Client(), front.URL+"/", "shop.example.test")
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "https://shop.example.test/" {
		t.Errorf("plain HTTP once the Certificate is issued = %d to %q, want 308 to https://shop.example.test/", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestHTTPSOnAHostWithACertificateIsServed(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer backend.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), certificates{"shop.example.test": true}.has)
	p.SetRoute("shop.example.test", strings.TrimPrefix(backend.URL, "http://"))
	front := httptest.NewTLSServer(p)
	defer front.Close()

	if resp := get(t, front.Client(), front.URL+"/", "shop.example.test"); resp.StatusCode != http.StatusOK {
		t.Errorf("HTTPS with a Certificate = %d, want 200 from the App", resp.StatusCode)
	}
}

func TestARedirectTargetsHTTPSOnlyWhenTheTargetHasACertificateInOneHop(t *testing.T) {
	p := proxy.New(slog.New(slog.DiscardHandler), certificates{"secure.example.test": true, "www.secure.example.test": true}.has)
	p.SetRedirect("secure.example.test", "www.secure.example.test")
	p.SetRedirect("plain.example.test", "www.plain.example.test")
	p.SetRedirect("www.secure.example.test", "WWW.Plain.example.test")
	httpFront := httptest.NewServer(p)
	defer httpFront.Close()
	httpsFront := httptest.NewTLSServer(p)
	defer httpsFront.Close()

	for _, front := range []*httptest.Server{httpFront, httpsFront} {
		for host, want := range map[string]string{
			"secure.example.test":     "https://www.secure.example.test/a?b=c",
			"plain.example.test":      "http://www.plain.example.test/a?b=c",
			"www.secure.example.test": "http://WWW.Plain.example.test/a?b=c",
		} {
			resp := get(t, front.Client(), front.URL+"/a?b=c", host)
			if got := resp.Header.Get("Location"); resp.StatusCode != http.StatusPermanentRedirect || got != want {
				t.Errorf("%s on %s = %d to %q, want 308 to %q", front.URL[:5], host, resp.StatusCode, got, want)
			}
		}
	}
}

func TestProxyRoutesByHostAndPreservesHostHeader(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Host)
	}))
	defer backend.Close()

	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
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
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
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

	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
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
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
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
