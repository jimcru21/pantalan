//go:build installtest

package installtest

import (
	"strings"
	"testing"
)

func TestInstallerRequiredPortPreflight(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, UFW)
		const deny = "deny from 192.0.2.1 to any port 443 proto tcp"
		sh(t, n, "ufw "+deny+" && ufw allow 443/tcp comment web")
		if got := ufwStatus(t, n); got != "inactive" {
			t.Fatalf("the test needs ufw to start inactive, got %s", got)
		}
		assertBothRefuse := func(t *testing.T, blocker string, flags ...string) {
			t.Helper()
			before := sh(t, n, "ufw status; ufw show added")
			r := installer{}.run(t, n, flags...)
			assertFailedNaming(t, r, "Required port 443/tcp", blocker, "remove that rule", "try again")
			if strings.Contains(r.Output(), "  Install log:") || n.Run(t, Cmd{Script: "test -e /etc/pantalan/installed"}).Code == 0 {
				t.Fatal("the failed first install reported completion")
			}
			assertUfwUnchanged(t, n, before)
			if status, body := changeFirewall(t, n, "PUT", "", `{"on":true}`); status != 409 ||
				!strings.Contains(body, "Required port 443/tcp") || !strings.Contains(body, blocker) {
				t.Fatalf("the Dashboard returned %d %s, want a refusal naming the same rule", status, body)
			}
			assertUfwUnchanged(t, n, before)
		}
		assertBothRefuse(t, deny, "--admin-user", "alice")
		sh(t, n, "ufw delete "+deny)

		sh(t, n, `printf '[PantalanWeb]\ntitle=Test web profile\ndescription=Test HTTPS access\nports=443/tcp\n' >/etc/ufw/applications.d/pantalan-test`)
		for _, blocker := range []string{
			"deny in on eth0 to any port 443 proto tcp",
			"deny to 192.0.2.1 port 443 proto tcp",
			"deny PantalanWeb",
			"deny 440:445/tcp",
			"reject from 192.0.2.1 to any port 443 proto tcp",
			"limit from 192.0.2.1 to any port 443 proto tcp",
		} {
			t.Run(blocker, func(t *testing.T) {
				sh(t, n, "ufw insert 1 "+blocker)
				defer sh(t, n, "ufw delete "+blocker)
				assertBothRefuse(t, blocker)
			})
		}

		t.Run("IPv6 restriction before a dual-stack allow", func(t *testing.T) {
			const deny = "deny from 2001:db8::1 to any port 443 proto tcp"
			// ufw numbers IPv6 rules after IPv4, so insert 1 cannot add
			// the IPv6-only rule ahead of the allow's IPv6 half.
			sh(t, n, "ufw delete allow 443/tcp && ufw "+deny+" && ufw allow 443/tcp comment web")
			defer sh(t, n, "ufw delete "+deny)
			assertBothRefuse(t, deny)
		})

		before := operatorRules(t, n)
		r := installer{}.run(t, n)
		if r.Code != 0 {
			t.Fatalf("the retry exited %d", r.Code)
		}
		assertFirewallLine(t, r.Output(), "ufw enabled: allows SSH 22, 80, 443, 8443, 8444")
		assertFirewall(t, n, firewall{Pantalan: []int{80, 8443, 8444}}, 8443)
		sh(t, n, "test -s /etc/pantalan/installed")
		if got := operatorRules(t, n); got != before {
			t.Errorf("the retry changed the Admin's allow: %q", got)
		}

		for _, command := range []string{"show added", "app info PantalanWeb"} {
			t.Run("ufw cannot read "+command, func(t *testing.T) {
				if command == "app info PantalanWeb" {
					sh(t, n, "ufw insert 1 deny PantalanWeb")
					defer sh(t, n, "ufw delete deny PantalanWeb")
				}
				before := sh(t, n, "ufw status; ufw show added")
				r := installWithUfwOverride(t, n, `
if [ "$*" = "`+command+`" ]; then
	echo 'cannot read ufw rules' >&2
	exit 1
fi`)
				assertFailedNaming(t, r, command, "cannot read ufw rules", "run the installer again")
				assertNoInstallSummary(t, r)
				assertUfwUnchanged(t, n, before)
			})
		}

		t.Run("active with a changed Dashboard port", func(t *testing.T) {
			const deny = "deny from 192.0.2.1 to any port 9443 proto tcp"
			sh(t, n, "ufw "+deny+"; ufw allow 9443/tcp; "+
				"sed -i 's/^PANTALAN_DASHBOARD_ADDR=.*/PANTALAN_DASHBOARD_ADDR=:9443/' /etc/pantalan/pantalan.env")
			before := sh(t, n, "ufw status; ufw show added")
			r := installer{}.run(t, n)
			assertFailedNaming(t, r, "Required port 9443/tcp", deny, "remove that rule")
			assertNoInstallSummary(t, r)
			assertUfwUnchanged(t, n, before) // includes the old managed Dashboard rule
			sh(t, n, "ufw delete "+deny+" && ufw delete allow 9443/tcp")
			operatorBefore := operatorRules(t, n)

			before = sh(t, n, "ufw status; ufw show added")
			r = installWithUfwOverride(t, n, `
[ "$*" != "allow 9443/tcp comment pantalan" ] || exit 0`)
			assertFailedNaming(t, r, "Required port", "9443", "run the installer again")
			assertNoInstallSummary(t, r)
			assertUfwUnchanged(t, n, before)

			r = installWithUfwOverride(t, n, `
case "$*" in
	"allow 9443/tcp comment pantalan")
		/usr/sbin/ufw "$@" && touch /run/new-dashboard-allow
		exit $? ;;
	"show added")
		if [ -f /run/new-dashboard-allow ]; then
			echo 'cannot read rules after adding the Dashboard allow' >&2
			exit 1
		fi ;;
esac`)
			assertFailedNaming(t, r, "cannot read rules after adding the Dashboard allow", "run the installer again")
			assertNoInstallSummary(t, r)
			assertFirewall(t, n, firewall{Pantalan: []int{80, 8443, 8444, 9443}}, 8443)

			r = installWithUfwOverride(t, n, `
case "$*" in "--force delete allow 8443/tcp"*) exit 0 ;; esac`)
			assertFailedNaming(t, r, "did not remove the old managed allow", "8443/tcp", "run the installer again")
			assertNoInstallSummary(t, r)
			assertFirewall(t, n, firewall{Pantalan: []int{80, 8443, 8444, 9443}}, 8443)

			sh(t, n, "ufw delete allow 9443/tcp")
			r = installer{}.run(t, n)
			if r.Code != 0 {
				t.Fatalf("the repair retry exited %d", r.Code)
			}
			assertFirewallLine(t, r.Output(), "ufw active: allows SSH 22, 80, 443, 8444, 9443; added 9443, removed 8443")
			assertFirewall(t, n, firewall{Pantalan: []int{80, 8444, 9443}}, 9443)
			if got := operatorRules(t, n); got != operatorBefore {
				t.Errorf("the repair changed the Admin's rules from\n%s\nto\n%s", operatorBefore, got)
			}

			// SSH now uses the old Dashboard port. Keep 22 on the fixture's
			// live SSH listener, and let the installer discover 9443 via sshd -T.
			sh(t, n, `printf 'Port 22\nPort 9443\n' >/etc/ssh/sshd_config.d/pantalan-test.conf
				sed -i 's/^PANTALAN_DASHBOARD_ADDR=.*/PANTALAN_DASHBOARD_ADDR=:9445/' /etc/pantalan/pantalan.env`)
			r = installer{}.run(t, n)
			if r.Code != 0 {
				t.Fatalf("the repair with SSH on the old Dashboard port exited %d", r.Code)
			}
			assertFirewallLine(t, r.Output(), "ufw active: allows SSH 22, 9443, 80, 443, 8444, 9445; added 9445")
			assertFirewall(t, n, firewall{Pantalan: []int{80, 8444, 9443, 9445}}, 9445)
		})
	})
}

func TestInstallerChecksFinalFirewallBeforeCompleting(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, UFW)
		r := installWithUfwOverride(t, n, `
[ "$*" != "--force enable" ] || exit 0`, "--admin-user", "alice")
		assertFailedNaming(t, r, "expected ufw to be active", "Status: inactive")
		assertFirewall(t, n, firewall{State: ufwStaged}, 8443)
		assertIncomplete := func(r Result) {
			t.Helper()
			assertNoInstallSummary(t, r)
			sh(t, n, "test ! -e /etc/pantalan/installed")
		}
		assertIncomplete(r)

		r = installWithUfwOverride(t, n, `
if [ "$*" = "--force enable" ]; then
	/usr/sbin/ufw "$@" && /usr/sbin/ufw delete allow 443/tcp
	exit $?
fi`)
		assertFailedNaming(t, r, "Required port", "443", "run the installer again")
		assertIncomplete(r)
		assertFirewall(t, n, firewall{Pantalan: []int{80, 8443, 8444}}, 8443)
	})
}

func installWithUfwOverride(t *testing.T, n Node, body string, flags ...string) Result {
	t.Helper()
	const path = "/usr/local/sbin/ufw"
	sh(t, n, "printf %s "+shellQuote("#!/bin/sh\n"+body+"\nexec /usr/sbin/ufw \"$@\"\n")+" >"+path+" && chmod +x "+path)
	defer sh(t, n, "rm "+path)
	return installer{}.run(t, n, flags...)
}

func assertNoInstallSummary(t *testing.T, r Result) {
	t.Helper()
	if strings.Contains(r.Output(), "  Install log:") || summaryLines["firewall"].MatchString(r.Output()) {
		t.Error("the failed installer reported completion")
	}
}

func TestInstallerRequiredPortPreflightPreservesEarlierAllows(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, UFW)
		sh(t, n, `ufw allow from 198.51.100.0/24 to any port 443 proto tcp &&
			ufw deny from 198.51.100.1 to any port 443 proto tcp &&
			ufw allow 443/tcp comment web &&
			ufw deny from 192.0.2.1 to any port 443 proto tcp &&
			ufw allow 80:81/tcp comment web-range`)
		before := operatorRules(t, n)

		r := installer{}.run(t, n, "--admin-user", "alice")
		if r.Code != 0 {
			t.Fatalf("install with an earlier allow exited %d", r.Code)
		}
		assertFirewallLine(t, r.Output(), "ufw enabled: allows SSH 22, 80, 443, 8443, 8444")
		assertFirewall(t, n, firewall{Pantalan: []int{8443, 8444}}, 8443)
		if got := operatorRules(t, n); got != before {
			t.Errorf("the install changed the Admin's rules from\n%s\nto\n%s", before, got)
		}

		sh(t, n, "ufw disable")
		turnFirewallOn(t, n)
		assertFirewall(t, n, firewall{Pantalan: []int{8443, 8444}}, 8443)
		if got := operatorRules(t, n); got != before {
			t.Errorf("the Dashboard changed the Admin's rules from\n%s\nto\n%s", before, got)
		}
	})
}

func assertUfwUnchanged(t *testing.T, n Node, before string) {
	t.Helper()
	if got := sh(t, n, "ufw status; ufw show added"); got != before {
		t.Fatalf("the refusal changed ufw's state or rules from\n%s\nto\n%s", before, got)
	}
}
