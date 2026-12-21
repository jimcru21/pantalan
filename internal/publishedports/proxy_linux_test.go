package publishedports

import (
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestParseProxyArgs(t *testing.T) {
	const args = "/usr/bin/docker-proxy\x00-proto\x00tcp\x00-host-ip\x00::\x00-host-port\x0012300\x00-container-ip\x00172.17.0.2\x00-container-port\x0080\x00"
	for _, suffix := range []string{"", "-use-listen-fd\x00"} {
		b, err := parseProxyArgs(args + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if !b.Address.Is6() || !b.Address.IsUnspecified() || b.Port != 12300 || b.destination != netip.MustParseAddr("172.17.0.2") || b.ContainerPort != 80 || b.Protocol != "tcp" {
			t.Fatalf("wrong IPv6-to-IPv4 remapped tuple: %+v", b)
		}
	}
	for _, tc := range []struct{ name, args string }{
		{"duplicate flags", strings.Replace(args, "-container-port", "-host-port", 1)},
		{"Go flag accepts octal", strings.Replace(args, "\x0080\x00", "\x000100\x00", 1)},
		{"unverified namespace flag", args + "-netns\x00default\x00"},
		{"options after positional argument", strings.Replace(args, "-proto", "ignored", 1)},
		{"unsupported transport", strings.Replace(args, "tcp", "sctp", 1)},
		{"truncated argv", strings.TrimSuffix(args, "\x00")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseProxyArgs(tc.args); err == nil {
				t.Fatal("accepted unverifiable Docker proxy arguments")
			}
		})
	}
}

func TestProxySocketRequiresListener(t *testing.T) {
	for _, tc := range []struct {
		protocol string
		kind     int
	}{
		{"tcp", unix.SOCK_STREAM},
		{"udp", unix.SOCK_DGRAM},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			fd, err := unix.Socket(unix.AF_INET, tc.kind|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			loopback := [4]byte{127, 0, 0, 1}
			if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: loopback}); err != nil {
				t.Fatal(err)
			}
			local, listening, err := proxySocket(fd)
			if err != nil || listening != (tc.protocol == "udp") {
				t.Fatalf("wrong eligibility for bound socket: eligible=%v err=%v", listening, err)
			}
			if local.Address != netip.AddrFrom4(loopback) || local.Port == 0 || local.Protocol != tc.protocol {
				t.Fatalf("wrong local socket tuple: %+v", local)
			}
			if tc.protocol == "tcp" {
				err = unix.Listen(fd, 1)
			} else {
				err = unix.Connect(fd, &unix.SockaddrInet4{Addr: loopback, Port: local.Port})
			}
			if err != nil {
				t.Fatal(err)
			}
			after, listening, err := proxySocket(fd)
			if err != nil || listening != (tc.protocol == "tcp") || !after.sameHost(local) {
				t.Fatalf("wrong eligibility or tuple after listen/connect: %+v eligible=%v err=%v", after, listening, err)
			}
		})
	}
}
