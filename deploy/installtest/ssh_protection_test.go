//go:build installtest

package installtest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const protectionAPI = "/api/v1/nodes/node/ssh/protection"
const ownFail2Ban = "fail2ban-client -s /run/pantalan-fail2ban/fail2ban.sock "

func TestVMSSHProtectionOnDisposableNodes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		variant := DockerOK
		if _, vm := substrate.(*vms); vm {
			variant = Bare
		}
		n := substrate.Boot(t, d, variant)
		peer := substrate.Boot(t, d, Bare)
		installed := installer{}.run(t, n, "--admin-user", "alice", "--no-firewall")
		if installed.Code != 0 {
			t.Fatalf("install exited %d", installed.Code)
		}
		admin := parseSummary(t, installed.Output())
		sh(t, n, fmt.Sprintf(`umask 077
			curl -ksSf -c /tmp/protection-session -H 'Content-Type: application/json' --data '{"username":"%s","password":"%s"}' https://127.0.0.1:8443/api/v1/sessions`, admin.Admin, admin.AdminPassword))
		read := func(want domain.SSHProtectionState) domain.SSHProtection {
			t.Helper()
			return checkProtection(t, n, apiGet(t, n, protectionAPI), want)
		}
		change := func(action string, want domain.SSHProtectionState) domain.SSHProtection {
			t.Helper()
			out := sh(t, n, "curl --max-time 145 -ksSf -b /tmp/protection-session -X POST https://127.0.0.1:8443"+protectionAPI+"/"+action)
			return checkProtection(t, n, out, want)
		}
		liftShared := func(ip string, state domain.SSHProtectionState) {
			t.Helper()
			deadline := time.Now().Add(12 * time.Second)
			for {
				r := n.Run(t, Cmd{Script: "curl --max-time 5 -ksS -b /tmp/protection-session -o /dev/null -w '%{http_code}' -X DELETE https://127.0.0.1:8443/api/v1/bans/ssh/" + ip})
				if strings.TrimSpace(r.Stdout) == "204" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("lift %s: %s\n%s", ip, r.Output(), protectionDiagnostics(t, n))
				}
				time.Sleep(100 * time.Millisecond)
			}
			for {
				got := read(state)
				if got.ActiveBans != nil && !slices.Contains(got.ActiveBans, ip) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("lift did not remove %s: %+v\n%s", ip, got, protectionDiagnostics(t, n))
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		sh(t, n, "DEBIAN_FRONTEND=noninteractive apt-get -qq install -y --no-install-recommends ufw && ufw allow 57433/tcp >/dev/null")
		firewall := sh(t, n, "ufw status && ufw show added")
		read(domain.SSHProtectionOff)
		sh(t, n, "! command -v fail2ban-client")

		if _, vm := substrate.(*vms); vm {
			// Without PAM, sshd rejects a locked account even with a valid key.
			sh(t, n, "usermod -p '*' "+vmUser)
		}
		// Use a normal distro socket with a custom port, keeping key-only harness access on 22.
		sh(t, n, `install -d /etc/systemd/system/ssh.socket.d /etc/ssh/sshd_config.d
			useradd -m -s /bin/sh pantalan-protection-test
			echo 'pantalan-protection-test:fixture-password-not-used-by-test' | chpasswd
			printf '[Socket]\nListenStream=\nListenStream=0.0.0.0:22\nListenStream=[::]:22\nListenStream=0.0.0.0:2222\nListenStream=[::]:2222\nBindIPv6Only=ipv6-only\n' >/etc/systemd/system/ssh.socket.d/zz-protection-test.conf
			printf 'PasswordAuthentication yes\nUsePAM no\nLogLevel INFO\n' >/etc/ssh/sshd_config.d/00-protection-test.conf
			if sshd -T | grep -q '^persourcepenalties '; then
				printf 'PerSourcePenalties no\n' >>/etc/ssh/sshd_config.d/00-protection-test.conf
			fi
			systemctl daemon-reload && systemctl stop ssh.service ssh.socket && systemctl start ssh.socket`)
		if got := change("enable", domain.SSHProtectionOn); !slices.Equal(got.Ports, []int{22, 2222}) {
			t.Fatalf("protected ports = %v, want the two actual socket listeners", got.Ports)
		}
		read(domain.SSHProtectionOn)
		for property, want := range map[string]string{"bantime": "600", "findtime": "600", "maxretry": "5"} {
			if got := sh(t, n, ownFail2Ban+"get pantalan-sshd "+property); got != want {
				t.Fatalf("live %s = %s, want %s", property, got, want)
			}
		}

		// A second fixture Node supplies exactly five controlled failures, so neither the
		// existing management connection nor localhost is used to measure actual rejection.
		sh(t, peer, `printf '#!/bin/sh\necho intentionally-wrong-test-password\n' >/tmp/protection-askpass
			chmod 700 /tmp/protection-askpass`)
		failOnce := func() {
			t.Helper()
			r := peer.Run(t, Cmd{Script: `SSH_ASKPASS=/tmp/protection-askpass SSH_ASKPASS_REQUIRE=force ssh -F /dev/null \
				-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=3 \
				-o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 \
				-p 2222 pantalan-protection-test@` + n.Addr() + ` true`})
			if r.Code != 255 || !strings.Contains(r.Output(), "Permission denied") {
				t.Fatalf("expected one rejected test login: %d %s\n%s", r.Code, r.Output(), protectionDiagnostics(t, n))
			}
		}
		banner := func(want bool) {
			t.Helper()
			until := time.Now().Add(12 * time.Second)
			for {
				r := peer.Run(t, Cmd{Script: `timeout 1 bash -c 'head -1 </dev/tcp/` + n.Addr() + `/2222'`})
				if (r.Code == 0 && strings.HasPrefix(r.Stdout, "SSH-2.0-")) == want {
					return
				}
				if time.Now().After(until) {
					t.Fatalf("SSH banner reachable = %t, want %t; last result: %s\n%s", !want, want, r.Output(), protectionDiagnostics(t, n))
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		for range 4 {
			failOnce()
		}
		banner(true)
		func() {
			// Make journald receive the fifth failure after the SSH monitor has exited.
			// It can no longer look up that process's unit or command name.
			sh(t, n, `systemctl kill --signal=STOP systemd-journald.service`)
			defer sh(t, n, `systemctl kill --signal=CONT systemd-journald.service`)
			failOnce()
			sh(t, n, `timeout 5 sh -c 'while ps -C sshd,sshd-session -o args= | grep -Fq "pantalan-protection-test [priv]"; do sleep .1; done'`)
		}()
		banner(false)
		ip := peer.Addr()
		if got := read(domain.SSHProtectionOn); !slices.Equal(got.ActiveBans, []string{ip}) {
			t.Fatalf("active bans = %v, want [%s]", got.ActiveBans, ip)
		}
		unban := "unban/" + ip
		// Existing bans still enforce on the old ports after a new listener appears.
		sh(t, n, `printf 'ListenStream=0.0.0.0:2223\n' >>/etc/systemd/system/ssh.socket.d/zz-protection-test.conf
			systemctl daemon-reload && systemctl stop ssh.service ssh.socket && systemctl start ssh.socket`)
		if got := read(domain.SSHProtectionUnverified); !strings.Contains(got.Problem, "ports") || !slices.Equal(got.ActiveBans, []string{ip}) {
			t.Fatalf("listener drift should not hide existing bans: %+v", got)
		}
		banner(false)
		liftShared(ip, domain.SSHProtectionUnverified)
		banner(true)
		read(domain.SSHProtectionUnverified)
		sh(t, n, `sed -i '/:2223$/d' /etc/systemd/system/ssh.socket.d/zz-protection-test.conf
			systemctl daemon-reload && systemctl stop ssh.service ssh.socket && systemctl start ssh.socket`)
		read(domain.SSHProtectionOn)

		const ipv6 = "2001:db8::9"
		const ipv6Banner = `timeout 1 bash -c 'head -1 </dev/tcp/` + ipv6 + `/2222'`
		sh(t, n, "ip -6 addr add "+ipv6+"/128 dev lo nodad")
		if got := sh(t, n, ipv6Banner); !strings.HasPrefix(got, "SSH-2.0-") {
			t.Fatalf("no SSH banner at IPv6 fixture address: %q", got)
		}
		sh(t, n, ownFail2Ban+"set pantalan-sshd banip "+ipv6)
		sh(t, n, `timeout 5 sh -c 'until nft get element inet pantalan_ssh v6 "{ `+ipv6+` }" >/dev/null 2>&1; do sleep .1; done'`)
		if r := n.Run(t, Cmd{Script: ipv6Banner}); r.Code != 124 {
			t.Fatalf("IPv6 ban should prevent the banner: %d %s", r.Code, r.Output())
		}
		sh(t, n, `printf '# operator edit\n' >>/etc/pantalan-ssh-protection/jail.local`)
		if got := read(domain.SSHProtectionUnverified); got.Managed || got.ActiveBans != nil {
			t.Fatalf("unowned jail exposed controls or bans: %+v", got)
		}
		change("unban/"+ipv6, domain.SSHProtectionUnverified)
		change("disable", domain.SSHProtectionUnverified)
		sh(t, n, "nft get element inet pantalan_ssh v6 '{ "+ipv6+" }'")
		sh(t, n, `sed -i '$d' /etc/pantalan-ssh-protection/jail.local`)
		liftShared(ipv6, domain.SSHProtectionOn)
		if got := sh(t, n, ipv6Banner); !strings.HasPrefix(got, "SSH-2.0-") {
			t.Fatalf("unban did not restore SSH over IPv6: %q", got)
		}
		if got := change(unban, domain.SSHProtectionOn); got.Problem == "" {
			t.Fatal("unbanning an already lifted ban reported success")
		}
		for range 4 {
			failOnce()
		}
		banner(true)
		failOnce()
		banner(false)
		if got := read(domain.SSHProtectionOn); !slices.Equal(got.ActiveBans, []string{ip}) {
			t.Fatalf("active bans after five fresh failures = %v, want [%s]", got.ActiveBans, ip)
		}

		liftShared(ip, domain.SSHProtectionOn)
		for property, changed := range map[string]string{"findtime": "90", "maxretry": "6"} {
			sh(t, n, ownFail2Ban+"set pantalan-sshd "+property+" "+changed)
			if got := read(domain.SSHProtectionUnverified); !strings.Contains(got.Problem, "policy") {
				t.Fatalf("live %s drift had no policy explanation: %+v", property, got)
			}
			restore := "600"
			if property == "maxretry" {
				restore = "5"
			}
			sh(t, n, ownFail2Ban+"set pantalan-sshd "+property+" "+restore)
			read(domain.SSHProtectionOn)
		}
		// Use a fresh address so a previous fleet lift can't affect local expiry.
		const expiryIP = "2001:db8::a"
		sh(t, n, "ip -6 addr add "+expiryIP+"/128 dev lo nodad")
		sh(t, n, ownFail2Ban+"set pantalan-sshd bantime 8")
		if got := read(domain.SSHProtectionUnverified); !strings.Contains(got.Problem, "policy") {
			t.Fatalf("live bantime drift had no policy explanation: %+v", got)
		}
		sh(t, n, ownFail2Ban+"set pantalan-sshd banip "+expiryIP)
		const element = `nft get element inet pantalan_ssh v6 "{ ` + expiryIP + ` }" >/dev/null 2>&1`
		sh(t, n, `timeout 5 sh -c 'until `+element+`; do sleep .1; done' &&
			timeout 15 sh -c 'while `+element+`; do sleep .1; done'`)
		if got := sh(t, n, `timeout 1 bash -c 'head -1 </dev/tcp/`+expiryIP+`/2222'`); !strings.HasPrefix(got, "SSH-2.0-") {
			t.Fatalf("expiry did not restore SSH over IPv6: %q", got)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := read(domain.SSHProtectionUnverified)
			if got.ActiveBans != nil && len(got.ActiveBans) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expired ban still shown: %+v\n%s", got, protectionDiagnostics(t, n))
			}
			time.Sleep(100 * time.Millisecond)
		}

		sh(t, n, ownFail2Ban+"set pantalan-sshd bantime 600")
		read(domain.SSHProtectionOn)
		for range 5 {
			failOnce()
		}
		banner(false)
		change("disable", domain.SSHProtectionOff)
		banner(true)
		read(domain.SSHProtectionOff)
		sh(t, n, "systemctl is-active --quiet pantalan-fail2ban.service && ! "+ownFail2Ban+"status pantalan-sshd")

		// An operator's jail stays read-only even with access to the Dashboard action.
		sh(t, n, `printf '[sshd]\nenabled = true\nbackend = systemd\n' >/etc/fail2ban/jail.d/operator.local
			systemctl start fail2ban.service &&
				timeout 8 sh -c 'until fail2ban-client status sshd >/dev/null 2>&1; do sleep .1; done'`)
		const operatorBan = "192.0.2.9"
		sh(t, n, "fail2ban-client set sshd banip "+operatorBan)
		if got := read(domain.SSHProtectionOperator); got.ActiveBans != nil {
			t.Fatalf("operator bans were exposed: %+v", got)
		}
		if got := change("unban/"+operatorBan, domain.SSHProtectionOperator); got.Problem == "" {
			t.Fatal("unbanning from the operator jail reported success")
		}
		if got := sh(t, n, "fail2ban-client get sshd banip"); !slices.Contains(strings.Fields(got), operatorBan) {
			t.Fatalf("operator ban list changed: %q", got)
		}
		change("enable", domain.SSHProtectionOperator)
		change("disable", domain.SSHProtectionOperator)
		sh(t, n, `fail2ban-client status sshd && systemctl stop fail2ban.service && rm /etc/fail2ban/jail.d/operator.local`)

		// A real OpenSSH listener without useful journal events must not show On.
		sh(t, n, `sed -i 's/LogLevel INFO/LogLevel QUIET/' /etc/ssh/sshd_config.d/00-protection-test.conf
			systemctl restart ssh.service`)
		if got := change("enable", domain.SSHProtectionUnverified); !strings.Contains(got.Problem, "journal") {
			t.Fatalf("missing journal failure explanation: %+v", got)
		}
		read(domain.SSHProtectionOff)

		// Isolate an enforcement failure while a separate operator jail is running.
		sh(t, n, `sed -i 's/LogLevel QUIET/LogLevel INFO/' /etc/ssh/sshd_config.d/00-protection-test.conf
			printf 'Port 22\nPort 2222\n' >>/etc/ssh/sshd_config.d/00-protection-test.conf
			systemctl disable --now ssh.socket && systemctl restart ssh.service
			printf '[sshd]\nenabled = false\n[postfix]\nenabled = true\nbackend = systemd\n' >/etc/fail2ban/jail.d/operator.local
			systemctl start fail2ban.service &&
				timeout 8 sh -c 'until fail2ban-client status postfix >/dev/null 2>&1; do sleep .1; done'
			install -d /etc/systemd/system/pantalan-fail2ban.service.d
			printf '[Service]\nCapabilityBoundingSet=\n' >/etc/systemd/system/pantalan-fail2ban.service.d/fixture.conf
			systemctl daemon-reload && systemctl restart pantalan-fail2ban.service`)
		pid := sh(t, n, "systemctl show --value --property=MainPID fail2ban.service")
		if got := change("enable", domain.SSHProtectionUnverified); !strings.Contains(got.Problem, "enforcement") || got.Managed {
			t.Fatalf("missing enforcement failure or failed cleanup: %+v\n%s", got, protectionDiagnostics(t, n))
		}
		read(domain.SSHProtectionOff)
		sh(t, n, `fail2ban-client status postfix && ! `+ownFail2Ban+`status pantalan-sshd &&
			! nft list table inet pantalan_ssh 2>/dev/null &&
			rm /etc/systemd/system/pantalan-fail2ban.service.d/fixture.conf &&
			systemctl daemon-reload && systemctl restart pantalan-fail2ban.service`)
		if got := change("enable", domain.SSHProtectionOn); !slices.Equal(got.Ports, []int{22, 2222}) {
			t.Fatalf("protected service ports = %v, want [22 2222]", got.Ports)
		}
		change("disable", domain.SSHProtectionOff)
		if after := sh(t, n, "fail2ban-client status postfix >/dev/null && systemctl show --value --property=MainPID fail2ban.service"); after != pid {
			t.Errorf("protection restarted the operator's Fail2Ban service: before %q, after %q", pid, after)
		}
		if after := sh(t, n, "ufw status && ufw show added"); after != firewall {
			t.Errorf("protection changed Firewall: before %q, after %q", firewall, after)
		}
	})
}

func checkProtection(t *testing.T, n Node, body string, want domain.SSHProtectionState) domain.SSHProtection {
	t.Helper()
	var got domain.SSHProtection
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != want {
		t.Fatalf("protection = %+v, want %s\n%s", got, want, protectionDiagnostics(t, n))
	}
	return got
}

func protectionDiagnostics(t *testing.T, n Node) string {
	t.Helper()
	return sh(t, n, "journalctl --no-pager -n 60 -u pantalan-fail2ban.service -u 'pantalan-ssh-protection@*.service'; journalctl --no-pager -n 20 -u ssh.service; nft list table inet pantalan_ssh 2>/dev/null || :")
}
