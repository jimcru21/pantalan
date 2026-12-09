// Package publicip finds the Node's Public IP: the IPv4 address the
// internet reaches it at.
package publicip

import (
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// How long a lookup's answer is kept before the next request looks again.
const (
	successLifetime = time.Hour
	failureLifetime = time.Minute
)

// Resolver answers what the Node's Public IP is right now, if known.
type Resolver struct {
	override       string
	interfaceAddrs func() ([]net.Addr, error)
	lookupURL      string
	client         *http.Client
	now            func() time.Time

	mu         sync.Mutex
	cached     string    // the last lookup's answer, "" after a failure
	expires    time.Time // when cached is stale; zero before the first lookup
	refreshing bool
}

// Deps are where a Resolver finds the Public IP.
type Deps struct {
	// Override is the Admin's PANTALAN_PUBLIC_IP, already checked to be
	// an IPv4; when set, the Resolver looks nothing up.
	Override string
	// InterfaceAddrs lists the Node's network interface addresses, as
	// net.InterfaceAddrs does.
	InterfaceAddrs func() ([]net.Addr, error)
	// LookupURL is the outside "what's my IP" service, asked when there
	// is no override and no public interface IPv4; its plain-text answer
	// must be an IPv4. "" means never ask.
	WhatsMyIPURL string
	// Client asks WhatsMyIPURL; nil means one with a 5 s timeout.
	Client *http.Client
	// Now is the clock lookups are cached by.
	Now func() time.Time
}

func New(deps Deps) *Resolver {
	if deps.Client == nil {
		deps.Client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Resolver{
		override:       deps.Override,
		interfaceAddrs: deps.InterfaceAddrs,
		lookupURL:      deps.WhatsMyIPURL,
		client:         deps.Client,
		now:            deps.Now,
	}
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// public reports whether ip is an IPv4 the internet could reach: global
// unicast (so not loopback or link-local), not private and not CGNAT.
func public(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4.IsGlobalUnicast() && !ip4.IsPrivate() && !cgnat.Contains(ip4)
}

// IP is the Public IP, or "" while it is unknown. It never blocks: with
// no override and no public interface IPv4, it returns the last lookup's
// answer and starts a background lookup when that answer is missing or
// stale.
func (r *Resolver) IP() string {
	if r.override != "" {
		return r.override
	}
	if ip := r.fromInterfaces(); ip != "" {
		return ip
	}
	if r.lookupURL == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.refreshing && !r.now().Before(r.expires) {
		r.refreshing = true
		go r.refreshCache()
	}
	return r.cached
}

func (r *Resolver) fromInterfaces() string {
	addrs, err := r.interfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && public(n.IP) {
			return n.IP.String()
		}
	}
	return ""
}

// refreshCache asks the outside service and caches its answer, or a
// failure.
func (r *Resolver) refreshCache() {
	ip := r.askWhatsMyIP()
	lifetime := successLifetime
	if ip == "" {
		lifetime = failureLifetime
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cached, r.expires, r.refreshing = ip, r.now().Add(lifetime), false
}

// askWhatsMyIP returns the outside service's answer if it is an IPv4,
// else "".
func (r *Resolver) askWhatsMyIP() string {
	resp, err := r.client.Get(r.lookupURL)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(body))
	if ip, err := netip.ParseAddr(s); err != nil || !ip.Is4() {
		return ""
	}
	return s
}
