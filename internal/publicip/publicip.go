// Package publicip finds the Node's Public IP: the IPv4 address the
// internet reaches it at.
package publicip

import "net"

// Resolver answers what the Node's Public IP is right now, if known.
type Resolver struct {
	override       string
	interfaceAddrs func() ([]net.Addr, error)
}

// Deps are where a Resolver finds the Public IP.
type Deps struct {
	// Override is the Admin's PANTALAN_PUBLIC_IP, already checked to be
	// an IPv4; when set, the Resolver looks nothing up.
	Override string
	// InterfaceAddrs lists the Node's network interface addresses, as
	// net.InterfaceAddrs does; nil means the Node has none.
	InterfaceAddrs func() ([]net.Addr, error)
}

func New(deps Deps) *Resolver {
	return &Resolver{override: deps.Override, interfaceAddrs: deps.InterfaceAddrs}
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// public reports whether ip is an IPv4 the internet could reach: global
// unicast (so not loopback or link-local), not private and not CGNAT.
func public(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4.IsGlobalUnicast() && !ip4.IsPrivate() && !cgnat.Contains(ip4)
}

// IP is the Public IP, or "" while it is unknown. It never blocks.
func (r *Resolver) IP() string {
	if r.override != "" {
		return r.override
	}
	if r.interfaceAddrs == nil {
		return ""
	}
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
