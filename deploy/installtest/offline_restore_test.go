//go:build installtest

package installtest

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"golang.org/x/crypto/ssh"
)

func TestVMLocalRecoveryRestoreOffline(t *testing.T) {
	needNewerRelease(t)
	forEachDistro(t, func(t *testing.T, d Distro) {
		variant := DockerOK
		if _, ok := substrate.(*vms); ok {
			variant = Bare
		}
		n := substrate.Boot(t, d, variant)
		r := installer{}.run(t, n, "--admin-user", "alice", "--no-firewall")
		if r.Code != 0 {
			t.Fatalf("install exited %d", r.Code)
		}
		first := parseSummary(t, r.Output())
		sh(t, n, `set -eu
			test "$(stat -c '%u:%a' /usr/local/sbin/pantalan-recover)" = 0:700
			unshare -n /usr/local/sbin/pantalan-recover list | grep -q 'clean Node'
			install -d /etc/systemd/system/pantalan.service.d
			printf '[Service]\nEnvironment=PANTALAN_WORKERS=2\n' >/etc/systemd/system/pantalan.service.d/workers.conf`)
		api := drillAPI{
			addr: net.JoinHostPort(n.Addr(), "8443"), client: pinned(first.Fingerprint),
			token: sh(t, n, `sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env`),
		}
		oldSession := signIn(t, api.addr, first.Fingerprint, "alice", first.AdminPassword)
		api.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, http.StatusOK)
		api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Before Upgrade"}, nil, http.StatusCreated)
		sh(t, n, `set -eu
			docker run -d --name offline-ledger --network none -v offline-ledger:/data redis:8.4
			for i in $(seq 1 50); do docker exec offline-ledger redis-cli SET revision before && exit 0; sleep .1; done
			exit 1`)
		prepareVerifiedUpgrade(t, n)
		identity := func() (string, string) {
			var keys domain.InstallationBackupKeys
			mustJSON(t, api.request(t, "GET", "/api/v1/installation-backup-keys", nil, nil, http.StatusOK), &keys)
			return keys.InstallationID, keys.SigningFingerprint
		}
		installationID, signingFP := identity()
		source := localRecoverySource(t, n)
		if r := (installer{release: newerTag}).run(t, n); r.Code != 0 {
			t.Fatalf("Upgrade exited %d", r.Code)
		}
		point := assertLocalRecoveryPoint(t, n, tag, source)
		api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "After Upgrade"}, nil, http.StatusCreated)
		writes := sh(t, n, `set -eu
			docker exec offline-ledger redis-cli SET revision after >/dev/null
			docker exec offline-ledger redis-cli SAVE >/dev/null
			docker exec offline-ledger sh -ce 'echo newer > /data/volume-write'
			printf '[Service]\nEnvironment=PANTALAN_WORKERS=3\n' >/etc/systemd/system/pantalan.service.d/workers.conf
			printf '[Service]\nEnvironment=PANTALAN_WORKERS=4\n' >/etc/systemd/system/pantalan.service.d/newer.conf
			docker inspect -f '{{.Id}} {{.State.StartedAt}}' offline-ledger`)
		sh(t, n, `set -eu
			systemctl stop pantalan.service
			printf '#!/bin/sh\nexit 42\n' >/usr/local/bin/pantalan.broken
			chmod 0755 /usr/local/bin/pantalan.broken
			mv /usr/local/bin/pantalan.broken /usr/local/bin/pantalan
			systemctl start pantalan.service || :`)
		awaitRecovery(t, "failed Dashboard startup", func() bool {
			return n.Run(t, Cmd{Script: `test "$(systemctl show -p ExecMainStatus --value pantalan.service)" = 42`}).Code == 0
		})
		host, port, err := net.SplitHostPort(release.addr)
		if err != nil {
			t.Fatal(err)
		}
		shEnv(t, n, `set -eu
			iptables -I OUTPUT -p tcp -d "$HOST" --dport "$PORT" -j REJECT
			! curl -fsS --max-time 5 "$ASSET"`, "HOST="+host, "PORT="+port, "ASSET="+release.baseURL(goodOrigin)+"/"+tag+"/SHA256SUMS")
		before := localRecoverySource(t, n)
		listed := sh(t, n, `unshare -n /usr/local/sbin/pantalan-recover list`)
		for _, want := range []string{point.ID, point.Release, point.CapturedAt} {
			if !strings.Contains(listed, want) {
				t.Fatalf("offline inventory did not show %s: %s", want, listed)
			}
		}
		shEnv(t, n, `set -eu
			launcher=/usr/local/sbin/pantalan-recover
			printf 'no\n' | unshare -n "$launcher" restore "$ID"
			if unshare -n "$launcher" restore 20000101T000000.000000000Z-v0.0.1 >/run/offline-refusal 2>&1; then exit 1; fi
			grep -q 'clean Node' /run/offline-refusal
			start=$PWD
			cd "$ROOT/$ID"
			cp -p manifest.json /run/offline-original-manifest
			for corruption in contents architecture; do
				case $corruption in
				contents) printf damaged >>manifest.json ;;
				architecture)
					sed -i 's/"arch":"[^"]*"/"arch":"unsupported"/' manifest.json
					sha256sum manifest.json | cut -d' ' -f1 >manifest.sha256 ;;
				esac
				if printf '%s\n' "$ID" | unshare -n "$launcher" restore "$ID" >/run/offline-refusal 2>&1; then exit 1; fi
				grep -q 'clean Node' /run/offline-refusal
				cat /run/offline-original-manifest >manifest.json
				sha256sum manifest.json | cut -d' ' -f1 >manifest.sha256
			done
			cd "$start"
			# Damage the material after the prompt, so the locked validation
			# has to catch a change the first validation did not see.
			mkfifo /run/offline-answer
			unshare -n "$launcher" restore "$ID" </run/offline-answer >/run/offline-refusal 2>&1 &
			pid=$!
			exec 9>/run/offline-answer
			for i in $(seq 1 200); do
				if grep -q 'Type the full point ID' /run/offline-refusal; then break; fi
				sleep .02
			done
			grep -q 'Type the full point ID' /run/offline-refusal
			printf damaged >>"$ROOT/$ID/manifest.json"
			printf '%s\n' "$ID" >&9
			if wait "$pid"; then exit 1; fi
			grep -q 'damaged Local recovery point manifest' /run/offline-refusal
			cat /run/offline-original-manifest >"$ROOT/$ID/manifest.json"`, "ROOT="+pointsDir, "ID="+point.ID)
		if got := localRecoverySource(t, n); got != before {
			t.Fatal("cancellation or invalid recovery changed the installation")
		}
		shEnv(t, n, `set -eu
			rm /usr/local/bin/pantalan
			# An independent SQLite user holds the existing installation-state lock.
			# Kill recovery once systemd refuses normal startup even after a reload.
			exec 8</var/lib/pantalan
			flock -x 8
			printf '%s\n' "$ID" >/run/offline-confirm
			setsid unshare -n /usr/local/sbin/pantalan-recover restore "$ID" </run/offline-confirm 8<&- >/run/offline-interrupted 2>&1 &
			pid=$!
			for i in $(seq 1 500); do
				if test -f "$ROOT/restore-in-progress" && ! systemctl is-active --quiet pantalan.service; then
					kill -KILL "-$pid"
					wait "$pid" || :
					systemctl daemon-reload
					systemctl start pantalan.service || :
					test "$(systemctl show -p ConditionResult --value pantalan.service)" = no
					exit
				fi
				kill -0 "$pid" 2>/dev/null || break
				sleep .05
			done
			cat /run/offline-interrupted >&2
			exit 1`, "ROOT="+pointsDir, "ID="+point.ID)
		shEnv(t, n, `set -eu
			db=/var/lib/pantalan/pantalan.db
			# A mount pins the active DB name and makes its replacement fail
			# after recovery has begun publishing. Retry must finish safely.
			mount --bind "$db" "$db"
			trap 'umount "$db"' EXIT
			if printf '%s\n' "$ID" | unshare -n /usr/local/sbin/pantalan-recover restore "$ID" >/run/offline-refusal 2>&1; then exit 1; fi
			grep -q 'restore var/lib/pantalan/pantalan.db:' /run/offline-refusal
			systemctl start pantalan.service || :
			test "$(systemctl show -p ConditionResult --value pantalan.service)" = no
			# These are from the failed installation and cannot be reused.
			for suffix in -wal -shm -journal; do echo stale >"$db$suffix"; done`, "ID="+point.ID)
		restorePointOverSSH(t, n, point.ID)
		shEnv(t, n, `set -eu
			systemctl is-active --quiet pantalan.service
			test "$(stat -c '%u:%a' /etc/pantalan/automatic-upgrades-suspended)" = 0:644
			grep -Fx "local-recovery: $ID" /etc/pantalan/automatic-upgrades-suspended
			grep -Fx 'Environment=PANTALAN_WORKERS=2' /etc/systemd/system/pantalan.service.d/workers.conf
			test ! -e /etc/systemd/system/pantalan.service.d/newer.conf`, "ID="+point.ID)
		if got := localRecoverySource(t, n); got != source {
			t.Fatal("recovery did not restore the matching binary, environment, service and TLS identity")
		}
		if id, fp := identity(); id != installationID || fp != signingFP {
			t.Fatal("recovery did not restore the installation's signing identity")
		}
		api.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, http.StatusUnauthorized)
		fresh := signIn(t, api.addr, first.Fingerprint, "alice", first.AdminPassword)
		api.request(t, "GET", "/api/v1/sessions/current", nil, fresh, http.StatusOK)
		projects := api.request(t, "GET", "/api/v1/projects", nil, nil, http.StatusOK)
		if !strings.Contains(projects, "Before Upgrade") || strings.Contains(projects, "After Upgrade") {
			t.Fatalf("unexpected restored projects: %s", projects)
		}
		sh(t, n, "systemctl restart pantalan.service")
		api.request(t, "GET", "/api/v1/sessions/current", nil, fresh, http.StatusOK)
		api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Unsafe in Recovery Mode"}, nil, http.StatusConflict)
		if got := sh(t, n, `set -eu
			docker exec offline-ledger redis-cli GET revision
			docker exec offline-ledger cat /data/volume-write
			docker inspect -f '{{.Id}} {{.State.StartedAt}}' offline-ledger`); got != "after\nnewer\n"+writes {
			t.Fatalf("recovery rewound or replaced the workload: %s", got)
		}
	})
}

func restorePointOverSSH(t *testing.T, n Node, id string) {
	t.Helper()
	const command = "unshare -n /usr/local/sbin/pantalan-recover restore "
	if _, ok := n.(*vm); ok {
		r := n.Run(t, Cmd{Script: command + shellQuote(id), Stdin: id + "\n"})
		if r.Code != 0 || !strings.Contains(r.Output(), "Pantalan is in Recovery Mode") {
			t.Fatalf("offline recovery over SSH: exit %d: %s", r.Code, r.Output())
		}
		return
	}
	private, public := adminKey(t, "")
	trustPantalan(t, n, "root", public, false)
	sh(t, n, `install -d /run/sshd && /usr/sbin/sshd -p 2222 -o PermitRootLogin=prohibit-password -o PidFile=/run/offline-sshd.pid`)
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.Dial("tcp", net.JoinHostPort(n.Addr(), "2222"), &ssh.ClientConfig{
		User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // ephemeral disposable fixture
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Stdin = strings.NewReader(id + "\n")
	out, err := s.CombinedOutput(command + shellQuote(id))
	if err != nil || !strings.Contains(string(out), "Pantalan is in Recovery Mode") {
		t.Fatalf("offline recovery over SSH: %v: %s", err, out)
	}
}
