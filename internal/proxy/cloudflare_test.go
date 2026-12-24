package proxy

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestOriginCARequiresACloudflarePeerBeforeRouting(t *testing.T) {
	p := New(slog.New(slog.DiscardHandler), func(string) bool { return true })
	upstream := &inProcessUpstream{}
	p.transport.RegisterProtocol("http", upstream)
	table := []service.NodeDomain{
		{Hostname: "shop.test", AppID: "shop", Upstream: "127.0.0.1:8080", Authority: domain.AuthorityCloudflareOriginCA,
			RateLimit: &domain.AppRateLimit{RequestsPerSecond: 1, Burst: 1}},
		{Hostname: "old.test", RedirectTo: "shop.test", Authority: domain.AuthorityCloudflareOriginCA},
		{Hostname: "alias.test", RedirectTo: "shop.test", Authority: domain.AuthorityLetsEncrypt},
	}
	p.SetAppRoutes(table)
	for _, scheme := range []string{"http://", "https://"} {
		for _, host := range []string{"shop.test", "old.test"} {
			for _, peer := range []string{"192.0.2.1:1234", "104.16.0.1", "invalid"} {
				r := httptest.NewRequest(http.MethodGet, scheme+host+"/a?b=c", nil)
				r.RemoteAddr = peer
				r.Header.Set("CF-Connecting-IP", "104.16.0.1")
				r.Header.Set("X-Forwarded-For", "104.16.0.1")
				w := httptest.NewRecorder()
				p.ServeHTTP(w, r)
				if w.Code != http.StatusForbidden || w.Body.String() != "Forbidden\n" || w.Header().Get("Location") != "" {
					t.Errorf("%s%s from %s: got %d %q, want plain 403", scheme, host, peer, w.Code, w.Body)
				}
			}
		}
	}
	if got := p.TakeTraffic()["shop"]; got.Requests != 0 || upstream.hits.Load() != 0 {
		t.Fatalf("denied requests reached the App: Traffic %+v, upstream hits %d", got, upstream.hits.Load())
	}
	for _, peer := range []string{"104.16.0.1:1234", "[2606:4700::1]:1234"} {
		for _, url := range []string{"http://shop.test/", "http://old.test/", "https://old.test/", "https://shop.test/"} {
			r := httptest.NewRequest(http.MethodGet, url, nil)
			r.RemoteAddr = peer
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			want := http.StatusPermanentRedirect
			if url == "https://shop.test/" {
				want = http.StatusNoContent
			}
			if w.Code != want {
				t.Errorf("%s from %s with no client header: got %d, want %d", url, peer, w.Code, want)
			}
		}
	}
	proxyRequest(t, p, "http://alias.test/a?b=c", "192.0.2.1:1234", "", http.StatusPermanentRedirect)

	table[0].Authority = domain.AuthorityLetsEncrypt
	p.SetAppRoutes(table)
	proxyRequest(t, p, "https://shop.test/", "192.0.2.1:1234", "", http.StatusNoContent)
	table[0].Authority = domain.AuthorityCloudflareOriginCA
	p.SetAppRoutes(table)
	proxyRequest(t, p, "https://shop.test/", "192.0.2.1:1234", "", http.StatusForbidden)
}

func TestCloudflareRefreshChangesAdmissionAndForwardingTogether(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Header.Get("X-Forwarded-For"))
	}))
	defer backend.Close()
	var refreshInFlight func()
	p := New(slog.New(slog.DiscardHandler), func(string) bool {
		refreshInFlight()
		return false
	})
	p.SetAppRoutes([]service.NodeDomain{
		{Hostname: "shop.test", AppID: "shop", Upstream: backend.Listener.Addr().String(), Authority: domain.AuthorityCloudflareOriginCA},
		{Hostname: "open.test", AppID: "shop", Upstream: backend.Listener.Addr().String()},
	})
	const (
		oldV4 = "104.16.0.1:1234"
		oldV6 = "[2606:4700::1]:1234"
		newV4 = "192.0.2.1:1234"
		newV6 = "[2001:db8::1]:1234"
		v4    = "192.0.2.0/24\n"
		v6    = "2001:db8::/32\n"
	)
	check := func(t *testing.T, admitV4, admitV6, denyV4, denyV6 string) {
		t.Helper()
		for _, peer := range []string{admitV4, admitV6} {
			r := httptest.NewRequest(http.MethodGet, "https://shop.test/", nil)
			r.RemoteAddr = peer
			r.Header.Set("CF-Connecting-IP", "203.0.113.7")
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != http.StatusOK || w.Body.String() != "203.0.113.7" {
				t.Errorf("trusted peer %s got %d %q, want forwarded client identity", peer, w.Code, w.Body)
			}
		}
		for _, peer := range []string{denyV4, denyV6} {
			r := httptest.NewRequest(http.MethodGet, "https://shop.test/", nil)
			r.RemoteAddr = peer
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Errorf("untrusted peer %s got %d, want 403", peer, w.Code)
			}
		}
	}
	refresh := func(t *testing.T, body4 string, serveV6 http.HandlerFunc) {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/ips-v4":
				fmt.Fprint(w, body4)
			case "/ips-v6":
				serveV6(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		p.refreshCloudflareRanges(t.Context(), server.Client(), server.URL)
	}

	check(t, oldV4, oldV6, newV4, newV6)
	refreshInFlight = func() {
		refresh(t, v4, func(w http.ResponseWriter, _ *http.Request) {
			check(t, oldV4, oldV6, newV4, newV6) // while only the IPv4 result is available
			fmt.Fprint(w, v6)
		})
	}
	request := func(url string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, url, nil)
		r.RemoteAddr = oldV4
		r.Header.Set("CF-Connecting-IP", "203.0.113.7")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	if w := request("http://shop.test/"); w.Code != http.StatusOK || w.Body.String() != "203.0.113.7" {
		t.Errorf("peer removed during request got %d %q, want the admitted client's IP", w.Code, w.Body)
	}
	check(t, newV4, newV6, oldV4, oldV6)
	w := request("https://open.test/")
	if w.Code != http.StatusOK || w.Body.String() != "104.16.0.1" {
		t.Errorf("removed peer on unrestricted route got %d %q, want its immediate IP", w.Code, w.Body)
	}

	for _, test := range []struct {
		name, body, length string
		status             int
	}{
		{name: "failed", status: http.StatusServiceUnavailable},
		{name: "partial response", status: http.StatusPartialContent, body: "2606:4700::/32\n"},
		{name: "truncated body", body: "2606:4700::/32\n", length: "100"},
		{name: "empty", body: "\n"},
		{name: "invalid line", body: "2606:4700::/32\ninvalid\n"},
		{name: "wrong family", body: "104.16.0.0/13\n"},
		{name: "catch-all", body: "::/0\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			refresh(t, "104.16.0.0/13\n", func(w http.ResponseWriter, _ *http.Request) {
				if test.length != "" {
					w.Header().Set("Content-Length", test.length)
				}
				if test.status != 0 {
					w.WriteHeader(test.status)
				}
				fmt.Fprint(w, test.body)
			})
			check(t, newV4, newV6, oldV4, oldV6)
		})
	}
}
