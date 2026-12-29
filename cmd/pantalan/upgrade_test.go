package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/upgrader"
)

func TestUpgradeCommandRecordsInstallerOutcome(t *testing.T) {
	for _, c := range []struct {
		name, script, log, step, failure, deferred string
		code                                       int
	}{
		{name: "success", script: "\nRELEASE_POLICY='v1.3.0 v0.9.4 v1.2.0'\n" + `test "$PANTALAN_UPGRADE_FROM" = v1.2.0 && printf 'Installed %s\n' "$2"`, log: "Installed v1.3.0\n"},
		{
			name: "legacy installer", code: 1,
			script:   `echo 'legacy installer ran'`,
			failure:  "v1.3.0 has no declared Upgrade policy. Nothing was changed",
			deferred: "upgrade_path",
		},
		{
			name: "receipt expired in the installer", code: 1,
			script:   "\nRELEASE_POLICY='v1.3.0 v0.9.4 v1.2.0'\n" + `echo 'pantalan-install: Upgrade deferred: Capture and verify a new Installation Backup. Nothing was changed.'; exit 43`,
			log:      "pantalan-install: Upgrade deferred: Capture and verify a new Installation Backup. Nothing was changed.\n",
			failure:  "Capture and verify a new Installation Backup. Nothing was changed.",
			deferred: "verification_receipt",
		},
		{
			name: "failure", code: 1,
			script:  "\nRELEASE_POLICY='v1.3.0 v0.9.4 v1.2.0'\n" + `echo 'failed during "Installing packages"'; exit 3`,
			log:     "failed during \"Installing packages\"\n",
			step:    "Installing packages",
			failure: "the installer failed: exit status 3",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			request := filepath.Join(dir, "upgrade-request")
			if err := os.WriteFile(request, []byte("v1.3.0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(dir, "previous-result")
			if err := os.WriteFile(previous, []byte("untouched"), 0o600); err != nil {
				t.Fatal(err)
			}
			result := filepath.Join(dir, "upgrade-result.json")
			if err := os.Symlink(previous, result); err != nil {
				t.Fatal(err)
			}
			release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1.3.0/SHA256SUMS":
					fmt.Fprintf(w, "%x  install.sh\n", sha256.Sum256([]byte(c.script)))
				case "/v1.3.0/install.sh":
					io.WriteString(w, c.script)
				default:
					http.NotFound(w, r)
				}
			}))
			defer release.Close()
			var stderr bytes.Buffer
			inv := invocation{
				getenv: lookupIn([]string{"PANTALAN_DATA_DIR=" + dir, "PANTALAN_RELEASE_BASE_URL=" + release.URL}),
				stdio:  Stdio{Out: io.Discard, Err: &stderr},
				world:  World{Clock: func() time.Time { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC) }},
			}

			runner := upgrader.Files{Dir: dir, SuspensionPath: filepath.Join(dir, "automatic-upgrades-suspended")}
			if code := runUpgrade(t.Context(), inv, "v1.2.0", runner); code != c.code {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, c.code, stderr.String())
			}
			reason, err := runner.Suspension()
			if err != nil {
				t.Fatal(err)
			}
			var wantReason string
			if c.code != 0 && c.deferred == "" {
				wantReason = "The Upgrade from v1.2.0 to v1.3.0 failed at Installing packages: the installer failed: exit status 3"
			}
			if reason != wantReason {
				t.Errorf("suspension = %q, want %q", reason, wantReason)
			}

			if _, err := os.Lstat(request); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the finished request was not cleared: stat = %v", err)
			}
			if got, err := os.ReadFile(previous); err != nil || string(got) != "untouched" {
				t.Errorf("the runner wrote through the result symlink: target = %q, %v", got, err)
			}
			b, err := os.ReadFile(result)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatalf("the result is not JSON: %q, %v", b, err)
			}
			want := map[string]any{
				"started_at": "2026-12-14T10:00:00Z", "ended_at": "2026-12-14T10:00:00Z",
				"from": "v1.2.0", "to": "v1.3.0", "ok": c.code == 0,
				"error": c.failure, "step": c.step, "log": c.log,
			}
			if c.deferred != "" {
				want["deferred"] = c.deferred
			}
			if !maps.Equal(got, want) {
				t.Errorf("the result = %s, want %v", b, want)
			}
		})
	}
}
