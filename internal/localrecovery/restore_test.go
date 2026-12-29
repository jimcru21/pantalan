package localrecovery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoveryBootDistinguishesLegacyFromBrokenHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		wantLegacy   bool
		wantError    bool
	}{
		{"supported", `printf 'pantalan-recovery-v1\n'`, false, false},
		{"legacy", `printf 'Usage: pantalan <command>\n' >&2; exit 2`, true, true},
		{"broken", `if [ "$#" -eq 0 ]; then printf 'Usage: pantalan <command>\n'; else printf 'Recovery Mode: invalid handoff\n'; fi; exit 2`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "pantalan")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			err := checkRecoveryBoot(t.Context(), bin, "v0.21.0")
			if (err != nil) != tc.wantError || errors.Is(err, errLegacyBoot) != tc.wantLegacy {
				t.Fatalf("handoff check = %v, want error %t, legacy %t", err, tc.wantError, tc.wantLegacy)
			}
		})
	}
}

func TestRecoveryMFAProbeDistinguishesOldReleaseFromBrokenHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		supported    bool
		wantError    bool
	}{
		{"supports fresh enrollment", `printf 'pantalan-recovery-mfa-v1\n'`, true, false},
		{"older recovery boot", `exit 2`, false, false},
		{"broken handoff", `printf 'Recovery Mode: invalid handoff\n'; exit 2`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "pantalan")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			got, err := probeRecoveryBoot(t.Context(), bin, "v0.22.0", true)
			if got != tc.supported || (err != nil) != tc.wantError {
				t.Fatalf("MFA handoff = %t, %v; want supported=%t, error=%t", got, err, tc.supported, tc.wantError)
			}
		})
	}
}

func TestRecoveryPointBindsSystemdDataLayout(t *testing.T) {
	for _, tc := range []struct {
		name, line, dataDir string
		wantError           bool
	}{
		{"ordinary tuning", "Environment=PANTALAN_WORKERS=2", "", false},
		{"stale default", "Environment=PANTALAN_DATA_DIR=/srv/pantalan", "", true},
		{"relocated", `Environment="PANTALAN_DATA_DIR=/srv/pantalan data" PANTALAN_WORKERS=2`, "/srv/pantalan data", false},
		{"additional settings", "EnvironmentFile=/srv/pantalan.env", "", true},
		{"alternate mount", "BindPaths=/srv/pantalan:/var/lib/pantalan", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			name := unitDir + mainUnit + ".d/local.conf"
			path := filepath.Join(base, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("[Service]\n"+tc.line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			point := Point{Files: map[string]Member{name: {}}, DataDirectory: tc.dataDir}
			if err := checkSavedUnitLayout(base, point); (err != nil) != tc.wantError {
				t.Fatalf("layout check = %v, want error %t", err, tc.wantError)
			}
		})
	}
}
