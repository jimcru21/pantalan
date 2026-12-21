package publishedports

import (
	"strings"
	"testing"
)

func TestAnchorDoesNotTrustMovedOrForeignRules(t *testing.T) {
	const docker = "-N DOCKER-USER\n-N PANTALAN-DOCKER\n-A FORWARD -j DOCKER-USER\n-A FORWARD -j DOCKER-FORWARD\n"
	const jump = "-A DOCKER-USER -m comment --comment pantalan-docker-v1 -j PANTALAN-DOCKER\n"
	const operator = "-A DOCKER-USER -s 192.0.2.0/24 -j DROP\n"
	const owned = "-A PANTALAN-DOCKER -m mark --mark 0x51000000/0xffffff00 -m conntrack --ctstate DNAT --ctdir ORIGINAL -m comment --comment pantalan-docker-v1 -j DROP\n" +
		"-A PANTALAN-DOCKER -m comment --comment pantalan-docker-v1 -j RETURN\n"
	for _, tc := range []struct {
		name      string
		listing   string
		reachable bool
		active    bool
		conflict  bool
	}{
		{name: "first and reachable", listing: docker + jump + operator + owned, reachable: true, active: true},
		{name: "moved behind operator", listing: docker + operator + jump + owned, reachable: true},
		{name: "duplicate", listing: docker + jump + jump + owned, reachable: true},
		{name: "operator jump to reserved chain", listing: docker + jump + owned + "-A INPUT -j PANTALAN-DOCKER\n", conflict: true},
		{name: "unmarked reserved chain", listing: docker, conflict: true},
		{name: "unreachable Docker anchor", listing: strings.Replace(docker, "-A FORWARD -j DOCKER-USER", "-A FORWARD -j ACCEPT\n-A FORWARD -j DOCKER-USER", 1) + jump + owned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, err := parseAnchor("iptables", tc.listing)
			if tc.conflict {
				if err == nil {
					t.Fatal("foreign ownership was not rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if state.reachable != tc.reachable || (state.reachable && state.ready()) != tc.active {
				t.Fatalf("got reachable=%v active=%v; want reachable=%v active=%v", state.reachable, state.reachable && state.ready(), tc.reachable, tc.active)
			}
		})
	}
}
