//go:build installtest

package installtest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const pointsDir = "/var/lib/pantalan-recovery"

// Check the bytes the operator would put back, not the capture algorithm.
func localRecoverySource(t *testing.T, n Node) string {
	t.Helper()
	return sh(t, n, `sha256sum /usr/local/bin/pantalan /etc/pantalan/pantalan.env /etc/systemd/system/pantalan.service /var/lib/pantalan/tls/key.pem`)
}

func assertRestoredLocalRecoverySource(t *testing.T, n Node, before string, usedHelper bool) {
	t.Helper()
	got := localRecoverySource(t, n)
	if usedHelper {
		sh(t, n, "cmp /usr/local/bin/pantalan /usr/local/sbin/pantalan-recover")
		_, got, _ = strings.Cut(got, "\n")
		_, before, _ = strings.Cut(before, "\n")
	}
	if got != before {
		t.Fatal("recovery did not restore the matching installation files")
	}
}

type localPoint struct {
	ID, Release, CapturedAt, DataDirectory string
}

func localRecoveryPoints(t *testing.T, n Node) []localPoint {
	t.Helper()
	var points []localPoint
	out := sh(t, n, `pantalan local-recovery list`)
	if err := json.Unmarshal([]byte(out), &points); err != nil {
		t.Fatalf("list Local recovery points: %v", err)
	}
	return points
}

func assertLocalRecoveryPoint(t *testing.T, n Node, from, source string) localPoint {
	t.Helper()
	points := localRecoveryPoints(t, n)
	if len(points) == 0 || points[0].Release != from || points[0].CapturedAt == "" {
		t.Fatalf("expected latest Local recovery point from %s; got %+v", from, points)
	}
	id := points[0].ID
	shEnv(t, n, `set -eu
		pantalan local-recovery validate "$ID" >/dev/null
		test "$(stat -c '%u:%a' "$ROOT" "$ROOT/$ID")" = "$(printf '0:700\n0:700')"
		! setpriv --reuid=65534 --regid=65534 --clear-groups test -r "$ROOT/$ID/manifest.json"
		cd "$ROOT/$ID/files"
		test "$(./usr/local/bin/pantalan version)" = "$FROM"
		test "$(PANTALAN_DATA_DIR="$PWD/var/lib/pantalan" ./usr/local/bin/pantalan admin show)" = alice
		test ! -e var/lib/pantalan/admin-mfa.key
		test ! -e var/lib/pantalan/pantalan.db-wal
		test ! -e var/lib/pantalan/pantalan.db-shm
		test "$(sha256sum usr/local/bin/pantalan etc/pantalan/pantalan.env etc/systemd/system/pantalan.service var/lib/pantalan/tls/key.pem | sed 's|  |  /|')" = "$SUMS"`, "ROOT="+pointsDir, "ID="+id, "FROM="+from, "SUMS="+source)
	return points[0]
}

// Opt in to extra fixture Releases to exercise three separate publications
// and retention in one disposable installation, with no build stubs for Go.
func TestVMLocalRecoveryCapture(t *testing.T) {
	if os.Getenv("INSTALLTEST_LOCAL_RECOVERY") != "1" || len(captureTags) != 4 {
		t.Skip("requires the extra INSTALLTEST_LOCAL_RECOVERY fixture Releases")
	}
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, Bare)
		r := installer{}.run(t, n, "--admin-user", "alice", "--no-firewall")
		if r.Code != 0 {
			t.Fatal("fresh install failed")
		}
		before := localRecoverySource(t, n)
		sh(t, n, `install -d -m 0700 /var/lib/pantalan-recovery
			mount -t tmpfs -o size=512m,mode=0700 tmpfs /var/lib/pantalan-recovery
			printf retained >/var/lib/pantalan/workload-sentinel
			install -d /etc/systemd/system/pantalan.service.d
			printf '[Service]\nEnvironment=PANTALAN_WORKERS=2\n' >/etc/systemd/system/pantalan.service.d/local.conf
			systemctl daemon-reload`)
		sh(t, n, `command -v python3 >/dev/null || apt-get -y install python3`)
		shEnv(t, n, `set -eu
			# Pin a read transaction before any of the test writes, so
			# even a busy service checkpoint cannot flush these commits.
			setpriv --reuid=pantalan --regid=pantalan --init-groups python3 -c "$WRITER" </dev/null >/tmp/local-recovery-writer.log 2>&1 &
			echo $! >/run/local-recovery-writer.pid
			for i in $(seq 1 200); do
				test ! -f /tmp/local-recovery-writer-ready || exit 0
				sleep .05
			done
			cat /tmp/local-recovery-writer.log >&2
			exit 1`, "WRITER="+liveRecoveryWrites)
		from := tag
		var captured []localPoint
		for i, to := range captureTags[1:] {
			prepareVerifiedUpgrade(t, n)
			if i == 0 {
				interruptLocalRecoveryCapture(t, n, to)
				if points := localRecoveryPoints(t, n); len(points) != 0 {
					t.Fatalf("interrupted capture became usable: %+v", points)
				}
				assertServiceRunning(t, n)
				assertFailedNaming(t, installer{origin: corruptOrigin, release: to}.run(t, n), "checksum mismatch")
				if got := localRecoverySource(t, n); got != before {
					t.Fatal("an interrupted capture or invalid download changed the old installation")
				}
			}
			if i == 2 {
				sh(t, n, `cp -p /usr/local/bin/pantalan /run/local-recovery-old-binary
					cp -p /run/local-recovery-old-binary /usr/local/bin/pantalan.changed
					printf changed >>/usr/local/bin/pantalan.changed
					mv /usr/local/bin/pantalan.changed /usr/local/bin/pantalan`)
				assertFailedNaming(t, installer{release: to}.run(t, n), "does not match the published", "Local recovery point")
				sh(t, n, `install -m 0755 /run/local-recovery-old-binary /usr/local/bin/pantalan.previous
					mv /usr/local/bin/pantalan.previous /usr/local/bin/pantalan`)
				// Use real ENOSPC on the point filesystem, with both prior
				// points on that very filesystem and the download still possible.
				sh(t, n, `fallocate -l "$(df --output=avail -B1 /var/lib/pantalan-recovery | tail -1 | tr -d ' ')" /var/lib/pantalan-recovery/space-filler`)
				r = installer{release: to}.run(t, n)
				assertFailedNaming(t, r, "Local recovery point", "no space left on device")
				assertServiceRunning(t, n)
				if points := localRecoveryPoints(t, n); len(points) != 2 || points[0] != captured[1] || points[1] != captured[0] {
					t.Fatalf("low space changed usable Local recovery points: %+v", points)
				}
				sh(t, n, `rm /var/lib/pantalan-recovery/space-filler`)
			}
			r = installer{release: to}.run(t, n)
			if r.Code != 0 {
				t.Fatalf("Upgrade from %s to %s failed", from, to)
			}
			p := assertLocalRecoveryPoint(t, n, from, before)
			if i == 0 {
				shEnv(t, n, `set -eu
					kill "$(cat /run/local-recovery-writer.pid)"
					python3 -c "$READ_POINT" "$ROOT/$ID/files/var/lib/pantalan/pantalan.db"
					test -z "$(find /var/lib/pantalan -maxdepth 1 -name 'pantalan.db.bak-*' -print -quit)"`,
					"ROOT="+pointsDir, "ID="+p.ID, "READ_POINT="+readRecoveryWrites)
			}
			shEnv(t, n, `set -eu
				cd "$ROOT/$ID/files"
				cmp /etc/systemd/system/pantalan.service.d/local.conf etc/systemd/system/pantalan.service.d/local.conf
				test ! -e var/lib/pantalan/workload-sentinel
				test "$(cat /var/lib/pantalan/workload-sentinel)" = retained`, "ROOT="+pointsDir, "ID="+p.ID)
			captured = append(captured, p)
			from, before = to, localRecoverySource(t, n)
		}
		points := localRecoveryPoints(t, n)
		if len(points) != 2 || points[0] != captured[2] || points[1] != captured[1] || strings.Contains(sh(t, n, "ls "+pointsDir), captured[0].ID) {
			t.Fatalf("expected only the two newest completed points; got %+v", points)
		}
		shEnv(t, n, `printf ' ' >>"$ROOT/$ID/manifest.json"`, "ROOT="+pointsDir, "ID="+points[0].ID)
		if points := localRecoveryPoints(t, n); len(points) != 1 || points[0] != captured[1] {
			t.Fatalf("inventory offered a damaged Local recovery point: %+v", points)
		}
		shEnv(t, n, `printf damaged >>"$ROOT/$ID/files/etc/pantalan/pantalan.env"`, "ROOT="+pointsDir, "ID="+points[1].ID)
		if points := localRecoveryPoints(t, n); len(points) != 0 {
			t.Fatalf("inventory offered a Local recovery point with a damaged payload: %+v", points)
		}
	})
}

const liveRecoveryWrites = `
import itertools, pathlib, sqlite3, time
path = "/var/lib/pantalan/pantalan.db"
reader = sqlite3.connect(path)
reader.execute("begin")
reader.execute("select count(*) from sqlite_schema").fetchone()
writer = sqlite3.connect(path)
writer.execute("pragma wal_autocheckpoint=0")
writer.execute("create table recovery_test_write (seq integer, payload blob)")
writer.execute("insert into recovery_test_write values (0, zeroblob(32 * 1024 * 1024))")
writer.commit()
pathlib.Path("/tmp/local-recovery-writer-ready").touch()
for i in itertools.count(1):
    writer.execute("insert into recovery_test_write values (?, 'committed')", (i,))
    writer.commit()
    time.sleep(.025)
`

const readRecoveryWrites = `
import sqlite3, sys
db = sqlite3.connect("file:" + sys.argv[1] + "?mode=ro", uri=True)
assert db.execute("select length(payload) from recovery_test_write where seq = 0").fetchone() == (32 * 1024 * 1024,)
assert db.execute("select max(seq) from recovery_test_write where payload = 'committed'").fetchone()[0] > 0
`

func interruptLocalRecoveryCapture(t *testing.T, n Node, to string) {
	t.Helper()
	shEnv(t, n, `set -eu
		curl -fsSLo /run/local-recovery-test-installer "$PANTALAN_RELEASE_BASE_URL/$TARGET/install.sh"
		setsid sh /run/local-recovery-test-installer >/tmp/interrupted-local-recovery.log 2>&1 &
		pid=$!
		for i in $(seq 1 3000); do
			for dir in "$ROOT"/.capture-*; do
				if [ -d "$dir" ]; then
					kill -KILL "-$pid"
					wait "$pid" || :
					test "$(stat -c '%u:%a' "$dir")" = 0:700
					exit 0
				fi
			done
			kill -0 "$pid" 2>/dev/null || break
			sleep .01
		done
		cat /tmp/interrupted-local-recovery.log >&2
		exit 1`,
		"ROOT="+pointsDir, "TARGET="+to, "PANTALAN_RELEASE_BASE_URL="+release.baseURL(goodOrigin))
}
