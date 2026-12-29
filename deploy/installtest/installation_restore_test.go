//go:build installtest

package installtest

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestRestoreInstallationBackupOnCleanNode(t *testing.T) {
	needNewerRelease(t)
	forEachDistro(t, func(t *testing.T, d Distro) {
		source := substrate.Boot(t, d, DockerOK)
		r := (installer{}).run(t, source, "--admin-user", "alice", "--dashboard-port", "9443", "--no-firewall")
		if r.Code != 0 {
			t.Fatalf("source install = %d", r.Code)
		}
		first := parseSummary(t, r.Output())
		sourceAddr := net.JoinHostPort(source.Addr(), "9443")
		client := pinned(first.Fingerprint)
		session, codes := installerSignIn(t, source, client, sourceAddr, "alice", first.AdminPassword)
		key, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		wrongKey, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		kit := sh(t, source, "pantalan installation-backup-keys set-recipient "+shellQuote(key.Recipient().String()))
		sh(t, source, `printf '\nPANTALAN_PUBLIC_IP=192.0.2.1\n' >>/etc/pantalan/pantalan.env &&
			pantalan installation-backup create /var/lib/pantalan/copy.backup >/dev/null`)
		artifact := sh(t, source, "base64 -w0 /var/lib/pantalan/copy.backup")
		installerRecoveryCode(t, client, sourceAddr, first.AdminPassword, codes[0], http.StatusOK)
		installerRecoveryCode(t, client, sourceAddr, first.AdminPassword, codes[0], http.StatusBadRequest)
		identity := sh(t, source, "pantalan tls fingerprint")
		tokenLine := sh(t, source, "grep '^PANTALAN_ADMIN_TOKEN=' /etc/pantalan/pantalan.env")
		token := strings.TrimPrefix(tokenLine, "PANTALAN_ADMIN_TOKEN=")

		// Make a second genuine artifact on N+1, under the same Recovery Kit.
		// N must reject it, and N+1 must not use it to resume the first restore.
		importVerifiedUpgradeReceipt(t, source, artifact, kit, key)
		if r := (installer{release: newerTag}).run(t, source, "--no-firewall"); r.Code != 0 {
			t.Fatalf("source upgrade = %d", r.Code)
		}
		sh(t, source, "pantalan installation-backup create /var/lib/pantalan/other.backup >/dev/null")

		dest := substrate.Boot(t, d, DockerOK)
		putRecoveryInput(t, dest, "/tmp/artifact.b64", artifact)
		putRecoveryInput(t, dest, "/tmp/other.b64", sh(t, source, "base64 -w0 /var/lib/pantalan/other.backup"))
		putRecoveryInput(t, dest, "/tmp/recovery-kit.json", kit)
		putRecoveryInput(t, dest, "/tmp/recovery.key", key.String()+"\n")
		putRecoveryInput(t, dest, "/tmp/wrong.key", wrongKey.String()+"\n")
		sh(t, dest, `set -eu
			umask 077
			base64 -d /tmp/artifact.b64 >/tmp/artifact
			base64 -d /tmp/other.b64 >/tmp/other
			cp /tmp/artifact /tmp/corrupt
			printf 'X' | dd of=/tmp/corrupt bs=1 conv=notrunc status=none
			head -c -1 /tmp/artifact >/tmp/incomplete
			sed 's/"signing_fingerprint": "[^"]*"/"signing_fingerprint": "sha256:0000000000000000000000000000000000000000000000000000000000000000"/' \
				/tmp/recovery-kit.json >/tmp/untrusted-kit.json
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
		const kitPath, keyPath = "/tmp/recovery-kit.json", "/tmp/recovery.key"
		runInput := func(t *testing.T, artifact, kit, key, version, interrupt string) Result {
			t.Helper()
			r := dest.Run(t, Cmd{
				Script: "curl -fsSL " + shellQuote(base+"/"+tag+"/install.sh") + " | PATH=/tmp/restore-probes:$PATH sh -s --" +
					quoteAll([]string{"--restore", artifact, "--recovery-kit", kit, "--recovery-key", key, "--version", version}),
				Env:     []string{"PANTALAN_RELEASE_BASE_URL=" + base, "RESTORE_INTERRUPT=" + interrupt},
				Timeout: 4 * time.Minute,
			})
			if out := r.Output(); strings.Contains(out, "AGE-SECRET-KEY-") || strings.Contains(out, token) {
				t.Fatal("restore leaked a secret")
			}
			return r
		}
		run := func(artifact, interrupt string) Result {
			t.Helper()
			return runInput(t, artifact, kitPath, keyPath, newerTag, interrupt)
		}
		const noStartup = `! systemctl is-active --quiet pantalan.service && ! systemctl is-enabled --quiet pantalan.service`
		const noInstall = `test ! -e /var/lib/pantalan && test ! -e /etc/pantalan && test ! -e /usr/local/bin/pantalan &&
			test ! -e /etc/systemd/system/pantalan.service && ` + noStartup
		for _, tc := range []struct {
			name, artifact, kit, key, version, want string
		}{
			{"missing artifact", "/tmp/absent", kitPath, keyPath, newerTag, "cannot open Installation Backup file"},
			{"missing kit", "/tmp/artifact", "/tmp/absent", keyPath, newerTag, "cannot open Recovery Kit file"},
			{"missing key", "/tmp/artifact", kitPath, "/tmp/absent", newerTag, "cannot open Recovery Key file"},
			{"corrupt header", "/tmp/corrupt", kitPath, keyPath, newerTag, "not an Installation Backup"},
			{"incomplete payload", "/tmp/incomplete", kitPath, keyPath, newerTag, "truncat"},
			{"untrusted signer", "/tmp/artifact", "/tmp/untrusted-kit.json", keyPath, newerTag, "does not match the trusted signing fingerprint"},
			{"wrong key", "/tmp/artifact", kitPath, "/tmp/wrong.key", newerTag, "wrong Recovery Key"},
			{"older release", "/tmp/other", kitPath, keyPath, tag, "requires the originating Release or a newer compatible Release"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assertFailedNaming(t, runInput(t, tc.artifact, tc.kit, tc.key, tc.version, ""), "could not verify and stage", tc.want)
				sh(t, dest, noInstall+` && test ! -e /var/lib/pantalan.restore && test ! -e /etc/pantalan.restore &&
					test ! -e /var/lib/pantalan.restore-work && test ! -e /var/log/pantalan-install.log &&
					! getent passwd pantalan && ! getent group pantalan`)
			})
		}
		const volumeSocket = "/etc/systemd/system/pantalan-volume-capture.socket"
		putRecoveryInput(t, dest, volumeSocket, "foreign Volume socket unit\n")
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node", volumeSocket)
		sh(t, dest, `test "$(cat `+volumeSocket+`)" = "foreign Volume socket unit" && rm `+volumeSocket)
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
			test ! -e /etc/systemd/system/pantalan.service && `+noStartup)
		if r := run("/tmp/artifact", "config"); r.Code == 0 {
			t.Fatal("expected interruption during configuration publication")
		}
		const retained = `sha256sum /var/lib/pantalan/pantalan.db /var/lib/pantalan/tls/key.pem /var/lib/pantalan/recovery-mode`
		const pending = retained + " /etc/pantalan.restore/pantalan.env /var/lib/pantalan.restore/receipt"
		before := sh(t, dest, pending)
		assertFailedNaming(t, (installer{}).run(t, dest, "--admin-user", "blank"), "restore is incomplete")
		sh(t, dest, `test ! -e /etc/pantalan && test ! -e /usr/local/bin/pantalan &&
			test ! -e /etc/systemd/system/pantalan.service && `+noStartup)
		if sh(t, dest, pending) != before {
			t.Fatal("ordinary installer changed the pending restore")
		}
		if r := run("/tmp/artifact", "runtime"); r.Code != 137 {
			t.Fatalf("interruption after service readiness before receipt retirement = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, `test -f /var/lib/pantalan.restore/runtime-start && systemctl is-active --quiet pantalan.service &&
			systemctl is-active --quiet pantalan-volume-capture.socket &&
			systemctl show --property StatusText --value pantalan.service | grep -q '^Recovery Mode:'`)
		if r := run("/tmp/artifact", "completion"); r.Code != 137 {
			t.Fatalf("interruption after restore completion = %d: %s", r.Code, r.Output())
		}
		sh(t, dest, `systemctl is-active --quiet pantalan.service && systemctl is-enabled --quiet pantalan.service &&
			systemctl show --property StatusText --value pantalan.service | grep -q '^Recovery Mode:'`)
		sh(t, dest, `systemctl restart pantalan.service && systemctl is-active --quiet pantalan.service &&
			systemctl is-active --quiet pantalan-volume-capture.socket && systemctl is-enabled --quiet pantalan-volume-capture.socket &&
			test "$(stat -c '%U:%G:%a' /run/pantalan-volume-capture.sock)" = pantalan:pantalan:600 &&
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
		sh(t, dest, "test ! -e /var/lib/pantalan/admin-mfa.key")
		addr := net.JoinHostPort(dest.Addr(), "9443")
		restoredAPI := drillAPI{addr: addr, client: client, token: token}
		restoredAPI.request(t, "GET", "/api/v1/sessions/current", nil, session, http.StatusUnauthorized)
		installerRecoveryCode(t, client, addr, first.AdminPassword, codes[0], http.StatusConflict)
		fresh, freshCodes := installerSignIn(t, dest, client, addr, "alice", first.AdminPassword)
		if len(freshCodes) != 10 {
			t.Fatal("restored Installation Backup did not require fresh enrollment")
		}
		sh(t, dest, "systemctl restart pantalan.service")
		restoredAPI.request(t, "GET", "/api/v1/sessions/current", nil, fresh, http.StatusOK)

		sh(t, dest, `grep -qx 'PANTALAN_FIREWALL=off' /etc/pantalan/pantalan.env &&
			! grep -q PANTALAN_PUBLIC_IP= /etc/pantalan/pantalan.env &&
			test "$(stat -c '%U:%G:%a' /etc/pantalan/pantalan.env)" = root:pantalan:640 &&
			test "$(stat -c '%U:%G:%a' /var/lib/pantalan/pantalan.db)" = pantalan:pantalan:600`)

		// Refuse both an active installation and the files retained by uninstall.
		const state = retained + " /etc/pantalan/pantalan.env"
		const installed = state + " /usr/local/bin/pantalan /etc/systemd/system/pantalan.service"
		const noStage = `test ! -e /var/lib/pantalan.restore-work && test ! -e /var/lib/pantalan.restore && test ! -e /etc/pantalan.restore`
		before = sh(t, dest, installed)
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node", "Nothing was replaced")
		sh(t, dest, noStage+` && systemctl is-active --quiet pantalan.service`)
		if sh(t, dest, installed) != before {
			t.Fatal("refused restore replaced running installation state")
		}
		if r := (installer{}).run(t, dest, "--uninstall"); r.Code != 0 {
			t.Fatalf("uninstall restored installation = %d", r.Code)
		}
		before = sh(t, dest, state)
		assertFailedNaming(t, run("/tmp/artifact", ""), "clean Node", "Nothing was replaced")
		sh(t, dest, noStage+` && test ! -e /usr/local/bin/pantalan && test ! -e /etc/systemd/system/pantalan.service && `+noStartup)
		if sh(t, dest, state) != before {
			t.Fatal("refused restore replaced retained installation state")
		}
	})
}
