// Package proxy is the built-in reverse proxy that routes each app's domain to
// its live container. It serves the HTTP and the HTTPS listener alike;
// internal/letsencrypt supplies the HTTPS listener's Certificates.
package proxy

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

type Proxy struct {
	// Dashboard is the Dashboard's handler, which the Dashboard Domain is
	// served over HTTPS. Set it before serving.
	Dashboard http.Handler

	log *slog.Logger
	// transport is every route's: replacing a route keeps its idle
	// connections to the App.
	transport *http.Transport
	// cloudflareRanges is one immutable snapshot for both IP families.
	cloudflareRanges atomic.Pointer[[]netip.Prefix]
	https            func(host string) bool
	mu               sync.RWMutex
	routes           map[string]route // by lowercased host
	limits           map[string]*appLimiter
	clientCap        int
	bans             map[string]*appBanTracker
	banDir           string
	rejectMu         sync.Mutex
	rejected         map[string]uint64 // pending log windows, independent of policy changes
	// traffic is each App's counts since the last TakeTraffic.
	trafficMu sync.Mutex
	traffic   map[string]*counter
	access    accessLogs
}

// route either proxies to upstream, counting the Traffic of app, or,
// when redirect is set, answers a 308 to that host, or, when dashboard is
// set, serves the Dashboard.
type route struct {
	app            string
	upstream       string
	proxy          *httputil.ReverseProxy
	redirect       string
	dashboard      bool
	cloudflareOnly bool
	limiter        *appLimiter
	bans           *appBanTracker
	banRev         domain.AppBanRevision
}

// New asks https, at each request, whether a lowercased host has a
// Certificate: plain HTTP on such a host is redirected to HTTPS.
func New(log *slog.Logger, https func(host string) bool) *Proxy {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 0 // no cap across Apps; each keeps up to MaxIdleConnsPerHost
	t.MaxIdleConnsPerHost = 256
	// Below the shortest keep-alive common app servers use (gunicorn's 2s),
	// so the proxy drops an idle connection before the App closes it.
	t.IdleConnTimeout = time.Second
	// Without it, a visitor sending no Accept-Encoding would get the
	// App's gzip unpacked by the proxy, losing its Content-Length.
	t.DisableCompression = true
	return &Proxy{log: log, transport: t, https: https, routes: map[string]route{},
		clientCap: 4096, traffic: map[string]*counter{}}
}

// SetAppRoutes replaces the public App routes as one snapshot. In-flight
// requests keep their old route; unchanged policies keep their budgets.
func (p *Proxy) SetAppRoutes(table []service.NodeDomain) {
	p.mu.Lock()
	defer p.mu.Unlock()
	routes := make(map[string]route, len(table))
	var limits map[string]*appLimiter
	for host, rt := range p.routes {
		if rt.dashboard {
			routes[host] = rt
		}
	}
	for _, d := range table {
		host := strings.ToLower(d.Hostname)
		cloudflareOnly := d.Authority == domain.AuthorityCloudflareOriginCA
		switch {
		case d.Upstream != "":
			rp := p.routes[host].proxy
			if rp == nil || p.routes[host].upstream != d.Upstream {
				rp = p.reverseProxy(d.Upstream)
			}
			var limit *appLimiter
			if policy := d.RateLimit; policy != nil && policy.RequestsPerSecond > 0 && policy.Burst > 0 {
				limit = limits[d.AppID]
				if limit == nil {
					limit = p.limits[d.AppID]
					if limit == nil || limit.policy != *policy || limit.revision != d.RateLimitRevision {
						limit = &appLimiter{policy: *policy, revision: d.RateLimitRevision}
					}
					if limits == nil {
						limits = make(map[string]*appLimiter)
					}
					limits[d.AppID] = limit
				}
			}
			var bans *appBanTracker
			if d.IPBanRevision.Enabled() {
				bans = p.appBans(d.AppID)
				bans.mu.Lock()
				prepared := bans.revision == d.IPBanRevision
				bans.mu.Unlock()
				if !prepared {
					continue
				}
			} else if tracker := p.bans[d.AppID]; tracker != nil {
				tracker.mu.Lock()
				tracker.setRevision(d.IPBanRevision)
				if tracker.dirty {
					if err := tracker.save(); err != nil {
						p.log.Error("clear App IP bans", "app", d.AppID, "err", err)
					}
				}
				tracker.retired = true
				tracker.mu.Unlock()
				delete(p.bans, d.AppID)
			}
			routes[host] = route{app: d.AppID, upstream: d.Upstream, proxy: rp, limiter: limit, bans: bans, banRev: d.IPBanRevision, cloudflareOnly: cloudflareOnly}
		case d.RedirectTo != "":
			routes[host] = route{redirect: d.RedirectTo, cloudflareOnly: cloudflareOnly}
		}
	}
	for app, old := range p.limits {
		if limits[app] != old {
			old.retire()
		}
	}
	for app, tracker := range p.bans {
		if limits[app] == nil {
			tracker.mu.Lock()
			tracker.retired = true
			tracker.mu.Unlock()
			delete(p.bans, app)
		}
	}
	p.routes, p.limits = routes, limits
}

func (p *Proxy) reverseProxy(upstream string) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: upstream}
	return &httputil.ReverseProxy{
		Transport:  p.transport,
		BufferPool: copyBuffers,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.SetXForwarded()
			forwardCloudflareClient(r)
			r.Out.Host = r.In.Host // apps see their public domain, not 127.0.0.1
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				// The visitor left before the App answered: not the App failing.
				w.WriteHeader(499) // nginx's "client closed request"; nobody receives it
				return
			}
			p.log.Warn("upstream error", "host", r.Host, "upstream", upstream, "err", err)
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
}

// ServeDashboard serves the Dashboard at host over HTTPS; plain HTTP
// there only ever gets a 308 to HTTPS, with a Certificate or without.
func (p *Proxy) ServeDashboard(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[strings.ToLower(host)] = route{dashboard: true}
}

// RemoveRoute stops serving the Dashboard at host.
func (p *Proxy) RemoveRoute(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if host = strings.ToLower(host); p.routes[host].dashboard {
		delete(p.routes, host)
	}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host // no port in the Host header
	}
	host = strings.ToLower(host)
	p.mu.RLock()
	rt, ok := p.routes[host]
	capture := p.access.apps[rt.app]
	p.mu.RUnlock()
	if !ok {
		http.Error(w, "no app is configured for this domain", http.StatusNotFound)
		return
	}
	var received time.Time
	if capture != nil {
		received = time.Now()
	}
	// A refresh must not change the peer's identity between admission,
	// rate limiting, and upstream forwarding.
	var peer netip.Addr
	var trusted bool
	if rt.cloudflareOnly || rt.proxy != nil {
		peer = connectionPeer(r.RemoteAddr)
		trusted = p.fromCloudflare(peer)
	}
	if rt.cloudflareOnly && !trusted {
		p.access.record(capture, r, host, received, http.StatusForbidden)
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if rt.dashboard {
		if p.Dashboard == nil { // an added App Node's proxy serves no Dashboard
			http.Error(w, "no app is configured for this domain", http.StatusNotFound)
			return
		}
		if r.TLS == nil { // never a Dashboard page over plain HTTP
			http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusPermanentRedirect)
			return
		}
		p.Dashboard.ServeHTTP(w, r)
		return
	}
	if rt.redirect != "" {
		// Straight to the target's scheme: one hop, even from plain HTTP
		// on a host with a Certificate.
		scheme := "http://"
		if p.https(strings.ToLower(rt.redirect)) {
			scheme = "https://"
		}
		http.Redirect(w, r, scheme+rt.redirect+r.URL.RequestURI(), http.StatusPermanentRedirect)
		return
	}
	if r.TLS == nil && p.https(host) {
		// No HSTS: a staging Certificate, or going back to none, would
		// lock browsers out.
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusPermanentRedirect)
		return
	}
	var client netip.Addr
	if trusted {
		client = cloudflareClient(r.Header)
	}
	if rt.limiter != nil {
		ip, attributable := peer, peer.IsValid() && !trusted
		if client.IsValid() {
			ip, attributable = client.Unmap(), true
		}
		if rt.bans != nil && attributable {
			if wait := rt.bans.remaining(ip, time.Now(), rt.banRev); wait > 0 {
				p.access.record(capture, r, host, received, http.StatusTooManyRequests)
				rejectPublicRequest(w, wait)
				return
			}
		}
		if allowed, tracked := rt.limiter.allow(ip, p.clientCap); !allowed {
			p.recordRejection(rt.app)
			wait := time.Second
			if rt.bans != nil && attributable {
				if banned := rt.bans.reject(ip, rt.banRev, tracked, p.clientCap); banned > 0 {
					wait = banned
				}
			}
			p.access.record(capture, r, host, received, http.StatusTooManyRequests)
			rejectPublicRequest(w, wait)
			return
		}
	}
	if trusted {
		r = r.WithContext(context.WithValue(r.Context(), trustedCloudflareClientKey{}, client))
	}
	start := time.Now()
	rec := &recorder{ResponseWriter: w, answered: func(status int) { p.count(rt.app, time.Since(start), status) }}
	if capture != nil {
		rec.recorded = func(status int) { p.access.record(capture, r, host, received, status) }
	}
	rt.proxy.ServeHTTP(rec, r)
	rec.answer(http.StatusOK) // nothing written: an empty 200
	rec.record(http.StatusOK)
}

// TakeTraffic returns the Traffic of each App with a route or a request
// since the last take, and starts counting again from zero.
func (p *Proxy) TakeTraffic() map[string]service.Traffic {
	out := map[string]service.Traffic{}
	p.mu.RLock()
	for _, rt := range p.routes {
		if rt.proxy != nil {
			out[rt.app] = service.Traffic{}
		}
	}
	p.mu.RUnlock()
	p.trafficMu.Lock()
	counted := p.traffic
	p.traffic = map[string]*counter{}
	p.trafficMu.Unlock()
	for app, c := range counted {
		out[app] = service.Traffic{Requests: c.requests, Errors: c.errors, P95: c.p95()}
	}
	return out
}

func (p *Proxy) count(app string, d time.Duration, status int) {
	p.trafficMu.Lock()
	defer p.trafficMu.Unlock()
	c := p.traffic[app]
	if c == nil {
		c = &counter{}
		p.traffic[app] = c
	}
	c.add(d, status)
}

// copyBuffers are every route's buffers for copying bodies.
var copyBuffers = &bufferPool{}

type bufferPool struct{ sync.Pool }

func (b *bufferPool) Get() []byte {
	if buf, ok := b.Pool.Get().(*[]byte); ok {
		return *buf
	}
	return make([]byte, 32*1024) // httputil.ReverseProxy's own size
}

func (b *bufferPool) Put(buf []byte) { b.Pool.Put(&buf) }

// recorder calls answered once, when the App starts answering: at its
// final status, its first byte of body, or a protocol switch's hijack.
// So a long download, stream or websocket counts only its wait.
type recorder struct {
	http.ResponseWriter
	answered func(status int)
	recorded func(status int)
	done     bool
}

func (r *recorder) answer(status int) {
	if !r.done {
		r.done = true
		r.answered(status)
	}
}

func (r *recorder) record(status int) {
	if r.recorded != nil {
		r.recorded(status)
		r.recorded = nil
	}
}

func (r *recorder) WriteHeader(status int) {
	if status >= 200 || status == http.StatusSwitchingProtocols { // 103 Early Hints come before the answer
		r.answer(status)
		r.record(status)
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.answer(http.StatusOK)
	r.record(http.StatusOK)
	return r.ResponseWriter.Write(b)
}

// Hijack is how httputil.ReverseProxy switches protocols.
func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.answer(http.StatusSwitchingProtocols)
	conn, rw, err := http.NewResponseController(r.ResponseWriter).Hijack()
	if err == nil {
		r.record(http.StatusSwitchingProtocols)
	}
	return conn, rw, err
}

// Unwrap lets http.ResponseController flush through to w.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
