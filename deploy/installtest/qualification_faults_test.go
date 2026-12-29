//go:build installtest

package installtest

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func qualifyInstallerFaults(t *testing.T, d Distro, baseline string) {
	t.Helper()
	n, api, first := installQualificationBaseline(t, d, baseline)
	// Keep the recovery filesystem independent of download space and use a
	// runtime-only service drop-in, outside the installation being recovered.
	r := n.Run(t, Cmd{Script: `set -eu
 apt-get update -qq
 DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sqlite3
 install -d -m 0700 /var/lib/pantalan-recovery
 mount -t tmpfs -o size=256m,mode=0700 tmpfs /var/lib/pantalan-recovery
 install -d /run/systemd/system/pantalan.service.d`, Timeout: 5 * time.Minute})
	if r.Code != 0 {
		t.Fatal("could not provision real SQLite and recovery filesystem in the VM")
	}
	base := release.baseURL(goodOrigin)
	shEnv(t, n, `curl -fsSLo /run/qual-install.sh "$BASE/$TARGET/install.sh"`, "BASE="+base, "TARGET="+tag)
	before := localRecoverySource(t, n)
	r = n.Run(t, Cmd{Script: `unshare -n sh /run/qual-install.sh`, Env: []string{"PANTALAN_RELEASE_BASE_URL=" + base}})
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
	var downloadFailure httpapi.Upgrade
	mustJSON(t, api.request(t, "GET", "/api/v1/upgrade", nil, nil, 200), &downloadFailure)
	if !strings.Contains(downloadFailure.SuspendedReason, "Downloading Pantalan") {
		t.Fatal("download failure did not suspend automatic Upgrades")
	}
	resume(downloadFailure.SuspendedReason)
	prepareVerifiedUpgrade(t, n)

	restore := func() localPoint {
		t.Helper()
		point := assertLocalRecoveryPoint(t, n, baseline, before)
		sh(t, n, `systemctl stop pantalan.service
 rm /run/systemd/system/pantalan.service.d/qual-fault.conf
 rm -f /var/lib/pantalan/.qual-migration-ran
 systemctl daemon-reload`)
		restorePointOverSSH(t, n, point.ID)
		awaitDrillDashboard(t, api)
		assertAdminSignsIn(t, api.addr, installed{AdminUser: "alice", AdminPassword: first.AdminPassword, Fingerprint: first.Fingerprint})
		for _, act := range []string{service.RecoveryReviewAccess, service.RecoveryActivate, service.RecoveryComplete} {
			api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: act}, nil, 204)
		}
		sh(t, n, "systemctl restart pantalan.service")
		awaitDrillDashboard(t, api)
		if api.recovery(t).RecoveryMode || localRecoverySource(t, n) != before {
			t.Fatal("repair did not restore the matching installation")
		}
		resume("local-recovery: " + point.ID)
		return point
	}

	interrupted := n.Run(t, Cmd{Script: `set -eu
 printf '[Service]\nExecStartPre=/bin/sleep infinity\n' >/run/systemd/system/pantalan.service.d/qual-fault.conf
 systemctl daemon-reload
 systemd-run --quiet --unit=qual-install --setenv=PANTALAN_RELEASE_BASE_URL="$BASE" /bin/sh /run/qual-install.sh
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
	retained := restore()
	t.Log("qualification-pass: interrupted-replacement")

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
	for _, fault := range []string{"failed-migration", "dashboard-failure"} {
		sql := "PRAGMA user_version=80;"
		extra := ""
		if fault == "dashboard-failure" {
			sql = "ALTER TABLE installation_backup_verification RENAME TO qual_saved_verification; " + sql
			// sshd already owns this port. The Dashboard must fail after SQLite opens.
			extra = "Environment=PANTALAN_DASHBOARD_ADDR=127.0.0.1:22\n"
		}
		putRecoveryInput(t, n, "/run/qual-prestart", `#!/bin/sh
set -eu
once=/var/lib/pantalan/.qual-migration-ran
[ ! -e "$once" ] || exit 0
: >"$once"
exec sqlite3 /var/lib/pantalan/pantalan.db `+shellQuote(sql)+"\n")
		sh(t, n, "chmod 0755 /run/qual-prestart")
		putRecoveryInput(t, n, "/run/systemd/system/pantalan.service.d/qual-fault.conf", "[Service]\nExecStartPre=/run/qual-prestart\n"+extra)
		sh(t, n, "chmod 0644 /run/systemd/system/pantalan.service.d/qual-fault.conf; systemctl daemon-reload")
		r = (installer{}).run(t, n)
		assertFailedNaming(t, r, "service didn't answer")
		assertQualificationBinary(t, n, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
		if fault == "failed-migration" {
			sh(t, n, `test "$(sqlite3 /var/lib/pantalan/pantalan.db 'PRAGMA user_version')" = 80 && journalctl -u pantalan.service --no-pager -n 100 | grep -q 'apply 0081'`)
		} else {
			sh(t, n, `test "$(sqlite3 /var/lib/pantalan/pantalan.db 'PRAGMA user_version')" -ge 81 && sqlite3 /var/lib/pantalan/pantalan.db 'SELECT id FROM installation_backup_verification' | grep -qx 1 && journalctl -u pantalan.service --no-pager -n 100 | grep -q 'address already in use'`)
		}
		restore()
		t.Log("qualification-pass: " + fault)
	}
}
