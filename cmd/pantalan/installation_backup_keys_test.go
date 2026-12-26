package main

import (
	"encoding/json"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/service"
)

func TestInstallationBackupExternalRecipientCLI(t *testing.T) {
	env := adminEnv(t)
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	runKeys := func(args ...string) cli {
		return runCLI(t, t.Context(), env, append([]string{"installation-backup-keys"}, args...)...)
	}
	for _, bad := range []string{"age1invalid", key.String(), "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq34ql4s"} {
		got := runKeys("set-recipient", bad)
		if got.code == 0 || got.stdout != "" || !strings.Contains(got.stderr, "valid age public recipient") || strings.Contains(got.stderr, bad) {
			t.Fatalf("invalid recipient was not safely rejected (exit %d)", got.code)
		}
	}
	got := runKeys("set-recipient", key.Recipient().String())
	var kit service.RecoveryKit
	if got.code != 0 {
		t.Fatalf("set-recipient exit %d: %s", got.code, got.stderr)
	}
	if err := json.Unmarshal([]byte(got.stdout), &kit); err != nil {
		t.Fatal("invalid kit response")
	}
	if kit.Recipient != key.Recipient().String() || kit.SigningFingerprint == "" || kit.InstallationID == "" || kit.Confirmed || strings.Contains(got.stdout, "recovery_key") || !strings.Contains(kit.Instructions, "corresponding private key you already hold") {
		t.Fatal("external kit lacks trust or custody information, or claims to hold a key")
	}
	if got := runKeys("confirm", kit.Revision); got.code != 0 {
		t.Fatalf("confirm exit %d: %s", got.code, got.stderr)
	}
	if got := runKeys("status"); got.code != 0 || !strings.Contains(got.stdout, `"confirmed": true`) {
		t.Fatal("confirmation was not persisted")
	}
}
