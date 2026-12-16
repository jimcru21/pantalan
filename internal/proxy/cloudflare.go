package proxy

import (
	"net/http/httputil"
	"net/netip"
)

// cloudflare is Cloudflare's published IP ranges, from
// https://www.cloudflare.com/ips-v4 and https://www.cloudflare.com/ips-v6.
// shortcut: a fixed list in the binary, so a Release is needed if
// Cloudflare changes them; fetch them at runtime if that ever happens.
var cloudflare = func() []netip.Prefix {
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

// forwardCloudflareClient makes CF-Connecting-IP the client IP in
// X-Forwarded-For, but only on a request from Cloudflare: from anywhere
// else it and True-Client-IP could be forged, so the App never sees them.
// X-Real-IP is never set by Cloudflare or the proxy, so it is always
// dropped. Call it after SetXForwarded.
func forwardCloudflareClient(r *httputil.ProxyRequest) {
	r.Out.Header.Del("X-Real-IP")
	if !fromCloudflare(r.In.RemoteAddr) {
		r.Out.Header.Del("CF-Connecting-IP")
		r.Out.Header.Del("True-Client-IP")
		return
	}
	if client, err := netip.ParseAddr(r.In.Header.Get("CF-Connecting-IP")); err == nil {
		r.Out.Header.Set("X-Forwarded-For", client.String())
	}
}

func fromCloudflare(remoteAddr string) bool {
	source, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	for _, p := range cloudflare {
		if p.Contains(source.Addr().Unmap()) { // Unmap: IPv4 on a dual-stack listener
			return true
		}
	}
	return false
}
