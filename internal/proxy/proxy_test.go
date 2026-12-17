package proxy_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	var logs bytes.Buffer
	p := proxy.New(slog.New(slog.NewTextHandler(&logs, nil)), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(gone.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	if resp := get(t, front.Client(), front.URL+"/", "app.example.test"); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	if got := p.TakeTraffic()["app1"]; got.Requests != 1 || got.Errors != 1 {
		t.Errorf("Traffic = %+v, want 1 request, a 5xx", got)
	}
	if !strings.Contains(logs.String(), "upstream error") { // read after the take, which follows the log
		t.Errorf("logged %q, want an upstream error", logs.String())
	}
}

func TestAVisitorWhoLeavesBeforeTheAppAnswersCountsAsARequestNotAnError(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // a slow App: answers only after the visitor has left
	}))
	defer app.Close()
	var logs bytes.Buffer
	p := proxy.New(slog.New(slog.NewTextHandler(&logs, nil)), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, front.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "app.example.test"
	if resp, err := front.Client().Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("answered %d, want the request cancelled", resp.StatusCode)
	}

	if got := waitForTraffic(t, p, "app1"); got.Requests != 1 || got.Errors != 0 || got.P95 < 100*time.Millisecond {
		t.Errorf("Traffic = %+v, want 1 request, no 5xx, and the wait in the p95", got)
	}
	if strings.Contains(logs.String(), "upstream error") {
		t.Errorf("logged %q, want no upstream error", logs.String())
	}
}

func TestAnAppThatDropsTheConnectionCountsAsA5xxAndIsLogged(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}))
	defer app.Close()
	var logs bytes.Buffer
	p := proxy.New(slog.New(slog.NewTextHandler(&logs, nil)), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	if resp := get(t, front.Client(), front.URL+"/", "app.example.test"); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	if got := p.TakeTraffic()["app1"]; got.Requests != 1 || got.Errors != 1 {
		t.Errorf("Traffic = %+v, want 1 request, a 5xx", got)
	}
	if !strings.Contains(logs.String(), "upstream error") { // read after the take, which follows the log
		t.Errorf("logged %q, want an upstream error", logs.String())
	}
}

// waitForTraffic takes app's Traffic until a request shows in it: the
// proxy counts a request the visitor left only once it has given up on
// the App.
func waitForTraffic(t *testing.T, p *proxy.Proxy, app string) service.Traffic {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got := p.TakeTraffic()[app]; got.Requests > 0 {
			return got
		}
	}
	t.Fatalf("no request counted for %s", app)
	return service.Traffic{}
}

// countingApp is an App answering 1 KB after 2 ms, and the count of
// connections the proxy has opened to it.
func countingApp(t *testing.T) (upstream string, opened *atomic.Int64) {
	t.Helper()
	opened = &atomic.Int64{}
	app := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Millisecond)
		w.Write(make([]byte, 1024))
	}))
	app.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			opened.Add(1)
		}
	}
	app.Start()
	t.Cleanup(app.Close)
	return strings.TrimPrefix(app.URL, "http://"), opened
}

func TestConcurrentRequestsReuseConnectionsToTheAppAcrossARouteReplacement(t *testing.T) {
	upstream, opened := countingApp(t)
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	const clients, rounds = 20, 10
	for round := range rounds {
		// Each round, a new Deployment to the same upstream replaces the route.
		p.SetRoute("app.example.test", "app1", upstream)
		var wg sync.WaitGroup
		for range clients {
			wg.Go(func() {
				rec := httptest.NewRecorder()
				p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil))
				if rec.Code != http.StatusOK {
					t.Errorf("round %d: status = %d, want 200", round, rec.Code)
				}
			})
		}
		wg.Wait()
	}
	if got := opened.Load(); got > 2*clients {
		t.Errorf("%d clients × %d rounds opened %d connections to the App, want at most %d", clients, rounds, got, 2*clients)
	}
}

func TestTheVisitorsAcceptEncodingReachesTheAppUnchanged(t *testing.T) {
	for _, sent := range []string{"", "br, zstd", "identity"} {
		headers := map[string]string{}
		if sent != "" {
			headers["Accept-Encoding"] = sent
		}
		if got := headersSeen(t, "198.51.100.4:5000", headers).Values("Accept-Encoding"); strings.Join(got, ", ") != sent {
			t.Errorf("a visitor sending Accept-Encoding %q: the App saw %q, want it unchanged", sent, got)
		}
	}
}

func TestAnAppsCompressedResponseReachesTheVisitorUnchanged(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(strings.Repeat("the app ", 100)))
	zw.Close()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(gz.Len()))
		w.Write(gz.Bytes())
	}))
	defer app.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))

	rec := httptest.NewRecorder() // a visitor sending no Accept-Encoding
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://app.example.test/", nil))
	if !bytes.Equal(rec.Body.Bytes(), gz.Bytes()) {
		t.Errorf("the visitor got %d bytes, want the App's %d gzip bytes", rec.Body.Len(), gz.Len())
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", got)
	}
	if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(gz.Len()) {
		t.Errorf("Content-Length = %q, want %d", got, gz.Len())
	}
}

func TestAStreamReachesTheVisitorAsTheAppFlushesIt(t *testing.T) {
	read := make(chan struct{})
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "first ")
		w.(http.Flusher).Flush()
		select {
		case <-read: // the visitor has the first part before the App sends the rest
		case <-time.After(5 * time.Second):
		}
		io.WriteString(w, "last")
	}))
	defer app.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	req, _ := http.NewRequest(http.MethodGet, front.URL+"/events", nil)
	req.Host = "app.example.test"
	resp, err := front.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, len("first "))
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "first " {
		t.Fatalf("first part = %q, %v, want %q before the App sends the rest", first, err, "first ")
	}
	close(read)
	if rest, err := io.ReadAll(resp.Body); err != nil || string(rest) != "last" {
		t.Errorf("rest = %q, %v, want %q", rest, err, "last")
	}
}

func TestAWebSocketPassesThroughBothWays(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		io.Copy(conn, rw) // echo
	}))
	defer app.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	conn, err := net.Dial("tcp", front.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, "GET /socket HTTP/1.1\r\nHost: app.example.test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade through the proxy = %v, %v, want 101", resp, err)
	}
	io.WriteString(conn, "ping")
	got := make([]byte, 4)
	if _, err := io.ReadFull(r, got); err != nil || string(got) != "ping" {
		t.Errorf("echo = %q, %v, want %q", got, err, "ping")
	}
}

func TestALongDownloadReachesTheVisitorWhole(t *testing.T) {
	body := make([]byte, 8<<20)
	rand.Read(body)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(body)
	}))
	defer app.Close()
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.SetRoute("app.example.test", "app1", strings.TrimPrefix(app.URL, "http://"))
	front := httptest.NewServer(p)
	defer front.Close()

	for range 2 { // the second reuses the copy buffers the first gave back
		req, _ := http.NewRequest(http.MethodGet, front.URL+"/big.iso", nil)
		req.Host = "app.example.test"
		resp, err := front.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("download = %d bytes, %v, want the App's %d bytes unchanged", len(got), err, len(body))
		}
	}
}
