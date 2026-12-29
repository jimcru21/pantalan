//go:build installtest

package installtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// An Upgrade from the Dashboard (ADR 0013): the service writes the Release
// to the request file, the installer's path unit starts
// pantalan-upgrade.service, which runs `pantalan upgrade` as root, and that
// runs the new Release's installer and leaves its result.

const upgradeRequest = "/var/lib/pantalan/upgrade-request"

// upgradeResult is the result file the root runner leaves.
type upgradeResult struct {
	From, To, Error, Step, Log string
	OK                         bool
}

// pointUpgradesAtTheFakeRelease has the service find the fake release's
// newest as the latest Release, and the root runner download from it.
func pointUpgradesAtTheFakeRelease(t *testing.T, n Node) {
	t.Helper()
	shEnv(t, n, `set -e
		install -d /etc/systemd/system/pantalan.service.d /etc/systemd/system/pantalan-upgrade.service.d
		printf '[Service]\nEnvironment=PANTALAN_RELEASES_API_URL=%s\n' "$API" >/etc/systemd/system/pantalan.service.d/releases.conf
		printf '[Service]\nEnvironment=PANTALAN_RELEASE_BASE_URL=%s\n' "$BASE" >/etc/systemd/system/pantalan-upgrade.service.d/release.conf
		systemctl daemon-reload
		systemctl restart pantalan
		for i in $(seq 30); do curl -ksf -o /dev/null https://127.0.0.1:8443/healthz && exit 0; sleep 1; done
		exit 1`, "API="+release.apiURL(), "BASE="+release.baseURL(goodOrigin))
}

// api calls the API with the Admin Token, on the Node itself, and returns
// the status and body; status 0 when the Dashboard doesn't answer.
func api(t *testing.T, n Node, method, path string) (int, string) {
	t.Helper()
	r := n.Run(t, Cmd{
		Script: `tok=$(sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env)
		curl -ksS -X "$METHOD" -H "Authorization: Bearer $tok" -w '\n%{http_code}' "https://127.0.0.1:8443$URL_PATH"`,
		Env: []string{"METHOD=" + method, "URL_PATH=" + path},
	})
	if r.Code != 0 {
		return 0, r.Output()
	}
	i := strings.LastIndex(r.Stdout, "\n")
	status, _ := strconv.Atoi(r.Stdout[i+1:])
	return status, r.Stdout[:i]
}

// shEnv runs script on n with env, failing the test unless it exits 0, and
// returns its trimmed stdout.
func shEnv(t *testing.T, n Node, script string, env ...string) string {
	t.Helper()
	r := n.Run(t, Cmd{Script: script, Env: env})
	if r.Code != 0 {
		t.Fatalf("%s: exited %d:\n%s", script, r.Code, r.Output())
	}
	return strings.TrimSpace(r.Stdout)
}

// Create and retrieve a manual copy. Only the public verifier key and signed
// receipt go back to Pantalan; verification runs here, not on the Node.
func prepareVerifiedUpgrade(t *testing.T, n Node) {
	t.Helper()
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var current domain.InstallationBackupKeys
	if err := json.Unmarshal([]byte(sh(t, n, "pantalan installation-backup-keys status")), &current); err != nil {
		t.Fatal(err)
	}
	kit := sh(t, n, "pantalan installation-backup-keys set-recipient"+quoteAll([]string{key.Recipient().String(), current.Revision}))
	copy := sh(t, n, `set -e
		path=/var/lib/pantalan/upgrade-verification.backup
		trap 'rm -f "$path"' EXIT
		pantalan installation-backup create "$path" >/dev/null
		base64 -w0 "$path"`)
	importVerifiedUpgradeReceipt(t, n, copy, kit, key)
}

func importVerifiedUpgradeReceipt(t *testing.T, n Node, copy, kitJSON string, key *age.X25519Identity, env ...string) {
	t.Helper()
	var kit domain.InstallationBackupKeys
	if err := json.Unmarshal([]byte(kitJSON), &kit); err != nil {
		t.Fatal(err)
	}
	artifact, err := base64.StdEncoding.DecodeString(copy)
	if err != nil {
		t.Fatal(err)
	}
	// The Node's clock governs both capture and import; a VM can disagree with the runner.
	now, err := time.Parse(time.RFC3339Nano, sh(t, n, "date -u +%Y-%m-%dT%H:%M:%S.%NZ"))
	if err != nil {
		t.Fatalf("read installation clock for off-Node verification: %v", err)
	}
	state := installationbackup.State{Check: func(ctx context.Context, image []byte) (domain.InstallationBackupKeyRecord, error) {
		return sqlite.CheckInstallation(ctx, image, password.ValidHash)
	}}
	verified, err := state.Verify(t.Context(), bytes.NewReader(artifact), domain.InstallationBackupTrust{
		InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint, RecoveryKey: key.String(),
	}, sh(t, n, "pantalan version"), now)
	if err != nil {
		t.Fatalf("off-Node verification of the manual copy: %v", err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	payload := domain.VerificationReceiptPayload{
		Version: 1, ArtifactDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(artifact)),
		InstallationID: verified.InstallationID, Release: verified.Release, RecipientFingerprint: verified.RecipientFingerprint,
		CapturedAt: verified.CreatedAt, VerifiedAt: now,
	}
	input, err := payload.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := json.Marshal(domain.VerificationReceipt{Payload: payload, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, input))})
	if err != nil {
		t.Fatal(err)
	}
	putRecoveryInput(t, n, "/tmp/upgrade-verifier.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: encoded})))
	putRecoveryInput(t, n, "/tmp/upgrade-receipt.json", string(receipt))
	shEnv(t, n, `set -e
		trap 'rm -f /tmp/upgrade-verifier.pem /tmp/upgrade-receipt.json' EXIT
		pantalan installation-backup set-verifier /tmp/upgrade-verifier.pem >/dev/null
		pantalan installation-backup import-receipt /tmp/upgrade-receipt.json >/dev/null`, env...)
}

func TestAnUpgradeThroughTheAPIRunsTheNewReleasesInstaller(t *testing.T) {
	t.Parallel()
	needNewerRelease(t)
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		pointUpgradesAtTheFakeRelease(t, n)

		if status, body := api(t, n, "POST", "/api/v1/upgrade/check"); status != 200 || !strings.Contains(body, `"latest":"`+newerTag+`"`) {
			t.Fatalf("POST /api/v1/upgrade/check = %d %s, want 200 with the latest %s", status, body, newerTag)
		}
		if status, body := api(t, n, "POST", "/api/v1/upgrade"); status != 409 || !strings.Contains(body, "verifier_not_registered") {
			t.Fatalf("POST without verification = %d %s, want a prerequisite refusal", status, body)
		}
		prepareVerifiedUpgrade(t, n)
		if status, body := api(t, n, "POST", "/api/v1/upgrade"); status != 202 {
			t.Fatalf("POST /api/v1/upgrade = %d %s, want 202", status, body)
		}

		var state struct {
			Running     string         `json:"running"`
			State       string         `json:"state"`
			LastUpgrade *upgradeResult `json:"last_upgrade"`
		}
		for deadline := time.Now().Add(10 * time.Minute); ; time.Sleep(2 * time.Second) {
			if status, body := api(t, n, "GET", "/api/v1/upgrade"); status == 200 {
				json.Unmarshal([]byte(body), &state)
				if state.Running == newerTag && state.State == "idle" && state.LastUpgrade != nil {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("the service didn't answer as %s, idle, with a result, within 10 minutes; last %+v:\n%s", newerTag, state,
					sh(t, n, "journalctl -u pantalan-upgrade.service --no-pager | tail -n 80"))
			}
		}
		if r := *state.LastUpgrade; !r.OK || r.From != tag || r.To != newerTag {
			t.Errorf("the last Upgrade = %+v, want ok from %s to %s", r, tag, newerTag)
		}
		assertBinaryVersion(t, n, newerTag)
		assertServiceRunning(t, n)
		assertFileLayout(t, n)
	})
}

// The root runner takes only a plain vX.Y.Z newer than the installed
// Release from the request, which the unprivileged service writes, and
// refuses anything else before it downloads anything.
func TestTheRootRunnerRefusesABadRequestBeforeAnyDownload(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")

		for _, bad := range []string{"latest\n", tag + "\n", "v0.0.1\n", "v99.0.0; touch /tmp/pwned\n", "v99.0.0-rc.1\n"} {
			// As the service writes it: as pantalan, whole.
			out := shEnv(t, n, `set -e
				since=$(date '+%Y-%m-%d %H:%M:%S')
				sleep 1
				setpriv --reuid=pantalan --regid=pantalan --clear-groups sh -c 'printf "%s" "$REQ" >`+upgradeRequest+`.new && mv `+upgradeRequest+`.new `+upgradeRequest+`'
				i=0
				while [ -e `+upgradeRequest+` ]; do i=$((i + 1)); [ $i -lt 60 ] || exit 1; sleep 1; done
				cat /var/lib/pantalan/upgrade-result.json
				echo
				journalctl -u pantalan-upgrade.service --since "$since" --no-pager -o cat`, "REQ="+bad)
			result, log, _ := strings.Cut(out, "\n")

			var r upgradeResult
			if err := json.Unmarshal([]byte(result), &r); err != nil {
				t.Fatalf("the result file %q: %v", result, err)
			}
			if r.OK || r.From != tag || r.To != "" || !strings.Contains(r.Error, "refused") {
				t.Errorf("requesting %q, the result is %+v, want refused, from %s", bad, r, tag)
			}
			if strings.Contains(log, "Downloading") || !strings.Contains(log, "refused") {
				t.Errorf("requesting %q, the root runner's log is, want a refusal and no download:\n%s", bad, log)
			}
		}
		if n.Run(t, Cmd{Script: "test -e /tmp/pwned"}).Code == 0 {
			t.Errorf("a request ran a command")
		}
		assertBinaryVersion(t, n, tag)
		assertServiceRunning(t, n)
	})
}
