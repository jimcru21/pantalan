//go:build installtest

package installtest

import (
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVMRelocatedDataDirUpgradeAndRecovery(t *testing.T) {
	needNewerRelease(t)
	forEachDistro(t, func(t *testing.T, d Distro) {
		for _, source := range []string{"environment-file", "drop-in"} {
			t.Run(source, func(t *testing.T) { relocatedUpgradeAndRecovery(t, d, source) })
		}
	})
}

func relocatedUpgradeAndRecovery(t *testing.T, d Distro, source string) {
	t.Helper()
	const dataDir = "/srv/pantalan relocated"
	env := "PANTALAN_DATA_DIR=" + dataDir
	n := substrate.Boot(t, d, DockerOK)
	r := (installer{}).run(t, n, "--admin-user", "alice", "--no-firewall")
	if r.Code != 0 {
		t.Fatalf("install failed: %s", r.Output())
	}
	first := parseSummary(t, r.Output())
	prepareVerifiedUpgrade(t, n)
	api := drillAPI{
		addr: net.JoinHostPort(n.Addr(), "8443"), client: pinned(first.Fingerprint),
		token: sh(t, n, `sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env`),
	}
	project := func(name string) string {
		t.Helper()
		var p struct{ ID string }
		mustJSON(t, api.request(t, "POST", "/api/v1/projects", map[string]string{"name": name}, nil, 201), &p)
		return "/api/v1/projects/" + p.ID
	}
	shEnv(t, n, `set -eu
systemctl stop pantalan.service
cp -a /var/lib/pantalan "$PANTALAN_DATA_DIR"
install -d /etc/systemd/system/pantalan.service.d
path=/etc/systemd/system/pantalan.service.d/relocated.conf
printf '[Service]\nReadWritePaths="%s"\n' "$PANTALAN_DATA_DIR" >"$path"
case "$SOURCE" in
 environment-file) printf "PANTALAN_DATA_DIR='%s'\n" "$PANTALAN_DATA_DIR" >>/etc/pantalan/pantalan.env;;
 drop-in) printf 'Environment="PANTALAN_DATA_DIR=%s"\n' "$PANTALAN_DATA_DIR" >>"$path";;
esac
systemctl daemon-reload
systemctl start pantalan.service
test "$(pantalan admin show)" = alice`, env, "SOURCE="+source)
	awaitDrillDashboard(t, api)
	before := project("Before relocation Upgrade")
	shEnv(t, n, `pantalan installation-backup revoke-verifier >/dev/null
PANTALAN_DATA_DIR=/var/lib/pantalan pantalan installation-backup require-receipt`, env)
	decoy := sh(t, n, `sha256sum /var/lib/pantalan/pantalan.db /var/lib/pantalan/tls/key.pem`)
	assertFailedNaming(t, (installer{release: newerTag}).run(t, n), "Upgrade deferred", "Register an independent verifier")
	if points := localRecoveryPoints(t, n); len(points) != 0 {
		t.Fatal("the stale default receipt authorized a point")
	}
	if got := sh(t, n, "pantalan version"); got != tag {
		t.Fatalf("the stale default receipt changed the running binary to %s", got)
	}

	// Retrieve a real Backup of the relocated state before signing it off-Node.
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var current domain.InstallationBackupKeys
	mustJSON(t, shEnv(t, n, "pantalan installation-backup-keys status", env), &current)
	kit := shEnv(t, n, "pantalan installation-backup-keys set-recipient"+quoteAll([]string{key.Recipient().String(), current.Revision}), env)
	const backups = "/api/v1/installation-backups"
	var backup domain.InstallationBackup
	mustJSON(t, api.request(t, "POST", backups, httpapi.InstallationBackupRequest{Destination: domain.InstallationBackupLocal}, nil, 201), &backup)
	artifact := api.request(t, "GET", backups+"/"+backup.ID+"/download", nil, nil, 200)
	importVerifiedUpgradeReceipt(t, n, base64.StdEncoding.EncodeToString([]byte(artifact)), kit, key, env)
	shEnv(t, n, `set -eu
mkdir -p "$PANTALAN_DATA_DIR/builds"
printf before >"$PANTALAN_DATA_DIR/builds/sentinel"
docker volume create relocated-workload >/dev/null
printf before >"$(docker volume inspect -f '{{.Mountpoint}}' relocated-workload)/sentinel"`, env)
	unit := sh(t, n, `sha256sum /etc/pantalan/pantalan.env /etc/systemd/system/pantalan.service /etc/systemd/system/pantalan.service.d/relocated.conf`)
	if r := (installer{release: newerTag}).run(t, n); r.Code != 0 {
		t.Fatalf("relocated Upgrade failed: %s", r.Output())
	}
	api.request(t, "GET", before, nil, nil, 200)
	after := project("After relocation Upgrade")
	points := localRecoveryPoints(t, n)
	if len(points) != 1 || points[0].DataDirectory != dataDir || points[0].Release != tag {
		t.Fatalf("unexpected Local recovery point: %+v", points)
	}
	point := points[0]
	shEnv(t, n, `set -eu
printf newer >"$PANTALAN_DATA_DIR/builds/sentinel"
printf newer >"$(docker volume inspect -f '{{.Mountpoint}}' relocated-workload)/sentinel"
test ! -e "$POINT/files/var/lib/pantalan/builds/sentinel"
systemctl stop pantalan.service
rm /usr/local/bin/pantalan /etc/systemd/system/pantalan.service
systemctl daemon-reload`, env, "POINT="+pointsDir+"/"+point.ID)
	if restorePointOverSSH(t, n, point.ID) {
		t.Fatal("Local recovery did not use the saved MFA-capable Release")
	}
	awaitDrillDashboard(t, api)
	if !api.recovery(t).RecoveryMode {
		t.Fatal("restored relocated service did not enter Recovery Mode")
	}
	api.request(t, "GET", before, nil, nil, 200)
	api.request(t, "GET", after, nil, nil, http.StatusNotFound)
	if got := sh(t, n, `sha256sum /etc/pantalan/pantalan.env /etc/systemd/system/pantalan.service /etc/systemd/system/pantalan.service.d/relocated.conf`); got != unit {
		t.Fatal("rollback did not restore the service and configuration files")
	}
	if got := sh(t, n, `sha256sum /var/lib/pantalan/pantalan.db /var/lib/pantalan/tls/key.pem`); got != decoy {
		t.Fatal("rollback changed the default data decoy")
	}
	shEnv(t, n, `set -eu
test "$(cat "$PANTALAN_DATA_DIR/builds/sentinel")" = newer
test "$(cat "$(docker volume inspect -f '{{.Mountpoint}}' relocated-workload)/sentinel")" = newer`, env)
	for _, action := range []string{service.RecoveryReviewAccess, service.RecoveryActivate, service.RecoveryComplete} {
		api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: action}, nil, 204)
	}
	sh(t, n, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, api)
	api.request(t, "POST", "/api/v1/upgrade/automatic/resume", httpapi.ResumeAutomaticUpgrades{Reason: "local-recovery: " + point.ID}, nil, 202)
	awaitRecovery(t, "relocated upgrade runner resumes automatic Upgrades", func() bool {
		return !strings.Contains(api.request(t, "GET", "/api/v1/upgrade", nil, nil, 200), "suspended_reason")
	})
}
