// Package proxy is the built-in reverse proxy that routes each app's domain to
// its live container. It serves the HTTP and the HTTPS listener alike;
// internal/letsencrypt supplies the HTTPS listener's Certificates.
package proxy

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
)

type Proxy struct {
	log    *slog.Logger
	https  func(host string) bool
	mu     sync.RWMutex
	routes map[string]route // by lowercased host
}

// route either proxies to upstream or, when redirect is set, answers a
// 308 to that host.
type route struct {
	upstream string
	proxy    *httputil.ReverseProxy
	redirect string
}

// New asks https, at each request, whether a lowercased host has a
// Certificate: plain HTTP on such a host is redirected to HTTPS.
func New(log *slog.Logger, https func(host string) bool) *Proxy {
	return &Proxy{log: log, https: https, routes: map[string]route{}}
}

// SetRoute sends requests for host to upstream (host:port). Replacing a route
// is atomic, so in-flight requests finish on the old upstream and new ones go
// to the new one.
func (p *Proxy) SetRoute(host, upstream string) {
	target := &url.URL{Scheme: "http", Host: upstream}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.SetXForwarded()
			r.Out.Host = r.In.Host // apps see their public domain, not 127.0.0.1
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.log.Warn("upstream error", "host", r.Host, "upstream", upstream, "err", err)
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[strings.ToLower(host)] = route{upstream: upstream, proxy: rp}
}

// SetRedirect answers requests for host with a 308 to the same path and
// query on target, over https when target has a Certificate and http
// otherwise, replacing any route host had.
func (p *Proxy) SetRedirect(host, target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[strings.ToLower(host)] = route{redirect: target}
}

// RemoveRoute removes host's route, whether it proxies or redirects.
func (p *Proxy) RemoveRoute(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.routes, strings.ToLower(host))
}

// RemoveRoutesTo removes every route to upstream, whatever its host.
// Redirects stay.
func (p *Proxy) RemoveRoutesTo(upstream string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for host, r := range p.routes {
		if r.redirect == "" && r.upstream == upstream {
			delete(p.routes, host)
		}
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
	p.mu.RUnlock()
	if !ok {
		http.Error(w, "no app is configured for this domain", http.StatusNotFound)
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
	rt.proxy.ServeHTTP(w, r)
}
