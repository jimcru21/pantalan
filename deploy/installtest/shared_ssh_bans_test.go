//go:build installtest

package installtest

import (
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
)

func TestVMSharedSSHBanEnforcement(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		origin := substrate.Boot(t, d, DockerOK)
		installed := installer{}.run(t, origin, "--admin-user", "alice", "--no-firewall")
		if installed.Code != 0 {
			t.Fatalf("install exited %d", installed.Code)
		}
		admin := parseSummary(t, installed.Output())
		token := adminTokenLine.FindStringSubmatch(sh(t, origin, "cat /etc/pantalan/pantalan.env"))
		if token == nil {
			t.Fatal("the App Node has no Admin Token")
		}
		a := appNode{Node: origin, token: token[1], adminPassword: admin.AdminPassword}
		b := substrate.Boot(t, d, Bare)
		source := substrate.Boot(t, d, Bare)
		trustPantalan(t, b, "root", a.publicKey(t), false)
		if log, done := a.addBuildNode(t, b, "root"); done != "ready" {
			t.Fatalf("added Node ended %q: %s", done, log)
		}
		id := a.addedNodes(t)[0]["id"].(string)
		sh(t, a, fmt.Sprintf(`umask 077; curl -ksSf -c /tmp/ban-session -H 'Content-Type: application/json' --data '{"username":"alice","password":"%s"}' https://127.0.0.1:8443/api/v1/sessions`, a.adminPassword))
		session := func(method, path string) string {
			return sh(t, a, "curl --max-time 145 -ksSf -b /tmp/ban-session -X "+method+" https://127.0.0.1:8443"+path)
		}
		sshSettings := func(node string) string { return "/api/v1/nodes/" + node + "/ssh/protection" }
		setIPv6 := func(n Node, ip string) {
			sh(t, n, `iface=$(ip -4 route show default | awk '{print $5; exit}')
				sysctl -qw "net.ipv6.conf.$iface.disable_ipv6=0"
				ip -6 addr add `+ip+`/64 dev "$iface" nodad`)
		}
		const a6, b6, source6 = "fd00:556::1", "fd00:556::2", "fd00:556::3"
		setIPv6(a, a6)
		setIPv6(b, b6)
		setIPv6(source, source6)
		for _, n := range []Node{a, b} {
			if _, vm := substrate.(*vms); vm {
				sh(t, n, "usermod -p '*' "+vmUser)
			}
			sh(t, n, `useradd -m -s /bin/sh pantalan-ban-fixture
				echo 'pantalan-ban-fixture:fixture-password-not-used-by-test' | chpasswd
				printf 'PasswordAuthentication yes\nUsePAM no\nLogLevel INFO\nPort 22\nPort 2222\n' >/etc/ssh/sshd_config.d/00-pantalan-ban-fixture.conf
				if sshd -T | grep -q '^persourcepenalties '; then
					printf 'PerSourcePenalties no\n' >>/etc/ssh/sshd_config.d/00-pantalan-ban-fixture.conf
				fi
				if systemctl is-active --quiet ssh.socket; then systemctl disable --now ssh.socket; fi
				systemctl restart ssh.service`)
		}
		sh(t, source, `printf '#!/bin/sh\necho intentionally-wrong-test-password\n' >/tmp/ban-askpass; chmod 700 /tmp/ban-askpass`)
		checkProtection(t, a, session("POST", sshSettings("node")+"/enable"), domain.SSHProtectionOn)
		checkProtection(t, b, session("POST", sshSettings(id)+"/enable"), domain.SSHProtectionOn)
		sh(t, b, `mkdir /tmp/ban-fixture-http
			printf 'unaffected\n' >/tmp/ban-fixture-http/index.html
			systemd-run --quiet --unit=pantalan-ssh-ban-fixture-http /usr/bin/python3 -m http.server --bind :: --directory /tmp/ban-fixture-http 9088`)
		sh(t, a, "DEBIAN_FRONTEND=noninteractive apt-get -qq install -y --no-install-recommends ufw && ufw allow 57433/tcp >/dev/null")
		before := sh(t, a, "ufw status && ufw show added")
		banner := func(addr string, want bool) {
			t.Helper()
			// Use the Bash TCP redirection itself, not an API status, as the proof.
			until := time.Now().Add(12 * time.Second)
			for {
				r := source.Run(t, Cmd{Script: "timeout 1 bash -c 'head -1 </dev/tcp/" + addr + "/2222'"})
				if (want && r.Code == 0 && strings.HasPrefix(r.Stdout, "SSH-2.0-")) || (!want && r.Code == 124) {
					return
				}
				if time.Now().After(until) {
					t.Fatalf("SSH %s reachable=%v: %d %s\norigin:\n%s\nreplica:\n%s", addr, want, r.Code, r.Output(), protectionDiagnostics(t, a), protectionDiagnostics(t, b))
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		failOnce := func(addr string) {
			t.Helper()
			r := source.Run(t, Cmd{Script: `SSH_ASKPASS=/tmp/ban-askpass SSH_ASKPASS_REQUIRE=force ssh -F /dev/null \
				-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=3 \
				-o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 \
				-p 2222 pantalan-ban-fixture@` + addr + ` true`})
			if r.Code != 255 || !strings.Contains(r.Output(), "Permission denied") {
				t.Fatalf("expected one rejected fixture login: %d %s", r.Code, r.Output())
			}
		}
		// Test kernel expiry without waiting ten minutes or letting a link
		// overwrite this short remaining lifetime with an empty fleet snapshot.
		sh(t, b, "systemctl stop pantalan-agent.service")
		expiry := time.Now().Add(7 * time.Second)
		policy, err := json.Marshal(domain.SSHBanPolicy{Active: map[string]time.Time{source.Addr(): expiry, source6: expiry}})
		if err != nil {
			t.Fatal(err)
		}
		if r := b.Run(t, Cmd{Script: `/usr/local/bin/pantalan ssh-protection`, Stdin: "sync-bans\n" + string(policy)}); r.Code != 0 {
			t.Fatalf("enforce short remaining lifetime: %d %s", r.Code, r.Output())
		}
		banner(b.Addr(), false)
		banner(b6, false)
		banner(b.Addr(), true)
		banner(b6, true)
		sh(t, b, "systemctl start pantalan-agent.service")

		// Start the previous release's action, then create a ban before the
		// controller migrates the action on the live jail.
		sh(t, a, `systemctl stop pantalan.service pantalan-ssh-protection.socket 'pantalan-ssh-protection@*.service'
			f=/etc/pantalan-ssh-protection/action.d/pantalan-nft.conf
			sed -i -E '/^actionstart =/s/; add rule inet pantalan_ssh input .*/; add rule inet pantalan_ssh input tcp dport { 22, 2222 } ip saddr @v4 drop; add rule inet pantalan_ssh input tcp dport { 22, 2222 } ip6 saddr @v6 drop\x27/; /^actionban =/s/ \&\& .*//' "$f"
			systemctl restart pantalan-fail2ban.service
			timeout 10 sh -c 'until nft list chain inet pantalan_ssh input >/dev/null 2>&1; do sleep .2; done'`)
		for range 5 {
			failOnce(a.Addr())
		}
		banner(a.Addr(), false)
		sh(t, a, `systemctl start pantalan-ssh-protection.socket pantalan.service
			timeout 20 sh -c 'until grep -Fq "<time>" /etc/pantalan-ssh-protection/action.d/pantalan-nft.conf; do sleep .2; done'`)
		var upgraded httpapi.BanList
		mustJSON(t, apiGet(t, a, "/api/v1/bans"), &upgraded)
		if len(upgraded.Shared) != 0 || !slices.ContainsFunc(upgraded.Nodes, func(n httpapi.NodeBans) bool {
			return n.NodeID == "node" && len(n.Bans) == 1 && n.Bans[0].IP == source.Addr() && n.Bans[0].LocalOnly
		}) {
			t.Fatalf("pre-Upgrade ban should stay local: %+v", upgraded)
		}
		banner(b.Addr(), true)
		session("POST", sshSettings("node")+"/unban/"+source.Addr())
		banner(a.Addr(), true)

		for _, tc := range []struct{ ip, origin, replica string }{{source.Addr(), a.Addr(), b.Addr()}, {source6, a6, b6}} {
			banner(tc.origin, true)
			banner(tc.replica, true)
			for range 4 {
				failOnce(tc.origin)
			}
			banner(tc.origin, true)
			banner(tc.replica, true)
			failOnce(tc.origin)
			banner(tc.origin, false)
			banner(tc.replica, false)
			sh(t, source, "curl --noproxy '*' -gksSf --max-time 3 https://"+net.JoinHostPort(tc.origin, "8443")+"/healthz >/dev/null")
			if got := sh(t, source, "curl --noproxy '*' -gfsS --max-time 3 http://"+net.JoinHostPort(tc.replica, "9088")); got != "unaffected" {
				t.Fatalf("HTTP fixture returned %q", got)
			}
			until := time.Now().Add(8 * time.Second)
			for {
				var fleet struct{ Shared []domain.SharedSSHBan }
				mustJSON(t, apiGet(t, a, "/api/v1/bans"), &fleet)
				if len(fleet.Shared) == 1 && fleet.Shared[0].IP == tc.ip && fleet.Shared[0].Nodes[id] == domain.BanConfirmed &&
					len(fleet.Shared[0].Origins) == 1 && !fleet.Shared[0].Origins["node"].StartedAt.IsZero() {
					break
				}
				if time.Now().After(until) {
					t.Fatalf("expected a single origin and confirmed replica, got %+v", fleet.Shared)
				}
			}
			if tc.ip == source.Addr() {
				// Fail2Ban drops the ticket even when its nft action fails.
				sh(t, a, `/usr/bin/fail2ban-client -c /etc/pantalan-ssh-protection -s /run/pantalan-fail2ban/fail2ban.sock set pantalan-sshd action pantalan-nft actionunban /usr/bin/false`)
			}
			session("DELETE", "/api/v1/nodes/"+id+"/bans/ssh/"+tc.ip)
			banner(tc.replica, true)
			banner(tc.origin, true)
			if tc.ip == source.Addr() {
				sh(t, a, `/usr/bin/fail2ban-client -c /etc/pantalan-ssh-protection -s /run/pantalan-fail2ban/fail2ban.sock set pantalan-sshd action pantalan-nft actionunban "/usr/sbin/nft 'delete element inet pantalan_ssh <set> { <ip> }'"`)
			}
		}
		if after := sh(t, a, "ufw status && ufw show added"); before != after {
			t.Fatalf("SSH bans changed the Firewall: before %q, after %q", before, after)
		}
	})
}
