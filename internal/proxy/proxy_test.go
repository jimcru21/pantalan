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
	"github.com/pantalan/pantalan/internal/service"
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
	p.SetRoute("shop.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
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
	p.SetRoute("shop.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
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
	p.SetRoute("shop.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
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
	p.SetRoute("App.Example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))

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
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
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

// headersSeen is the headers an App sees for a request from source
// (host:port) sent with the headers sent.
func headersSeen(t *testing.T, source string, sent map[string]string) http.Header {
	t.Helper()
	var seen http.Header
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header
	}))
	defer backend.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	req := httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil)
	req.RemoteAddr = source
	for k, v := range sent {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	return seen
}

// forwardedFor is the X-Forwarded-For an App sees for a request from
// source (host:port), sent with CF-Connecting-IP cf unless cf is empty.
func forwardedFor(t *testing.T, source, cf string) string {
	t.Helper()
	sent := map[string]string{}
	if cf != "" {
		sent["CF-Connecting-IP"] = cf
	}
	return headersSeen(t, source, sent).Get("X-Forwarded-For")
}

// forged is the client-IP headers a client can send to pass as 6.6.6.6.
var forged = map[string]string{
	"CF-Connecting-IP": "6.6.6.6",
	"True-Client-IP":   "6.6.6.6",
	"X-Real-IP":        "6.6.6.6",
}

func TestClientIPHeadersFromOutsideCloudflareNeverReachTheApp(t *testing.T) {
	seen := headersSeen(t, "198.51.100.4:5000", forged)
	for h := range forged {
		if v, ok := seen[http.CanonicalHeaderKey(h)]; ok {
			t.Errorf("from outside Cloudflare, the App saw %s %q, want none", h, v)
		}
	}
}

func TestFromCloudflareTheAppSeesCFConnectingIPButNoXRealIP(t *testing.T) {
	seen := headersSeen(t, "173.245.48.7:443", forged)
	for _, h := range []string{"CF-Connecting-IP", "True-Client-IP"} {
		if got := seen.Get(h); got != "6.6.6.6" {
			t.Errorf("from Cloudflare, the App saw %s %q, want 6.6.6.6", h, got)
		}
	}
	if got := seen.Get("X-Forwarded-For"); got != "6.6.6.6" {
		t.Errorf("from Cloudflare, the App saw X-Forwarded-For %q, want 6.6.6.6", got)
	}
	if v, ok := seen[http.CanonicalHeaderKey("X-Real-IP")]; ok {
		t.Errorf("from Cloudflare, the App saw X-Real-IP %q, want none", v)
	}
}

func TestAnAppSeesCFConnectingIPAsTheClientIPOfARequestFromCloudflare(t *testing.T) {
	for source, want := range map[string]string{
		"173.245.48.7:443":        "203.0.113.9",
		"[2606:4700::6810:1]:443": "2001:db8::9",
	} {
		cf := want
		if got := forwardedFor(t, source, cf); got != want {
			t.Errorf("from Cloudflare's %s, the App saw X-Forwarded-For %q, want %q", source, got, want)
		}
	}
}

func TestCFConnectingIPFromOutsideCloudflareIsIgnored(t *testing.T) {
	for source, want := range map[string]string{
		"198.51.100.4:5000":  "198.51.100.4",
		"[2001:db8::4]:5000": "2001:db8::4",
	} {
		if got := forwardedFor(t, source, "203.0.113.9"); got != want {
			t.Errorf("from %s with a CF-Connecting-IP, the App saw X-Forwarded-For %q, want the source %q", source, got, want)
		}
	}
}

func TestARequestFromCloudflareWithoutCFConnectingIPIsUnchanged(t *testing.T) {
	if got := forwardedFor(t, "173.245.48.7:443", ""); got != "173.245.48.7" {
		t.Errorf("the App saw X-Forwarded-For %q, want the source 173.245.48.7", got)
	}
}

func TestRemoveRoutesToRemovesEveryHostOfThatUpstreamOnly(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer backend.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()

	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("old.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("new.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("other.example.test", "app1", strings.TrimPrefix(other.URL, "http://"))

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

func TestTrafficIsCountedPerAppAcrossItsDomainsAndRedirectsAddNothing(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer backend.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), certificates{"secure.example.test": true}.has)
	p.SetRoute("shop.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("www.shop.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRoute("secure.example.test", "app1", strings.TrimPrefix(backend.URL, "http://"))
	p.SetRedirect("old.example.test", "shop.example.test")
	p.SetRoute("blog.example.test", "app2", strings.TrimPrefix(other.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	get(t, front.Client(), front.URL+"/", "shop.example.test")
	get(t, front.Client(), front.URL+"/fail", "www.shop.example.test")
	// A new Deployment mid-minute: the same App, a new upstream.
	p.SetRoute("shop.example.test", "app1", strings.TrimPrefix(other.URL, "http://"))
	get(t, front.Client(), front.URL+"/", "shop.example.test")
	get(t, front.Client(), front.URL+"/", "old.example.test")    // a redirecting Domain
	get(t, front.Client(), front.URL+"/", "secure.example.test") // plain HTTP sent to HTTPS
	get(t, front.Client(), front.URL+"/", "unknown.example.test")

	got := p.TakeTraffic()
	if a := got["app1"]; a.Requests != 3 || a.Errors != 1 || a.P95 <= 0 {
		t.Errorf("app1's Traffic = %+v, want 3 requests, 1 of them a 5xx, and a p95", a)
	}
	// An App with a Domain but no request: zeros, not missing.
	if b, ok := got["app2"]; !ok || b != (service.Traffic{}) {
		t.Errorf("app2's Traffic = %+v (there: %v), want zeros", b, ok)
	}
	if len(got) != 2 {
		t.Errorf("Traffic for %d Apps, want 2: %+v", len(got), got)
	}
	if again := p.TakeTraffic(); again["app1"] != (service.Traffic{}) {
		t.Errorf("app1's Traffic after a take = %+v, want counting again from zero", again["app1"])
	}
}

func TestAnUnreachableAppCountsAsA5xx(t *testing.T) {
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	gone.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(gone.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	if resp := get(t, front.Client(), front.URL+"/", "app.example.test"); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	if got := p.TakeTraffic()["app1"]; got.Requests != 1 || got.Errors != 1 {
		t.Errorf("Traffic = %+v, want 1 request, a 5xx", got)
	}
}
