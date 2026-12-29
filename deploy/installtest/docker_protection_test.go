//go:build installtest

package installtest

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const configureDockerProbe = `set -e
ip netns add published-client
ip link add published-host type veth peer name client
ip link set client netns published-client
ip addr add 192.0.2.1/24 dev published-host
ip -6 addr add 2001:db8:513::1/64 dev published-host nodad
ip link set published-host up
ip -n published-client addr add 192.0.2.2/24 dev client
ip -n published-client -6 addr add 2001:db8:513::2/64 dev client nodad
ip -n published-client link set client up`

const startProtectedWeb = `docker run --pull=never -d --restart unless-stopped --name guarded-web --net published-dual --ip 172.30.10.8 --ip6 2001:db8:514::8 \
-p 18080:80 -p 192.0.2.1:18081:80 -p '[2001:db8:513::1]:18081:80' -p 127.0.0.1:18083:80 \
busybox:1.37 sh -c 'echo guarded >/index.html; exec httpd -f -h /' >/dev/null`

const startProtectedProxy = `docker run --pull=never -d --restart unless-stopped --name guarded-proxy --net published-v4 --ip 172.30.11.8 -p '[::]:18082:80' busybox:1.37 sh -c 'echo guarded >/index.html; exec httpd -f -h /' >/dev/null`

func TestDockerPublishedPortProtection(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, Bare)
		installAs(t, n, "alice")
		sh(t, n, configureDockerProbe)
		sh(t, n, `set -e
ufw disable
 docker pull busybox:1.37 >/dev/null
 docker network create --subnet 172.30.10.0/24 --ipv6 --subnet 2001:db8:514::/64 published-dual >/dev/null
 docker network create --subnet 172.30.11.0/24 published-v4 >/dev/null
`+startProtectedProxy+"\n"+startProtectedWeb)
		v4, v6 := "192.0.2.1", "[2001:db8:513::1]"
		paths := []string{v4 + ":18080", v6 + ":18080", v4 + ":18081", v6 + ":18081", v6 + ":18082"}
		probe := func(endpoint string, want bool) {
			t.Helper()
			until := time.Now().Add(15 * time.Second)
			for {
				r := n.Run(t, Cmd{Script: "ip netns exec published-client curl --noproxy '*' -fsS --max-time 1 http://" + endpoint})
				got := r.Code == 0 && r.Stdout == "guarded\n"
				if got == want {
					return
				}
				// A restarted binding can come back before its live approval is reconciled.
				if !want || time.Now().After(until) {
					t.Fatalf("remote access to %s = %v, want %v: %s\n%+v\n%s", endpoint, got, want, r.Output(),
						readFirewall(t, n).DockerProtection, n.Run(t, Cmd{Script: "nft list tables; nft list table inet pantalan_docker; ss -lntp"}).Output())
				}
				time.Sleep(250 * time.Millisecond)
			}
		}
		all := func(want bool) {
			for _, endpoint := range paths {
				probe(endpoint, want)
			}
		}
		change := func(req domain.DockerProtectionChange) {
			t.Helper()
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if code, answer := changeFirewall(t, n, "PUT", "/docker-protection", string(body)); code != 204 {
				t.Fatalf("Docker protection %s: %d %s", body, code, answer)
			}
		}
		wantState := func(want domain.DockerProtectionState) {
			t.Helper()
			until := time.Now().Add(20 * time.Second)
			for {
				p := readFirewall(t, n).DockerProtection
				if p != nil && p.State == want {
					return
				}
				if time.Now().After(until) {
					t.Fatalf("Docker protection = %+v, want %s\n%s", p, want, sh(t, n, "journalctl -u docker.service -u pantalan-docker-protection.service -n 25 --no-pager"))
				}
				time.Sleep(250 * time.Millisecond)
			}
		}
		on, off := true, false
		wantState(domain.DockerProtectionOff)
		all(true)
		if !reachable(n, 18080) {
			t.Fatal("the wildcard port was not reachable from the test host while protection was Off")
		}
		if newerTag != "" {
			prepareVerifiedUpgrade(t, n)
			if r := (installer{release: newerTag}).run(t, n); r.Code != 0 {
				t.Fatalf("Upgrade exited %d", r.Code)
			}
			wantState(domain.DockerProtectionOff)
			all(true)
		}

		// An incomplete first enable must restore the pre-existing policy.
		sh(t, n, "ip6tables -D FORWARD -j DOCKER-USER")
		change(domain.DockerProtectionChange{Enabled: &on})
		wantState(domain.DockerProtectionFailed)
		sh(t, n, "! nft list tables | grep pantalan_docker; ip6tables -I FORWARD 1 -j DOCKER-USER")
		all(true)

		// Incomplete rollback must not stop a retry from reinstalling recovery hooks.
		sh(t, n, "iptables -N PANTALAN-DOCKER")
		change(domain.DockerProtectionChange{Enabled: &on})
		wantState(domain.DockerProtectionFailed)
		sh(t, n, "iptables -S PANTALAN-DOCKER >/dev/null; iptables -X PANTALAN-DOCKER")
		change(domain.DockerProtectionChange{Enabled: &on})
		wantState(domain.DockerProtectionActive)
		sh(t, n, "systemctl is-active --quiet pantalan-docker-protection.timer")
		all(false)
		if reachable(n, 18080) {
			t.Fatal("the wildcard port was reachable from the test host while protection was Active")
		}
		sh(t, n, "curl --noproxy '*' -fsS http://127.0.0.1:18083/ | grep guarded")
		sh(t, n, "docker run --rm --pull=never --net published-dual busybox:1.37 wget -qO- http://172.30.10.8/ | grep guarded")
		sh(t, n, `systemd-run --quiet --unit published-egress ip netns exec published-client python3 -m http.server 18084 --bind 192.0.2.2
 docker run --rm --pull=never --net published-dual busybox:1.37 wget -qO- -T 2 http://192.0.2.2:18084/ >/dev/null`)
		assertSSHFromOutside(t, n, 22)
		if !reachable(n, 8443) {
			t.Fatal("the Dashboard's Required port stopped accepting remote connections")
		}

		allow := func(name, address string, port int) {
			t.Helper()
			binding := domain.PublishedPort{Address: address, Port: port, Protocol: "tcp", ContainerPort: 80}
			for _, c := range readFirewall(t, n).PublishedContainers {
				if c.Name == name && slices.Contains(c.Ports, binding) {
					change(domain.DockerProtectionChange{Exception: &domain.PublishedPortException{ContainerID: c.ID, Binding: binding}, Allow: &on})
					wantState(domain.DockerProtectionActive)
					return
				}
			}
			t.Fatalf("Docker did not report %s %v", name, binding)
		}
		allow("guarded-web", "192.0.2.1", 18081)
		allow("guarded-proxy", "::", 18082)
		probe(v4+":18081", true)
		probe(v6+":18081", false)
		probe(v6+":18082", true)

		sh(t, n, "docker restart guarded-web guarded-proxy >/dev/null; systemctl start pantalan-docker-protection.service")
		wantState(domain.DockerProtectionActive)
		probe(v4+":18081", true)
		probe(v6+":18082", true)

		// Once active, disturbing either anchor must not leave the old exceptions in effect.
		sh(t, n, "ip6tables -D FORWARD -j DOCKER-USER; systemctl start pantalan-docker-protection.service")
		wantState(domain.DockerProtectionFailed)
		all(false)
		sh(t, n, "ip6tables -I FORWARD 1 -j DOCKER-USER; systemctl start pantalan-docker-protection.service")
		wantState(domain.DockerProtectionActive)

		sh(t, n, "docker rm -f guarded-web >/dev/null; "+startProtectedWeb)
		probe(v4+":18081", false)
		sh(t, n, "ufw allow 18080/tcp; ufw --force enable; ufw reload")
		wantState(domain.DockerProtectionActive)
		probe(v4+":18080", false)
		assertSSHFromOutside(t, n, 22)
		sh(t, n, "ufw disable; systemctl restart docker")
		sh(t, n, `systemctl show -p ExecStartPre --value docker | grep -E 'firewall docker-prepare ;.*status=0'`)
		probe(v4+":18081", false)
		sh(t, n, "systemctl start pantalan-docker-protection.service")
		wantState(domain.DockerProtectionActive)
		probe(v4+":18081", false)
		// Docker's live-restore can keep the container but stop its proxy listener.
		// The saved exception must still apply when the same container publishes again.
		if sh(t, n, "ss -H -lnt 'sport = :18082'") != "" {
			probe(v6+":18082", true)
		}
		sh(t, n, "docker restart guarded-proxy >/dev/null; systemctl start pantalan-docker-protection.service")
		wantState(domain.DockerProtectionActive)
		probe(v6+":18082", true)

		if reboot, ok := n.(Rebooter); ok {
			// Restore the fixture's test addresses before Docker restores specific binds.
			sh(t, n, `cat >/usr/local/bin/published-client-fixture <<'SCRIPT'
#!/bin/sh
`+configureDockerProbe+`
SCRIPT
chmod +x /usr/local/bin/published-client-fixture
cat >/etc/systemd/system/published-client-fixture.service <<'UNIT'
[Unit]
Before=docker.service
[Service]
Type=oneshot
ExecStart=/usr/local/bin/published-client-fixture
[Install]
WantedBy=multi-user.target
UNIT
systemctl enable published-client-fixture.service`)
			reboot.Reboot(t)
			wantState(domain.DockerProtectionActive)
			probe(v4+":18081", false)
			probe(v6+":18082", true)
		}

		sh(t, n, "docker rm -f guarded-proxy >/dev/null; "+startProtectedProxy)
		probe(v6+":18082", false)

		change(domain.DockerProtectionChange{Enabled: &off})
		wantState(domain.DockerProtectionOff)
		all(true)
		sh(t, n, "! nft list tables | grep pantalan_docker; ! iptables -S | grep PANTALAN-DOCKER; ufw show added | grep '18080/tcp'")

		sh(t, n, `printf '{"firewall-backend":"nftables"}\n' >/etc/docker/daemon.json; systemctl restart docker`)
		change(domain.DockerProtectionChange{Enabled: &on})
		wantState(domain.DockerProtectionUnsupported)
		if p := readFirewall(t, n).DockerProtection; p.Reason != "Docker uses its native nftables backend" {
			t.Fatalf("native nftables: %+v", p)
		}
	})
}
