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
type inProcessUpstream struct{ hits atomic.Int32 }

func (u *inProcessUpstream) RoundTrip(*http.Request) (*http.Response, error) {
	u.hits.Add(1)
	return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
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
