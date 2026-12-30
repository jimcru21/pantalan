//go:build installtest

package installtest

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func qualifyInstallerFaults(t *testing.T, d Distro, baseline string) {
	n, api, first := installQualificationBaseline(t, d, baseline)
	pointUpgradesAtTheFakeRelease(t, n)
	api.request(t, "PUT", "/api/v1/upgrade/automatic", httpapi.AutomaticUpgrades{Automatic: true}, nil, 200)
	base := release.baseURL(goodOrigin)
	shEnv(t, n, `curl -fsSLo /root/qual-install.sh "$BASE/$TARGET/install.sh"`, "BASE="+base, "TARGET="+tag)
	before := localRecoverySource(t, n)
	r := n.Run(t, Cmd{Script: `unshare -n sh /root/qual-install.sh`, Env: []string{"PANTALAN_RELEASE_BASE_URL=" + base}})
	assertFailedNaming(t, r, "Upgrade deferred", "Verification receipt", "Nothing was changed")
	sh(t, n, "test ! -e /etc/pantalan/automatic-upgrades-suspended && test ! -e /etc/pantalan/automatic-upgrades-suspended.attempt")
	prepareVerifiedUpgrade(t, n)
	r = n.Run(t, Cmd{Script: `unshare -n sh /root/qual-install.sh`, Env: []string{"PANTALAN_RELEASE_BASE_URL=" + base}})
	assertFailedNaming(t, r, "couldn't download", "pantalan_"+tag+"_linux_"+nodeArch)
	assertServiceRunning(t, n)
	if localRecoverySource(t, n) != before || len(localRecoveryPoints(t, n)) != 0 {
		t.Fatal("failed binary download changed the installation")
	}
	t.Log("qualification-pass: download-failure")

	resume := func(reason string) {
		t.Helper()
		api.request(t, "POST", "/api/v1/upgrade/automatic/resume", httpapi.ResumeAutomaticUpgrades{Reason: reason}, nil, http.StatusAccepted)
		awaitRecovery(t, "explicit resumption", func() bool {
			var u httpapi.Upgrade
			mustJSON(t, api.request(t, "GET", "/api/v1/upgrade", nil, nil, 200), &u)
			return u.SuspendedReason == "" && !u.ResumePending
		})
	}
	status := func() httpapi.Upgrade {
		t.Helper()
		var u httpapi.Upgrade
		mustJSON(t, api.request(t, "GET", "/api/v1/upgrade", nil, nil, 200), &u)
		return u
	}
	downloadFailure := status()
	if !strings.Contains(downloadFailure.SuspendedReason, "Downloading Pantalan") {
		t.Fatal("download failure did not suspend automatic Upgrades")
	}
	resume(downloadFailure.SuspendedReason)
	shEnv(t, n, `set -eu
 systemd-run --quiet --unit=qual-download --setenv=PANTALAN_RELEASE_BASE_URL="$BASE" /bin/sh /root/qual-install.sh
 for i in $(seq 1 30); do
  if systemd-cgls --no-pager --full --unit=qual-download.service | grep -q 'curl .*/stalled/.*/pantalan_'; then
   test -s /etc/pantalan/automatic-upgrades-suspended.attempt
   systemctl kill --signal=KILL qual-download.service
   exit 0
  fi
  sleep 1
 done
 exit 1`, "BASE="+release.baseURL(stalledOrigin))
	n.Reboot(t)
	awaitDrillDashboard(t, api)
	interruptedDownload := status()
	if !strings.Contains(interruptedDownload.SuspendedReason, "was interrupted") || !interruptedDownload.Automatic ||
		localRecoverySource(t, n) != before || len(localRecoveryPoints(t, n)) != 0 {
		t.Fatal("killing the blocked SSH installer did not preserve the source and suspend retries across reboot")
	}
	resume(interruptedDownload.SuspendedReason)
	t.Log("qualification-pass: interrupted-download")
	// Keep the recovery filesystem independent of download space. Fault
	// drop-ins are runtime-only so they are not saved as operator settings.
	prepareFaults := func() {
		t.Helper()
		r := n.Run(t, Cmd{Script: `set -eu
 apt-get update -qq
 DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sqlite3
 install -d -m 0700 /var/lib/pantalan-recovery
 mount -t tmpfs -o size=256m,mode=0700 tmpfs /var/lib/pantalan-recovery
 install -d /run/systemd/system/pantalan.service.d`, Timeout: 5 * time.Minute})
		if r.Code != 0 {
			t.Fatal("could not provision real SQLite and recovery filesystem in the VM")
		}
	}
	prepareFaults()
	// A recovered Node using the candidate is no longer an Upgrade source.
	// Start its next Upgrade scenario from an independent published installation.
	freshBaseline := func() {
		t.Helper()
		n, api, first = installQualificationBaseline(t, d, baseline)
		pointUpgradesAtTheFakeRelease(t, n)
		api.request(t, "PUT", "/api/v1/upgrade/automatic", httpapi.AutomaticUpgrades{Automatic: true}, nil, 200)
		prepareVerifiedUpgrade(t, n)
		before = localRecoverySource(t, n)
		prepareFaults()
	}
	capture := func() localPoint {
		t.Helper()
		shEnv(t, n, `set -eu
 curl -fsSLo /root/qual-candidate "$BASE/$TARGET/pantalan_${TARGET}_linux_amd64"
 curl -fsSLo /tmp/qual-sums "$BASE/$TARGET/SHA256SUMS"
 hash=$(awk -v asset="pantalan_${TARGET}_linux_amd64" '$2 == asset || $2 == "*" asset {print $1}' /tmp/qual-sums)
 printf '%s  %s\n' "$hash" /root/qual-candidate | sha256sum -c
 chmod 700 /root/qual-candidate
 curl -fsSLo /tmp/qual-source-sums "$BASE/$SOURCE/SHA256SUMS"
 hash=$(awk -v asset="pantalan_${SOURCE}_linux_amd64" '$2 == asset || $2 == "*" asset {print $1}' /tmp/qual-source-sums)
 /root/qual-candidate local-recovery capture "$SOURCE" "$hash"`, "BASE="+base, "SOURCE="+baseline, "TARGET="+tag)
		return assertLocalRecoveryPoint(t, n, baseline, before)
	}
	shEnv(t, n, `set -eu
 setpriv --reuid=pantalan --regid=pantalan --init-groups python3 -c "$WRITER" </dev/null >/tmp/local-recovery-writer.log 2>&1 &
 echo $! >/run/local-recovery-writer.pid
 for i in $(seq 1 200); do
  test ! -f /tmp/local-recovery-writer-ready || exit 0
  sleep .05
 done
 exit 1`, "WRITER="+liveRecoveryWrites)

	restore := func(resumeAfter bool) (localPoint, bool) {
		t.Helper()
		point := assertLocalRecoveryPoint(t, n, baseline, before)
		sh(t, n, `systemctl stop pantalan.service
 rm -f /run/systemd/system/pantalan.service.d/qual-fault.conf
 rm -f /var/lib/pantalan/.qual-migration-ran
 systemctl daemon-reload`)
		usedHelper := restorePointOverSSH(t, n, point.ID)
		assertRestoredLocalRecoverySource(t, n, before, usedHelper)
		awaitDrillDashboard(t, api)
		assertAdminSignsIn(t, n, api.addr, installed{AdminUser: "alice", AdminPassword: first.AdminPassword, Fingerprint: first.Fingerprint})
		for _, act := range []string{service.RecoveryReviewAccess, service.RecoveryActivate, service.RecoveryComplete} {
			api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: act}, nil, 204)
		}
		sh(t, n, "systemctl restart pantalan.service")
		awaitDrillDashboard(t, api)
		if api.recovery(t).RecoveryMode {
			t.Fatal("repair did not finish Recovery Mode")
		}
		if resumeAfter {
			resume("local-recovery: " + point.ID)
		}
		return point, usedHelper
	}

	interrupted := n.Run(t, Cmd{Script: `set -eu
 printf '[Service]\nExecStartPre=/bin/sleep infinity\n' >/run/systemd/system/pantalan.service.d/qual-fault.conf
 systemctl daemon-reload
 systemd-run --quiet --unit=qual-install --setenv=PANTALAN_RELEASE_BASE_URL="$BASE" /bin/sh /root/qual-install.sh
 for i in $(seq 1 240); do
  if [ "$(systemctl show -p SubState --value pantalan.service)" = 'start-pre' ] && [ "$(pantalan version)" = "$TARGET" ]; then
   systemctl kill --signal=KILL qual-install.service
   exit 0
  fi
  sleep 1
 done
 exit 1`, Env: []string{"BASE=" + base, "TARGET=" + tag}, Timeout: 5 * time.Minute})
	if interrupted.Code != 0 {
		t.Fatalf("installer never reached the candidate startup boundary: %s", interrupted.Output())
	}
	assertQualificationBinary(t, n, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
	sh(t, n, "test -s /etc/pantalan/automatic-upgrades-suspended.attempt")
	sh(t, n, `kill "$(cat /run/local-recovery-writer.pid)"`)
	retained, usedHelper := restore(true)
	shEnv(t, n, `python3 -c "$READ_POINT" "$ROOT/$ID/files/var/lib/pantalan/pantalan.db"`,
		"ROOT="+pointsDir, "ID="+retained.ID, "READ_POINT="+readRecoveryWrites)
	t.Log("qualification-pass: interrupted-replacement")
	if usedHelper {
		freshBaseline()
		retained = capture()
	}

	sh(t, n, `set -eu
 path=/var/lib/pantalan-recovery
 fallocate -l "$(df --output=avail -B1 "$path" | tail -1 | tr -d ' ')" "$path/space-filler"`)
	r = (installer{}).run(t, n)
	assertFailedNaming(t, r, "Local recovery point", "no space left on device")
	sh(t, n, "rm /var/lib/pantalan-recovery/space-filler")
	points := localRecoveryPoints(t, n)
	if len(points) != 1 || points[0] != retained || localRecoverySource(t, n) != before {
		t.Fatal("ENOSPC replaced the source or discarded its usable Local recovery point")
	}
	assertServiceRunning(t, n)
	t.Log("qualification-pass: low-space")

	// Migration 0081 is production code embedded in the exact tested binary.
	// Stage a pending 0081 after capture, on this disposable VM only, so the
	// fault cases exercise the migrator even when both Releases know 0081.
	captured := []localPoint{retained}
	for _, fault := range []string{"failed-migration", "dashboard-failure"} {
		t.Log("diagnostic: injecting " + fault)
		sql := "PRAGMA user_version=80;"
		prestart, sqlite, faultSetup := "/bin/sh /run/qual-prestart", "sqlite3", ""
		if fault == "dashboard-failure" {
			sql = "ALTER TABLE installation_backup_verification RENAME TO qual_saved_verification; " + sql
			// Change the EnvironmentFile after capture; it overrides inline Environment.
			prestart, sqlite = "+"+prestart, "runuser -u pantalan -- sqlite3"
			faultSetup = "printf '\\nPANTALAN_DASHBOARD_ADDR=127.0.0.1:22\\n' >>/etc/pantalan/pantalan.env\n"
		}
		putRecoveryInput(t, n, "/run/qual-prestart", `#!/bin/sh
set -eu
once=/var/lib/pantalan/.qual-migration-ran
[ ! -e "$once" ] || exit 0
: >"$once"
`+faultSetup+"exec "+sqlite+" /var/lib/pantalan/pantalan.db "+shellQuote(sql)+"\n")
		sh(t, n, "chmod 0644 /run/qual-prestart")
		putRecoveryInput(t, n, "/run/systemd/system/pantalan.service.d/qual-fault.conf", "[Service]\nExecStartPre="+prestart+"\n")
		sh(t, n, "chmod 0644 /run/systemd/system/pantalan.service.d/qual-fault.conf; systemctl daemon-reload")
		r = (installer{}).run(t, n)
		assertFailedNaming(t, r, "service didn't answer")
		assertQualificationBinary(t, n, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
		if fault == "failed-migration" {
			sh(t, n, `test "$(sqlite3 /var/lib/pantalan/pantalan.db 'PRAGMA user_version')" = 80 && journalctl -u pantalan.service --no-pager -n 100 | grep -q 'apply 0081'`)
		} else {
			sh(t, n, `test "$(sqlite3 /var/lib/pantalan/pantalan.db 'PRAGMA user_version')" -ge 81 && sqlite3 /var/lib/pantalan/pantalan.db 'SELECT id FROM installation_backup_verification' | grep -qx 1 && journalctl -u pantalan.service --no-pager -n 100 | grep -q 'address already in use'`)
		}
		point, usedHelper := restore(true)
		captured = append(captured, point)
		t.Log("qualification-pass: " + fault)
		if usedHelper {
			freshBaseline()
		}
	}
	if usedHelper {
		captured = []localPoint{capture(), capture(), capture()}
	}
	points = localRecoveryPoints(t, n)
	if len(points) != 2 || points[0] != captured[2] || points[1] != captured[1] ||
		strings.Contains(sh(t, n, "ls "+pointsDir), captured[0].ID) {
		t.Fatal("exact-asset captures did not retain only the newest two complete points")
	}
	t.Log("qualification-pass: live-capture-retention")

	awaitUpgrade := func(entry string) {
		t.Helper()
		awaitRecovery(t, entry+" Upgrade", func() bool {
			code, body := apiStatusOnNode(t, n)
			var u httpapi.Upgrade
			return code == http.StatusOK && json.Unmarshal([]byte(body), &u) == nil &&
				u.Running == tag && u.LastUpgrade != nil && u.LastUpgrade.OK && u.LastUpgrade.From == baseline && u.LastUpgrade.To == tag
		})
		assertQualificationBinary(t, n, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
	}
	api.request(t, "POST", "/api/v1/upgrade/check", nil, nil, http.StatusOK)
	api.request(t, "POST", "/api/v1/upgrade", map[string]string{"release": tag}, nil, http.StatusAccepted)
	awaitUpgrade("API")
	t.Log("qualification-pass: api-upgrade")
	point, usedHelper := restore(false)
	reason := "local-recovery: " + point.ID
	restoredRelease := baseline
	if usedHelper {
		restoredRelease = tag
	}
	sh(t, n, `printf '[Service]\nEnvironment=PANTALAN_RELEASE_CHECK_TEST_INTERVAL=2s\n' >/run/systemd/system/pantalan.service.d/qual-timer.conf
 systemctl daemon-reload && systemctl restart pantalan.service`)
	awaitDrillDashboard(t, api)
	awaitRecovery(t, "daily scheduler checks Releases while suspended", func() bool {
		u := status()
		return u.CheckedAt != nil && u.Latest == tag && u.Running == restoredRelease && u.State == "idle" &&
			u.Automatic && u.SuspendedReason == reason
	})
	sh(t, n, "test ! -e /var/lib/pantalan/upgrade-request")
	assertRestoredLocalRecoverySource(t, n, before, usedHelper)
	resume(reason)
	if usedHelper {
		// The recovered Node already runs the candidate. Exercise the
		// automatic Upgrade itself on a separate published baseline.
		freshBaseline()
		sh(t, n, `printf '[Service]\nEnvironment=PANTALAN_RELEASE_CHECK_TEST_INTERVAL=2s\n' >/run/systemd/system/pantalan.service.d/qual-timer.conf
 systemctl daemon-reload && systemctl restart pantalan.service`)
	}
	awaitUpgrade("automatic")
	t.Log("qualification-pass: automatic-upgrade")
}
