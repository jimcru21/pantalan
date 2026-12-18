//go:build installtest

package installtest

import (
	"strings"
	"testing"
	"time"
)

// waitTurnedOn waits until read's Firewall is no longer being turned on,
// and fails unless it then is on.
func waitTurnedOn(t *testing.T, read func() apiFirewall) apiFirewall {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		fw := read()
		if !fw.TurningOn {
			if fw.State != "on" {
				t.Fatalf("turned on, the Firewall is %+v", fw)
			}
			return fw
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 5 minutes the Firewall is still being turned on: %+v", fw)
		}
	}
}

func turnFirewallOn(t *testing.T, n Node) {
	t.Helper()
	if status, body := changeFirewall(t, n, "PUT", "", `{"on": true}`); status != 202 {
		t.Fatalf("turn the Firewall on = %d %s, want 202", status, body)
	}
	waitTurnedOn(t, func() apiFirewall { return readFirewall(t, n) })
}

func TestTheFirewallIsTurnedOffAndOnThroughTheAPI(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		sh(t, n, `systemd-run --quiet --unit listen-9000 python3 -m http.server 9000
			for i in $(seq 50); do [ -n "$(ss -Hltn 'sport = :9000')" ] && exit 0; sleep 0.1; done; exit 1`)
		// SSH's rule is the Admin's now: limited to this machine.
		sh(t, n, "ufw delete allow 22/tcp && ufw allow from "+substrate.HostAddr()+" to any port 22 proto tcp comment office && ufw deny 3306/tcp")
		before := sh(t, n, "ufw show added")

		if status, body := changeFirewall(t, n, "PUT", "", `{"on": false}`); status != 204 {
			t.Fatalf("turn the Firewall off = %d %s, want 204", status, body)
		}
		if got := ufwStatus(t, n); got != "inactive" || readFirewall(t, n).State != "off" {
			t.Errorf("turned off, ufw is %s and the API says %s", got, readFirewall(t, n).State)
		}
		if !reachable(n, 9000) {
			t.Error("with the Firewall off, port 9000 isn't reachable")
		}

		// Each refusal, from what it really looks at.
		for _, c := range []struct{ why, set, unset string }{
			{"MANAGE_BUILTINS=yes", "sed -i 's/^MANAGE_BUILTINS=.*/MANAGE_BUILTINS=yes/' /etc/default/ufw", "sed -i 's/^MANAGE_BUILTINS=.*/MANAGE_BUILTINS=no/' /etc/default/ufw"},
			{"IPV6=no", "sysctl -qw net.ipv6.conf.lo.disable_ipv6=0; ip -6 addr add 2001:db8::5/64 dev lo; sed -i 's/^IPV6=.*/IPV6=no/' /etc/default/ufw", "ip -6 addr del 2001:db8::5/64 dev lo; sed -i 's/^IPV6=.*/IPV6=yes/' /etc/default/ufw"},
			{"nftables", "cp -a /etc/docker/daemon.json /root/ 2>/dev/null; mkdir -p /etc/docker; printf '{\"firewall-backend\": \"nftables\"}' >/etc/docker/daemon.json", "rm /etc/docker/daemon.json; cp -a /root/daemon.json /etc/docker/ 2>/dev/null || :"},
		} {
			sh(t, n, c.set)
			if got := readFirewall(t, n).CantTurnOn; !strings.Contains(got, c.why) {
				t.Errorf("cant_turn_on is %q, want it to name %s", got, c.why)
			}
			if status, body := changeFirewall(t, n, "PUT", "", `{"on": true}`); status != 409 || !strings.Contains(body, c.why) {
				t.Errorf("turn the Firewall on = %d %s, want 409 naming %s", status, body, c.why)
			}
			sh(t, n, c.unset)
		}
		if got := ufwStatus(t, n); got != "inactive" {
			t.Errorf("after the refusals ufw is %s, want inactive", got)
		}

		turnFirewallOn(t, n)
		if got := ufwStatus(t, n); got != "active" {
			t.Errorf("turned on, ufw is %s", got)
		}
		if after := sh(t, n, "ufw show added"); after != before {
			t.Errorf("turning the Firewall off and on changed its rules from\n%s\nto\n%s", before, after)
		}
		if reachable(n, 9000) {
			t.Error("with the Firewall on again, port 9000 is still reachable")
		}
		assertSSHFromOutside(t, n, 22)
		assertServiceRunning(t, n)
	})
}

// On an install made with --no-firewall there is no ufw. Installing it
// waits for whatever holds apt's locks, outlives the service, and is said to
// have been cut off only when the root helper is killed.
func TestTurningTheFirewallOnInstallsUfwAndHasTheInstallerKeepIt(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, Bare)
		if r := (installer{}).run(t, n, "--admin-user", "alice", "--no-firewall"); r.Code != 0 {
			t.Fatalf("install --no-firewall exited %d", r.Code)
		}
		sh(t, n, "command -v python3 || { apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends python3-minimal; } >/dev/null")
		envBefore := sh(t, n, "stat -c '%a %U:%G' /etc/pantalan/pantalan.env; cat /etc/pantalan/pantalan.env")
		const lockApt = `systemd-run --quiet --collect --unit hold-apt python3 -c '
import fcntl, time
held = [open(p, "w") for p in ("/var/lib/apt/lists/lock", "/var/lib/dpkg/lock-frontend")]
for f in held: fcntl.lockf(f, fcntl.LOCK_EX)
open("/run/apt-held", "w").close()
time.sleep(3600)'
			for i in $(seq 50); do [ -e /run/apt-held ] && exit 0; sleep 0.1; done; exit 1`
		sh(t, n, lockApt)
		if status, body := changeFirewall(t, n, "PUT", "", `{"on": true}`); status != 202 {
			t.Fatalf("turn the Firewall on = %d %s, want 202", status, body)
		}
		turningOn := func(when string) {
			t.Helper()
			if fw := readFirewall(t, n); !fw.TurningOn || fw.State != "not_installed" || fw.TurnOnError != "" {
				t.Errorf("%s the Firewall is %+v, want not_installed and turning on", when, fw)
			}
		}
		time.Sleep(5 * time.Second)
		turningOn("while something else holds apt's locks")
		if status, body := changeFirewall(t, n, "POST", "/rules", `{"port": "9000", "protocol": "tcp"}`); status != 409 || !strings.Contains(body, "being turned on") {
			t.Errorf("open a port meanwhile = %d %s, want 409", status, body)
		}
		const restart = `systemctl restart pantalan
			for i in $(seq 100); do curl -ksf -o /dev/null https://127.0.0.1:8443/healthz && exit 0; sleep 0.2; done; exit 1`
		sh(t, n, restart)
		turningOn("after the service restarted")

		sh(t, n, "systemctl kill --signal=KILL 'pantalan-firewall@*.service'; sleep 1")
		if fw := readFirewall(t, n); fw.TurningOn || !strings.Contains(fw.TurnOnError, "cut off") {
			t.Errorf("with the root helper killed the Firewall is %+v, want it to say it was cut off", fw)
		}

		if status, body := changeFirewall(t, n, "PUT", "", `{"on": true}`); status != 202 {
			t.Fatalf("turn the Firewall on again = %d %s, want 202", status, body)
		}
		turningOn("turned on again")
		sh(t, n, "systemctl stop hold-apt")
		waitTurnedOn(t, func() apiFirewall { return readFirewall(t, n) })
		assertFirewall(t, n, firewall{}, 8443)
		assertSSHFromOutside(t, n, 22)
		if after := sh(t, n, "stat -c '%a %U:%G' /etc/pantalan/pantalan.env; cat /etc/pantalan/pantalan.env"); after != strings.Replace(envBefore, "\nPANTALAN_FIREWALL=off", "\nPANTALAN_FIREWALL=ufw", 1) {
			t.Errorf("pantalan.env went from\n%s\nto\n%s\nwant only PANTALAN_FIREWALL=ufw changed", envBefore, after)
		}
		if got := sh(t, n, "ls -A /etc/pantalan"); got != "installed\npantalan.env" {
			t.Errorf("/etc/pantalan has %q, want nothing left beside pantalan.env", got)
		}

		// A later run moves the Dashboard port's rule.
		sh(t, n, "sed -i 's/^PANTALAN_DASHBOARD_ADDR=.*/PANTALAN_DASHBOARD_ADDR=:9443/' /etc/pantalan/pantalan.env")
		r := installer{}.run(t, n)
		if r.Code != 0 {
			t.Fatalf("the later run exited %d", r.Code)
		}
		assertFirewallLine(t, r.Output(), "ufw active: allows SSH 22, 80, 443, 8444, 9443; added 9443, removed 8443")
		assertFirewall(t, n, firewall{}, 9443)

		// A ufw removed while it was on leaves its settings: it must not come
		// back on before the Required ports are open, which a deny stops here.
		sh(t, n, `sed -i 's/^PANTALAN_DASHBOARD_ADDR=.*/PANTALAN_DASHBOARD_ADDR=:8443/' /etc/pantalan/pantalan.env
			ufw delete allow 443/tcp && ufw deny 443
			DEBIAN_FRONTEND=noninteractive apt-get remove -y -q ufw >/dev/null 2>&1
			`+restart)
		sh(t, n, `! command -v ufw; grep -x ENABLED=yes /etc/ufw/ufw.conf`)
		if status, body := changeFirewall(t, n, "PUT", "", `{"on": true}`); status != 202 {
			t.Fatalf("turn the Firewall on = %d %s, want 202", status, body)
		}
		fw := readFirewall(t, n)
		for ; fw.TurningOn; fw = readFirewall(t, n) {
			time.Sleep(time.Second)
		}
		if fw.State != "off" || !strings.Contains(fw.TurnOnError, "deny 443") || ufwStatus(t, n) != "inactive" {
			t.Errorf("with 443 denied the Firewall is %+v and ufw %s, want it left off, naming the deny", fw, ufwStatus(t, n))
		}
		sh(t, n, "ufw delete deny 443 && ufw delete allow 9443/tcp")
		turnFirewallOn(t, n)
		assertFirewall(t, n, firewall{}, 8443)
		assertSSHFromOutside(t, n, 22)
	})
}
