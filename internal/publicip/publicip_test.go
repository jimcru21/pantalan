package publicip_test

import (
	"net"
	"testing"

	"github.com/pantalan/pantalan/internal/publicip"
)

func TestTheOverrideIsThePublicIP(t *testing.T) {
	if got := publicip.New(publicip.Deps{Override: "203.0.113.10"}).IP(); got != "203.0.113.10" {
		t.Errorf("IP() = %q, want the override 203.0.113.10", got)
	}
}

// addrs fakes the Node's interface addresses, each in CIDR form.
func addrs(cidrs ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				panic(err)
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
}

func TestTheFirstPublicInterfaceIPv4IsThePublicIP(t *testing.T) {
	r := publicip.New(publicip.Deps{InterfaceAddrs: addrs("203.0.113.10/24", "198.51.100.7/24")})
	if got := r.IP(); got != "203.0.113.10" {
		t.Errorf("IP() = %q, want the first public IPv4 203.0.113.10", got)
	}
}

func TestTheOverrideBeatsTheInterfaces(t *testing.T) {
	r := publicip.New(publicip.Deps{Override: "192.0.2.1", InterfaceAddrs: addrs("203.0.113.10/24")})
	if got := r.IP(); got != "192.0.2.1" {
		t.Errorf("IP() = %q, want the override 192.0.2.1", got)
	}
}

func TestAddressesJustOutsideTheSkippedRangesArePublic(t *testing.T) {
	for _, ip := range []string{"172.32.0.1", "172.15.255.254", "100.128.0.1", "100.63.255.254", "11.0.0.1", "192.169.0.1"} {
		if got := publicip.New(publicip.Deps{InterfaceAddrs: addrs(ip + "/24")}).IP(); got != ip {
			t.Errorf("IP() = %q, want %s", got, ip)
		}
	}
}

func TestNonPublicInterfaceAddressesAreSkipped(t *testing.T) {
	for _, skipped := range []string{
		"10.0.0.5/8",          // private
		"172.16.4.2/12",       // private
		"172.31.255.1/12",     // private, top of 172.16/12
		"192.168.1.20/24",     // private
		"100.64.0.1/10",       // CGNAT
		"100.127.255.254/10",  // CGNAT, top of 100.64/10
		"127.0.0.1/8",         // loopback
		"169.254.10.1/16",     // link-local
		"2001:db8::1/64",      // IPv6
		"2606:4700::1111/128", // IPv6, global
		"fe80::1/64",          // IPv6 link-local
	} {
		t.Run(skipped, func(t *testing.T) {
			if got := publicip.New(publicip.Deps{InterfaceAddrs: addrs(skipped)}).IP(); got != "" {
				t.Errorf("IP() = %q, want \"\" (unknown): %s doesn't count", got, skipped)
			}
			r := publicip.New(publicip.Deps{InterfaceAddrs: addrs(skipped, "203.0.113.10/24")})
			if got := r.IP(); got != "203.0.113.10" {
				t.Errorf("IP() = %q, want 203.0.113.10, the first public IPv4 after %s", got, skipped)
			}
		})
	}
}

func TestWithNoOverrideThePublicIPIsUnknown(t *testing.T) {
	if got := publicip.New(publicip.Deps{}).IP(); got != "" {
		t.Errorf("IP() = %q, want \"\" (unknown)", got)
	}
}
