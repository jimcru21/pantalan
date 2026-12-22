package proxy

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func proxyRequest(t *testing.T, p *Proxy, url, peer, cf string, want int) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, url, nil)
	r.RemoteAddr = peer
	r.Header.Set("CF-Connecting-IP", cf)
	r.Header.Set("X-Forwarded-For", "203.0.113.1")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s from %s (CF client %q): status = %d, want %d", url, peer, cf, w.Code, want)
	}
	if want == 429 && w.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", w.Header().Get("Retry-After"))
	}
}

// inProcessUpstream avoids real network waits in the virtual-time tests.
type inProcessUpstream struct {
	hits   atomic.Int32
	status int
}

func (u *inProcessUpstream) RoundTrip(*http.Request) (*http.Response, error) {
	u.hits.Add(1)
	status := u.status
	if status == 0 {
		status = http.StatusNoContent
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: http.NoBody}, nil
}

type logLines chan string

func (l logLines) Write(line []byte) (int, error) {
	l <- string(line)
	return len(line), nil
}

func TestPublicAppRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := make(logLines, 10)
		p := New(slog.New(slog.NewTextHandler(logs, nil)), func(host string) bool { return host == "secure.test" })
		upstream := &inProcessUpstream{}
		p.transport.RegisterProtocol("http", upstream)
		p.Dashboard = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		p.ServeDashboard("dash.test")
		policy := &domain.AppRateLimit{RequestsPerSecond: 2, Burst: 2}
		const addr = "127.0.0.1:8080"
		table := []service.NodeDomain{
			{Hostname: "shop.test", AppID: "shop", Upstream: addr, RateLimit: policy},
			{Hostname: "secure.test", AppID: "shop", Upstream: addr, RateLimit: policy},
			{Hostname: "old.test", AppID: "shop", RedirectTo: "secure.test"},
			{Hostname: "blog.test", AppID: "blog", Upstream: addr, RateLimit: policy},
		}
		p.SetAppRoutes(table)
		const peer = "192.0.2.1:1234"
		proxyRequest(t, p, "http://old.test/", peer, "", 308)
		proxyRequest(t, p, "http://secure.test/", peer, "", 308)
		proxyRequest(t, p, "http://unknown.test/", peer, "", 404)
		proxyRequest(t, p, "https://dash.test/", peer, "", 200)
		proxyRequest(t, p, "http://shop.test/", peer, "", 204)
		proxyRequest(t, p, "https://secure.test/", "[::ffff:192.0.2.1]:9999", "203.0.113.2", 204)
		// A new upstream and an added Domain still share the depleted budget.
		table[0].Upstream = "127.0.0.1:8081"
		p.SetAppRoutes(append(table, service.NodeDomain{Hostname: "new.test", AppID: "shop", Upstream: addr, RateLimit: policy}))
		proxyRequest(t, p, "http://new.test/private-path", peer, "203.0.113.3", 429)
		proxyRequest(t, p, "http://blog.test/", peer, "", 204)
		proxyRequest(t, p, "http://shop.test/", "192.0.2.2:1234", "", 204)
		time.Sleep(250 * time.Millisecond)
		proxyRequest(t, p, "http://shop.test/", peer, "", 429)
		time.Sleep(250 * time.Millisecond)
		proxyRequest(t, p, "http://shop.test/", peer, "", 204)
		if got := p.TakeTraffic(); got["shop"].Requests != 4 || got["blog"].Requests != 1 || upstream.hits.Load() != 5 {
			t.Fatalf("Traffic = %+v, upstream hits = %d; want 4 shop and 1 blog", got, upstream.hits.Load())
		}
		select {
		case got := <-logs:
			t.Fatalf("logged individual rejections: %s", got)
		default:
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(logs) != 1 {
			t.Fatalf("got %d rejection log entries, want one", len(logs))
		}
		got := <-logs
		if !strings.Contains(got, "app=shop rejected_requests=2") ||
			strings.Contains(got, "192.0.2") || strings.Contains(got, "private-path") {
			t.Fatalf("rejection log = %q; want one aggregate without client IPs or URLs", got)
		}
	})
}

func TestRateLimitUsesOnlyTrustedClientIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		p.transport.RegisterProtocol("http", &inProcessUpstream{})
		p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080",
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}}})
		const url = "http://app.test/"
		proxyRequest(t, p, url, "192.0.2.1:1", "192.0.2.2", 204)
		proxyRequest(t, p, url, "192.0.2.1:2", "192.0.2.3", 429)
		proxyRequest(t, p, url, "173.245.48.1:1", "192.0.2.1", 429)
		proxyRequest(t, p, url, "173.245.48.1:1", "192.0.2.2", 204)
		proxyRequest(t, p, url, "[2606:4700::1]:2", "::ffff:192.0.2.2", 429)
		proxyRequest(t, p, url, "173.245.48.1:3", "", 204)
		proxyRequest(t, p, url, "173.245.48.1:4", "not an IP", 429)
		proxyRequest(t, p, url, "173.245.48.1:5", "fe80::1%eth0", 429)
	})
}

func TestPublicAppBanThresholdAndScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		p.transport.RegisterProtocol("http", &inProcessUpstream{})
		policy := &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}
		table := []service.NodeDomain{
			{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080", RateLimit: policy, IPBanRevision: 1},
			{Hostname: "second.test", AppID: "app", Upstream: "127.0.0.1:8080", RateLimit: policy, IPBanRevision: 1},
			{Hostname: "other.test", AppID: "other", Upstream: "127.0.0.1:8080", RateLimit: policy},
			{Hostname: "old.test", AppID: "app", RedirectTo: "app.test"},
		}
		if _, err := p.SyncAppBans("app", domain.AppBanPolicy{Revision: 1}); err != nil {
			t.Fatal(err)
		}
		p.SetAppRoutes(table)
		const peer = "192.0.2.1:1234"
		retry := func(url, want string) {
			t.Helper()
			r := httptest.NewRequest(http.MethodGet, url, nil)
			r.RemoteAddr = peer
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if got := w.Header().Get("Retry-After"); w.Code != 429 || got != want {
				t.Fatalf("%s: status = %d, Retry-After = %q; want 429, %q", url, w.Code, got, want)
			}
		}
		proxyRequest(t, p, "http://app.test/", peer, "", 204)
		for range 29 {
			retry("http://app.test/", "1")
		}
		retry("http://second.test/", "600")
		time.Sleep(time.Minute)
		retry("http://app.test/", "540")
		proxyRequest(t, p, "http://other.test/", peer, "", 204)
		proxyRequest(t, p, "http://old.test/", peer, "", 308)
		time.Sleep(9 * time.Minute)
		proxyRequest(t, p, "http://second.test/", peer, "", 204)
	})
}

func TestAppIPBansRequireIndividualIdentityAndSurviveTrackerPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		p.transport.RegisterProtocol("http", &inProcessUpstream{})
		p.clientCap = 2
		policy := domain.AppBanPolicy{Revision: 1}
		if _, err := p.SyncAppBans("app", policy); err != nil {
			t.Fatal(err)
		}
		p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080",
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}, IPBanRevision: 1}})
		hit := func(peer, cf, retry string, status int) {
			t.Helper()
			r := httptest.NewRequest(http.MethodGet, "http://app.test/", nil)
			r.RemoteAddr = peer
			r.Header.Set("CF-Connecting-IP", cf)
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != status || w.Header().Get("Retry-After") != retry {
				t.Fatalf("from %s (CF client %q): got %d / %q, want %d / %q", peer, cf, w.Code, w.Header().Get("Retry-After"), status, retry)
			}
		}
		const cfPeer, client = "173.245.48.1:1234", "192.0.2.2"
		hit(cfPeer, "", "", 204)
		for range 30 {
			hit(cfPeer, "invalid", "1", 429)
		}
		hit(cfPeer, client, "", 204)
		for range 29 {
			hit(cfPeer, client, "1", 429)
		}
		hit(cfPeer, client, "600", 429)
		hit("192.0.2.3:1234", "", "", 204) // shared overflow
		for range 30 {
			hit("192.0.2.3:1234", "", "1", 429)
		}
		report, err := p.SyncAppBans("app", policy)
		if err != nil || !report.Degraded {
			t.Fatalf("tracking pressure wasn't reported: %+v, %v", report, err)
		}
		hit("[::ffff:192.0.2.2]:1234", "", "600", 429)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		p.clientCap = 1 // a live ban fills tracking, even after its rate budget ages out
		hit("192.0.2.3:1234", "", "", 204)
		for range 30 {
			hit("192.0.2.3:1234", "", "1", 429)
		}
		hit("192.0.2.2:9876", "", "300", 429)
	})
}

func TestAppIPBanWindowCountsOnlyLimiterRejections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		p.transport.RegisterProtocol("http", &inProcessUpstream{status: 429})
		if _, err := p.SyncAppBans("app", domain.AppBanPolicy{Revision: 1}); err != nil {
			t.Fatal(err)
		}
		p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080",
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}, IPBanRevision: 1}})
		hit := func(want string) {
			t.Helper()
			w := httptest.NewRecorder()
			p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://app.test/", nil))
			if w.Code != 429 || w.Header().Get("Retry-After") != want {
				t.Fatalf("got %d / %q, want 429 / %q", w.Code, w.Header().Get("Retry-After"), want)
			}
		}
		for range 31 {
			hit("") // App-generated 429, not a limiter rejection.
			time.Sleep(time.Second)
		}
		hit("")
		for range 29 {
			hit("1")
		}
		time.Sleep(61 * time.Second)
		hit("")
		hit("1")
		for range 28 {
			hit("1")
		}
		hit("600")
	})
}

func TestRateLimitSharesOverflowWithoutEvictingActiveClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		p.transport.RegisterProtocol("http", &inProcessUpstream{})
		p.clientCap = 2
		p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080",
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}}})
		hit := func(peer string, status int) { t.Helper(); proxyRequest(t, p, "http://app.test/", peer, "", status) }
		const active, idle, extra, other = "192.0.2.1:1", "192.0.2.2:1", "192.0.2.3:1", "192.0.2.4:1"
		hit(active, 204)
		hit(idle, 204)
		hit(extra, 204) // first overflow request
		hit(other, 429)
		hit(active, 429) // neither new address displaced its budget
		time.Sleep(5*time.Minute - time.Millisecond)
		hit(active, 204)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		hit(extra, 204) // takes the idle client's slot
		hit(other, 204) // the extra client didn't spend the overflow token
		hit(active, 429)
		hit(extra, 429)
		p.SetAppRoutes(nil)
		p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: "127.0.0.1:8080",
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}}})
		hit(active, 204) // after the App stopped serving, its old budget is gone
	})
}
