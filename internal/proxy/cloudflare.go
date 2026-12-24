package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"time"
)

// bundledCloudflareRanges are used until both published lists are fetched.
var bundledCloudflareRanges = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
		"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
		"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
		"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
		"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
		"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// RunCloudflareRefresh refreshes Cloudflare's IPv4 and IPv6 ranges at startup
// and daily until ctx is canceled. Failed refreshes leave the active set intact.
func (p *Proxy) RunCloudflareRefresh(ctx context.Context) {
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		p.refreshCloudflareRanges(ctx, client, "https://www.cloudflare.com")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *Proxy) refreshCloudflareRanges(ctx context.Context, client *http.Client, baseURL string) {
	v4 := fetchCloudflareRanges(ctx, client, baseURL+"/ips-v4", true)
	if len(v4) == 0 {
		return
	}
	v6 := fetchCloudflareRanges(ctx, client, baseURL+"/ips-v6", false)
	if len(v6) != 0 && ctx.Err() == nil {
		ranges := append(v4, v6...)
		p.cloudflareRanges.Store(&ranges)
	}
}

// fetchCloudflareRanges returns nil unless the whole response is a valid list.
func fetchCloudflareRanges(ctx context.Context, client *http.Client, url string, ipv4 bool) []netip.Prefix {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	const maxBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil
	}
	var ranges []netip.Prefix
	for line := range strings.SplitSeq(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(line)
		if err != nil || prefix.Addr().Is4() != ipv4 || prefix.Addr().Is4In6() ||
			prefix.Bits() == 0 || prefix != prefix.Masked() {
			return nil
		}
		ranges = append(ranges, prefix)
	}
	return ranges
}

// forwardCloudflareClient makes CF-Connecting-IP the client IP in
// X-Forwarded-For, but only on a request from Cloudflare: from anywhere
// else it and True-Client-IP could be forged, so the App never sees them.
// X-Real-IP is never set by Cloudflare or the proxy, so it is always
// dropped. Call it after SetXForwarded.
func (p *Proxy) forwardCloudflareClient(r *httputil.ProxyRequest) {
	r.Out.Header.Del("X-Real-IP")
	_, client, trusted := p.cloudflareIdentity(r.In)
	if !trusted {
		r.Out.Header.Del("CF-Connecting-IP")
		r.Out.Header.Del("True-Client-IP")
		return
	}
	if client.IsValid() {
		r.Out.Header.Set("X-Forwarded-For", client.String())
	}
}

// clientIP also says whether the rate limit identity can accrue IP bans.
func (p *Proxy) clientIP(r *http.Request) (netip.Addr, bool) {
	peer, client, trusted := p.cloudflareIdentity(r)
	if client.IsValid() {
		return client.Unmap(), true
	}
	return peer, peer.IsValid() && !trusted
}

func connectionPeer(remoteAddr string) netip.Addr {
	source, _ := netip.ParseAddrPort(remoteAddr)
	return source.Addr().Unmap().WithZone("")
}

func (p *Proxy) cloudflareIdentity(r *http.Request) (peer, client netip.Addr, trusted bool) {
	peer = connectionPeer(r.RemoteAddr)
	if p.fromCloudflare(peer) {
		return peer, cloudflareClient(r.Header), true
	}
	return peer, netip.Addr{}, false
}

func cloudflareClient(h http.Header) netip.Addr {
	if values := h.Values("CF-Connecting-IP"); len(values) == 1 {
		if ip, err := netip.ParseAddr(values[0]); err == nil && ip.Zone() == "" {
			return ip
		}
	}
	return netip.Addr{}
}

func (p *Proxy) fromCloudflare(peer netip.Addr) bool {
	ranges := bundledCloudflareRanges
	if refreshed := p.cloudflareRanges.Load(); refreshed != nil {
		ranges = *refreshed
	}
	for _, prefix := range ranges {
		if prefix.Contains(peer) {
			return true
		}
	}
	return false
}
