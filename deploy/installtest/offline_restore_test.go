//go:build installtest

package installtest

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
	"golang.org/x/crypto/ssh"
)

func TestVMLocalRecoveryRestoreOffline(t *testing.T) {
	needNewerRelease(t)
	forEachDistro(t, func(t *testing.T, d Distro) {
		variant := DockerOK
		if _, ok := substrate.(*vms); ok {
			variant = Bare
		}
		runOfflineRecoveryDrill(t, d, variant, tag, newerTag)
	})
}

func runOfflineRecoveryDrill(t *testing.T, d Distro, variant Variant, from, to string) {
	n := substrate.Boot(t, d, variant)
	r := (installer{release: from}).run(t, n, "--admin-user", "alice", "--no-firewall")
	if r.Code != 0 {
		t.Fatalf("install exited %d", r.Code)
	}
	first := parseSummary(t, r.Output())
	sh(t, n, `set -eu
			test "$(stat -c '%u:%a' /usr/local/sbin/pantalan-recover)" = 0:700
			unshare -n /usr/local/sbin/pantalan-recover list | grep -q 'clean Node'
			install -d /etc/systemd/system/pantalan.service.d
			printf '[Service]\nEnvironment=PANTALAN_WORKERS=2\n' >/etc/systemd/system/pantalan.service.d/workers.conf
			systemctl daemon-reload`)
	api := drillAPI{
		addr: net.JoinHostPort(n.Addr(), "8443"), client: pinned(first.Fingerprint),
		token: sh(t, n, `sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env`),
	}
	sh(t, n, `if pantalan admin 2>&1 | grep -q '^  enrollment-code '; then
		pantalan admin enrollment-code >/dev/null
	fi`)
	oldSession, recoveryCodes := installerSignIn(t, n, api.client, api.addr, "alice", first.AdminPassword)
	api.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, http.StatusOK)
	var project struct{ ID string }
	mustJSON(t, api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Before Upgrade"}, nil, http.StatusCreated), &project)
	api.request(t, "PUT", "/api/v1/upgrade/automatic", httpapi.AutomaticUpgrades{Automatic: true}, nil, http.StatusOK)
	control := appNode{Node: n, token: api.token}
	add := func(role string) (Node, string) {
		t.Helper()
		remote := substrate.Boot(t, d, variant)
		trustPantalan(t, remote, "root", control.publicKey(t), false)
		if _, state := control.addNode(t, remote, role, "root", ""); state != "ready" {
			t.Fatalf("add %s Node = %q", role, state)
		}
		for _, row := range control.addedNodes(t) {
			if row["address"] == remote.Addr() {
				return remote, row["id"].(string)
			}
		}
		t.Fatalf("missing registration for the %s Node", role)
		return nil, ""
	}
	build, buildID := add("build")
	unavailable, unavailableID := add("app")
	var ledger struct{ ID, State string }
	persistent := true
	ledgerPassword := "Drill" + randomHex(12)
	mustJSON(t, api.request(t, "POST", "/api/v1/databases", httpapi.DatabaseSettings{
		ProjectID: project.ID, NodeID: unavailableID, Name: "remote-ledger", Engine: "redis", Version: "8.4", Password: ledgerPassword, Persistence: &persistent,
	}, nil, http.StatusCreated), &ledger)
	ledgerPath := "/api/v1/databases/" + ledger.ID
	awaitRecovery(t, "remote ledger running", func() bool {
		mustJSON(t, api.request(t, "GET", ledgerPath, nil, nil, http.StatusOK), &ledger)
		return ledger.State == "running"
	})
	ledgerState := func() string {
		return sh(t, unavailable, "docker inspect -f '{{.Id}} {{.State.StartedAt}}' "+shellQuote(domain.DatabaseContainerPrefix+ledger.ID))
	}
	ledgerBefore := ledgerState()
	ledgerRedis := func(command string) string {
		t.Helper()
		return shEnv(t, unavailable, "docker exec -e REDISCLI_AUTH "+shellQuote(domain.DatabaseContainerPrefix+ledger.ID)+" redis-cli --raw "+command,
			"REDISCLI_AUTH="+ledgerPassword)
	}
	if ledgerRedis("SET revision before") != "OK" {
		t.Fatal("could not seed the managed ledger")
	}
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
	assertFailedNaming(t, (installer{release: to, origin: corruptOrigin}).run(t, n), "checksum mismatch")
	var failed httpapi.Upgrade
	mustJSON(t, api.request(t, "GET", "/api/v1/upgrade", nil, nil, http.StatusOK), &failed)
	if !failed.Automatic || !strings.Contains(failed.SuspendedReason, "failed during Downloading Pantalan") {
		t.Fatalf("direct SSH Upgrade did not suspend automatic Upgrades: %+v", failed)
	}
	t.Log("qualification-pass: checksum-failure")
	unavailableRelease := to
	if len(recoveryCodes) == 0 {
		// For a password-only point the retained controller stays newer.
		// Keep one agent on the source Release to exercise reconciliation.
		unavailableRelease = from
		sh(t, unavailable, "systemctl stop pantalan-agent.service")
	}
	if r := (installer{release: to}).run(t, n); r.Code != 0 {
		t.Fatalf("Upgrade exited %d", r.Code)
	}
	point := assertLocalRecoveryPoint(t, n, from, source)
	if len(recoveryCodes) != 0 {
		installerRecoveryCode(t, api.client, api.addr, first.AdminPassword, recoveryCodes[0], http.StatusOK)
		installerRecoveryCode(t, api.client, api.addr, first.AdminPassword, recoveryCodes[0], http.StatusBadRequest)
	}
	awaitRecovery(t, "Build Node agent upgraded", func() bool { return sh(t, build, "pantalan version") == to })
	awaitRecovery(t, "App Node agent reaches its fixture Release", func() bool {
		return sh(t, unavailable, "pantalan version") == unavailableRelease
	})
	sh(t, unavailable, "systemctl stop pantalan-agent.service")
	if ledgerRedis("SET revision newer") != "OK" {
		t.Fatal("could not advance the managed ledger after Upgrade")
	}
	postUpgradePassword := sh(t, n, "pantalan admin reset-password")
	postUpgradeSession := signIn(t, n, api.addr, first.Fingerprint, "alice", postUpgradePassword)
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
			curl -fsSLo /run/offline-target-install.sh "$TARGET_INSTALLER"
			iptables -I OUTPUT -p tcp -d "$HOST" --dport "$PORT" -j REJECT
			! curl -fsS --max-time 5 "$ASSET"`, "HOST="+host, "PORT="+port,
		"ASSET="+release.baseURL(goodOrigin)+"/"+from+"/SHA256SUMS",
		"TARGET_INSTALLER="+release.baseURL(goodOrigin)+"/"+to+"/install.sh")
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
	t.Log("qualification-pass: missing-corrupt-points")
	shEnv(t, n, `set -eu
			rm /usr/local/bin/pantalan
			# An independent SQLite user holds the existing installation-state lock.
			# Wait for recovery to stop the unit, not for a crash-loop restart delay.
			exec 8</var/lib/pantalan
			flock -x 8
			printf '%s\n' "$ID" >/run/offline-confirm
			setsid unshare -n /usr/local/sbin/pantalan-recover restore "$ID" </run/offline-confirm 8<&- >/run/offline-interrupted 2>&1 &
			pid=$!
			for i in $(seq 1 500); do
				if test -f "$ROOT/restore-in-progress" &&
				   test "$(systemctl show -p ActiveState --value pantalan.service)" = inactive; then
					kill -KILL "-$pid"
					wait "$pid" || :
					systemctl daemon-reload
					systemctl start pantalan.service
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
	usedHelper := restorePointOverSSH(t, n, point.ID)
	assertRestoredLocalRecoverySource(t, n, source, usedHelper)
	if usedHelper {
		from = to
	}
	awaitDrillDashboard(t, api)
	t.Log("qualification-pass: interrupted-recovery")
	shEnv(t, n, `set -eu
			systemctl is-active --quiet pantalan.service
			test "$(stat -c '%u:%a' /etc/pantalan/automatic-upgrades-suspended)" = 0:644
			grep -Fx "local-recovery: $ID" /etc/pantalan/automatic-upgrades-suspended
			grep -Fx 'Environment=PANTALAN_WORKERS=2' /etc/systemd/system/pantalan.service.d/workers.conf
			test ! -e /etc/systemd/system/pantalan.service.d/newer.conf`, "ID="+point.ID)
	if id, fp := identity(); id != installationID || fp != signingFP {
		t.Fatal("recovery did not restore the installation's signing identity")
	}
	api.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, http.StatusUnauthorized)
	api.request(t, "GET", "/api/v1/sessions/current", nil, postUpgradeSession, http.StatusUnauthorized)
	sh(t, n, `set -eu
		install -m 0600 -o pantalan -g pantalan /dev/null /var/lib/pantalan/admin-mfa.key
		pantalan admin reset-mfa >/dev/null
		test ! -e /var/lib/pantalan/admin-mfa.key`)
	fresh := assertRestoredAdminReenrolls(t, n, n, api.client, api.addr, first.AdminPassword, recoveryCodes)
	api.request(t, "GET", "/api/v1/sessions/current", nil, fresh, http.StatusOK)
	projects := api.request(t, "GET", "/api/v1/projects", nil, nil, http.StatusOK)
	if !strings.Contains(projects, "Before Upgrade") || strings.Contains(projects, "After Upgrade") {
		t.Fatalf("unexpected restored projects: %s", projects)
	}
	sh(t, n, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, api)
	api.request(t, "GET", "/api/v1/sessions/current", nil, fresh, http.StatusOK)
	api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Unsafe in Recovery Mode"}, nil, http.StatusConflict)
	if got := sh(t, n, `set -eu
			docker exec offline-ledger redis-cli GET revision
			docker exec offline-ledger cat /data/volume-write
			docker inspect -f '{{.Id}} {{.State.StartedAt}}' offline-ledger`); got != "after\nnewer\n"+writes {
		t.Fatalf("recovery rewound or replaced the workload: %s", got)
	}
	decision := func(action, id, token string, want int) {
		t.Helper()
		api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{
			Action: action, ID: id, Token: token,
			CredentialsReviewed: action == service.RecoveryAdoptDatabase,
		}, fresh, want)
	}
	node := func(id string) service.RecoveryNodeInspection {
		t.Helper()
		for _, state := range api.checklist(t).Inventory.Nodes {
			if state.NodeID == id {
				return state
			}
		}
		t.Fatalf("lost Node registration %s", id)
		return service.RecoveryNodeInspection{}
	}
	t.Log("qualification-pass: offline-ssh")
	awaitRecovery(t, "mixed Node report", func() bool {
		return node(buildID).AgentRelease == to && node(unavailableID).Status == service.RecoveryUnreachable
	})
	decision(service.RecoveryActivate, "", "", http.StatusConflict)
	decision(service.RecoveryReviewAccess, "", "", http.StatusNoContent)
	decision(service.RecoveryActivate, "", "", http.StatusNoContent)
	decision(service.RecoveryReconcileNodeAgent, buildID, to, http.StatusNoContent)
	awaitRecovery(t, "Build Node back on restored Release", func() bool { return node(buildID).AgentRelease == from })
	decision(service.RecoveryAcknowledgeNode, unavailableID, "", http.StatusNoContent)
	decision(service.RecoveryComplete, "", "", http.StatusNoContent)
	sh(t, n, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, api)
	if s := api.checklist(t).State; !s.PartiallyComplete || s.Complete || s.Resolution(domain.RecoveryNodePrefix, unavailableID) != service.RecoveryAcknowledged {
		t.Fatalf("unavailable Node acknowledgement was not durable: %+v", s)
	}
	api.request(t, "POST", ledgerPath+"/backups", nil, fresh, http.StatusConflict)
	reason := "local-recovery: " + point.ID
	resume := httpapi.ResumeAutomaticUpgrades{Reason: reason}
	api.request(t, "POST", "/api/v1/upgrade/automatic/resume", resume, fresh, http.StatusConflict)
	sh(t, unavailable, "systemctl start pantalan-agent.service")
	awaitRecovery(t, "acknowledged Node reconnects", func() bool {
		return node(unavailableID).AgentRelease == unavailableRelease
	})
	decision(service.RecoveryReconcileNodeAgent, unavailableID, unavailableRelease, http.StatusNoContent)
	awaitRecovery(t, "App Node back on restored Release", func() bool {
		state := node(unavailableID)
		return state.AgentRelease == from && state.Status == service.RecoveryAvailable
	})
	if ledgerState() != ledgerBefore || ledgerRedis("GET revision") != "newer" {
		t.Fatal("Node agent reconciliation replaced or rewound the surviving Database")
	}
	decision(service.RecoveryAdoptDatabase, ledger.ID, strings.Fields(ledgerBefore)[0], http.StatusConflict)
	decision(service.RecoveryReconcileNodeAgent, unavailableID, from, http.StatusNoContent)
	olderPassword := ledgerPassword
	newPassword := "Drill" + randomHex(12)
	if ledgerRedis("CONFIG SET requirepass "+newPassword) != "OK" {
		t.Fatal("could not rotate the observed Redis password independently")
	}
	ledgerPassword = newPassword
	for _, database := range api.checklist(t).Inventory.Databases {
		if database.DatabaseID == ledger.ID {
			if database.CredentialStatus != "rejected" {
				t.Fatalf("rotated Redis credential evidence = %q", database.CredentialStatus)
			}
			break
		}
	}
	decision(service.RecoveryAdoptDatabase, ledger.ID, strings.Fields(ledgerBefore)[0], http.StatusConflict)
	if ledgerRedis("CONFIG SET requirepass "+olderPassword) != "OK" {
		t.Fatal("could not reconcile the live Redis password")
	}
	ledgerPassword = olderPassword
	decision(service.RecoveryAdoptDatabase, ledger.ID, strings.Fields(ledgerBefore)[0], http.StatusNoContent)
	decision(service.RecoveryComplete, "", "", http.StatusNoContent)
	if !api.checklist(t).State.Complete {
		t.Fatal("all reviewed resources did not complete recovery")
	}
	t.Log("qualification-pass: mixed-agents")
	t.Log("qualification-pass: delayed-rollback")
	sh(t, n, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, api)
	status := func() httpapi.Upgrade {
		t.Helper()
		var u httpapi.Upgrade
		mustJSON(t, api.request(t, "GET", "/api/v1/upgrade", nil, fresh, http.StatusOK), &u)
		return u
	}
	if u := status(); u.RecoveryMode || !u.Automatic || u.SuspendedReason != reason {
		t.Fatalf("normal startup did not preserve the saved setting and exact suspension: %+v", u)
	}
	attempt := n.Run(t, Cmd{Script: "sh /run/offline-target-install.sh", Env: []string{
		"PANTALAN_AUTOMATIC_UPGRADE=1", "PANTALAN_RELEASE_BASE_URL=" + release.baseURL(goodOrigin),
	}})
	if attempt.Code != 44 || !strings.Contains(attempt.Output(), "Automatic Upgrades are suspended") || status().SuspendedReason != reason {
		t.Fatal("automatic retry did not defer before download while suspended")
	}
	notifications := api.request(t, "GET", "/api/v1/notifications", nil, fresh, http.StatusOK)
	if !strings.Contains(notifications, reason) {
		t.Fatalf("suspension Notification missing after recovery: %s", notifications)
	}
	api.request(t, "POST", "/api/v1/upgrade/automatic/resume", resume, fresh, http.StatusAccepted)
	awaitRecovery(t, "root runner clears the suspension after explicit resumption", func() bool {
		u := status()
		return u.Automatic && u.SuspendedReason == "" && !u.ResumePending
	})
	sh(t, n, "test ! -e /etc/pantalan/automatic-upgrades-suspended && test ! -e /var/lib/pantalan/upgrade-request")
	t.Log("qualification-pass: retry-suspension")
}

func restorePointOverSSH(t *testing.T, n Node, id string) bool {
	t.Helper()
	const command = "unshare -n /usr/local/sbin/pantalan-recover restore "
	usedHelper := func(out string) bool {
		t.Helper()
		if !strings.Contains(out, "Pantalan is in Recovery Mode") {
			t.Fatalf("offline recovery did not enter Recovery Mode: %s", out)
		}
		return strings.Contains(out, "Using locally retained Release ")
	}
	if _, ok := n.(*vm); ok {
		r := n.Run(t, Cmd{Script: command + shellQuote(id), Stdin: id + "\n"})
		if r.Code != 0 {
			t.Fatalf("offline recovery over SSH: exit %d: %s", r.Code, r.Output())
		}
		return usedHelper(r.Output())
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
	if err != nil {
		t.Fatalf("offline recovery over SSH: %v: %s", err, out)
	}
	return usedHelper(string(out))
}
