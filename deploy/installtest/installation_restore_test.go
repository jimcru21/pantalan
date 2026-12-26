//go:build installtest

package installtest

import (
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestRestoreInstallationBackupOnCleanNode(t *testing.T) {
	forEachDistro(t, func(t *testing.T, d Distro) {
		source := substrate.Boot(t, d, DockerOK)
		if r := (installer{}).run(t, source, "--admin-user", "alice", "--dashboard-port", "9443", "--no-firewall"); r.Code != 0 {
			t.Fatalf("source install = %d", r.Code)
		}
		key, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		kit := sh(t, source, "pantalan installation-backup-keys set-recipient "+shellQuote(key.Recipient().String()))
		sh(t, source, `printf '\nPANTALAN_PUBLIC_IP=192.0.2.1\n' >>/etc/pantalan/pantalan.env
			pantalan installation-backup create /var/lib/pantalan/copy.backup >/dev/null
			pantalan installation-backup create /var/lib/pantalan/other.backup >/dev/null`)
		artifact := sh(t, source, "base64 -w0 /var/lib/pantalan/copy.backup")
		identity := sh(t, source, "pantalan tls fingerprint")
		tokenLine := sh(t, source, "grep '^PANTALAN_ADMIN_TOKEN=' /etc/pantalan/pantalan.env")

		dest := substrate.Boot(t, d, DockerOK)
		put := func(name, contents string) {
			t.Helper()
			if r := dest.Run(t, Cmd{Script: "umask 077; cat >" + shellQuote(name), Stdin: contents}); r.Code != 0 {
				t.Fatalf("copy recovery input to replacement Node: %s", r.Stderr)
			}
		}
		put("/tmp/artifact.b64", artifact)
		put("/tmp/other.b64", sh(t, source, "base64 -w0 /var/lib/pantalan/other.backup"))
		put("/tmp/recovery-kit.json", kit)
		put("/tmp/recovery.key", key.String()+"\n")
		sh(t, dest, `umask 077; base64 -d /tmp/artifact.b64 >/tmp/artifact; head -c 100 /tmp/artifact >/tmp/corrupt
			base64 -d /tmp/other.b64 >/tmp/other
			mkdir /tmp/restore-probes
			cat >/tmp/restore-probes/sync <<'EOF'
#!/bin/sh
case "$2:$RESTORE_INTERRUPT" in
	*/prepared:staging) kill -KILL "$PPID" ;;
	/etc/pantalan.restore:config) kill -TERM "$PPID" ;;
esac
exec /usr/bin/sync "$@"
EOF
			cat >/tmp/restore-probes/mv <<'EOF'
#!/bin/sh
case "$3:$RESTORE_INTERRUPT" in
	*/complete:runtime) kill -KILL "$PPID"; exit 137 ;;
esac
/usr/bin/mv "$@" || exit
case "$3:$RESTORE_INTERRUPT" in
	/var/lib/pantalan.restore:account | /var/lib/pantalan:activation) kill -TERM "$PPID" ;;
	*/complete:completion) kill -KILL "$PPID" ;;
esac
EOF
			chmod 755 /tmp/restore-probes/*`)
		base := release.baseURL(goodOrigin)
		run := func(artifact, interrupt string) Result {
			t.Helper()
			r := dest.Run(t, Cmd{
				Script: "curl -fsSL " + shellQuote(base+"/"+tag+"/install.sh") + " | PATH=/tmp/restore-probes:$PATH sh -s --" +
					quoteAll([]string{"--restore", artifact, "--recovery-kit", "/tmp/recovery-kit.json", "--recovery-key", "/tmp/recovery.key", "--version", newerTag}),
				Env:     []string{"PANTALAN_RELEASE_BASE_URL=" + base, "RESTORE_INTERRUPT=" + interrupt},
				Timeout: 4 * time.Minute,
			})
			if strings.Contains(r.Output(), key.String()) || strings.Contains(r.Output(), tokenLine) {
				t.Fatal("restore leaked a secret")
			}
			return r
		}
		const noInstall = `test ! -e /var/lib/pantalan && test ! -e /etc/pantalan && test ! -e /usr/local/bin/pantalan && test ! -e /etc/systemd/system/pantalan.service`
		assertFailedNaming(t, run("/tmp/corrupt", ""), "Installation Backup")
		sh(t, dest, noInstall+` && test ! -e /var/log/pantalan-install.log`)
		if r := run("/tmp/artifact", "staging"); r.Code != 137 {
			t.Fatalf("staging interruption = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, noInstall+` && test ! -e /var/lib/pantalan.restore &&
			test -f /var/lib/pantalan.restore-work/pantalan-restore-v1/prepared/data/pantalan.db`)
		assertFailedNaming(t, (installer{}).run(t, dest, "--admin-user", "blank"), "restore is incomplete")
		if r := run("/tmp/artifact", "account"); r.Code != 143 {
			t.Fatalf("interruption before service account creation = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, noInstall+` && test ! -e /var/lib/pantalan.restore-work &&
			useradd --system --user-group --home-dir /var/lib/pantalan --no-create-home --shell /usr/sbin/nologin pantalan`)
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node", "service account")
		sh(t, dest, noInstall+` && ! id -nG pantalan | grep -qw docker && userdel pantalan`)
		assertFailedNaming(t, run("/tmp/other", ""), "same Installation Backup and Release")
		if r := run("/tmp/artifact", "activation"); r.Code != 143 {
			t.Fatalf("activation interruption = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, `test -f /var/lib/pantalan/pantalan.db && test -f /var/lib/pantalan/recovery-mode &&
			test ! -e /etc/systemd/system/pantalan.service && ! systemctl is-active --quiet pantalan.service`)
		if r := run("/tmp/artifact", "config"); r.Code == 0 {
			t.Fatal("expected interruption during configuration publication")
		}
		sh(t, dest, `test -f /etc/pantalan.restore/pantalan.env && test ! -e /etc/pantalan && ! systemctl is-active --quiet pantalan.service`)
		if r := run("/tmp/artifact", "runtime"); r.Code != 137 {
			t.Fatalf("interruption after service readiness before receipt retirement = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, `test -f /var/lib/pantalan.restore/runtime-start && systemctl is-active --quiet pantalan.service`)
		if r := run("/tmp/artifact", "completion"); r.Code != 137 {
			t.Fatalf("interruption after restore completion = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, `systemctl is-active --quiet pantalan.service && systemctl is-enabled --quiet pantalan.service &&
			systemctl show --property StatusText --value pantalan.service | grep -q '^Recovery Mode:'`)
		sh(t, dest, `systemctl restart pantalan.service && systemctl is-active --quiet pantalan.service &&
			! systemctl is-enabled --quiet pantalan-upgrade.path && test ! -e /etc/systemd/system/pantalan-firewall.socket &&
			test ! -e /etc/systemd/system/pantalan-ssh-protection.socket && test ! -e /var/lib/pantalan.restore`)
		sh(t, dest, `set -a; . /etc/pantalan/pantalan.env; set +a
			curl -kfSs -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN" \
				https://127.0.0.1:9443/api/v1/recovery | grep -q '"recovery_mode":true'`)
		if sh(t, dest, "pantalan version") != newerTag || sh(t, dest, "pantalan admin show") != "alice" || sh(t, dest, "pantalan tls fingerprint") != identity {
			t.Fatal("restore did not preserve the Admin and Dashboard identity on the newer Release")
		}
		if sh(t, dest, "grep '^PANTALAN_ADMIN_TOKEN=' /etc/pantalan/pantalan.env") != tokenLine {
			t.Fatal("restore replaced the Admin Token")
		}
		sh(t, dest, `grep -qx 'PANTALAN_FIREWALL=off' /etc/pantalan/pantalan.env &&
			! grep -q PANTALAN_PUBLIC_IP= /etc/pantalan/pantalan.env &&
			test "$(stat -c '%U:%G:%a' /etc/pantalan/pantalan.env)" = root:pantalan:640 &&
			test "$(stat -c '%U:%G:%a' /var/lib/pantalan/pantalan.db)" = pantalan:pantalan:600`)

		// Refuse both an active installation and the files retained by uninstall.
		const state = `sha256sum /etc/pantalan/pantalan.env /var/lib/pantalan/pantalan.db /var/lib/pantalan/tls/key.pem`
		before := sh(t, dest, state)
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node")
		sh(t, dest, `systemctl is-active --quiet pantalan.service && test ! -e /var/lib/pantalan.restore-work`)
		if r := (installer{}).run(t, dest, "--uninstall"); r.Code != 0 {
			t.Fatalf("uninstall restored installation = %d", r.Code)
		}
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node")
		sh(t, dest, `test ! -e /var/lib/pantalan.restore-work && test ! -e /etc/pantalan.restore`)
		if got := sh(t, dest, state); got != before {
			t.Fatal("refused restore replaced retained installation state")
		}
	})
}
