//go:build installtest

package installtest

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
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
	r := n.Run(t, Cmd{Script: `tok=$(sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env)
		curl -ksS -X "$METHOD" -H "Authorization: Bearer $tok" -w '\n%{http_code}' "https://127.0.0.1:8443$URL_PATH"`,
		Env: []string{"METHOD=" + method, "URL_PATH=" + path}})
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
