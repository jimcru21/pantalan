package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/httpapi"
)

func TestInstallationBackupRecoveryKitIsDeliveredOnce(t *testing.T) {
	const path = "/api/v1/installation-backup-keys"
	s := newSeam(t)
	s.setBackupDestination()
	if got := s.do(http.MethodPost, path, `{"previous_revision":""}`); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated setup status = %d", got.status)
	}
	got := s.do(http.MethodPost, path, `{"previous_revision":""}`, withToken(adminToken))
	if got.status != http.StatusCreated {
		t.Fatalf("setup status = %d", got.status)
	}
	if got.header.Get("Cache-Control") != "no-store" {
		t.Fatal("one-time kit response is cacheable")
	}
	var kit httpapi.GeneratedRecoveryKit
	if err := json.Unmarshal([]byte(got.body), &kit); err != nil {
		t.Fatal("invalid kit response")
	}
	key, err := age.ParseX25519Identity(kit.RecoveryKey)
	if err != nil || key.Recipient().String() != kit.Keys.Recipient || kit.Keys.Revision == "" || kit.Keys.Confirmed {
		t.Fatal("kit does not contain the matching Recovery Key")
	}
	if strings.Contains(got.body, "fixture-secret-key") || strings.Contains(got.body, "fixture-access-key") || !strings.Contains(kit.Instructions, "shop-backups") {
		t.Fatal("kit omitted the destination or disclosed credentials")
	}
	for _, step := range []string{"installation-backup verify", "install.sh --restore", "--recovery-kit", "--recovery-key", "Recovery Mode"} {
		if !strings.Contains(kit.Instructions, step) {
			t.Errorf("missing recovery step %q", step)
		}
	}
	if retry := s.do(http.MethodPost, path, `{"previous_revision":""}`, withToken(adminToken)); retry.status != http.StatusConflict || strings.Contains(retry.body, kit.RecoveryKey) {
		t.Fatal("retry replaced or redisclosed the kit")
	}
	s.restartWithReopenedStore()
	got = s.get(path, withToken(adminToken))
	if got.status != http.StatusOK || strings.Contains(got.body, kit.RecoveryKey) || strings.Contains(got.body, "recovery_key") {
		t.Fatal("status disclosed a Recovery Key or was unavailable")
	}
	confirm := func(revision string) int {
		return s.do(http.MethodPost, path+"/confirm", `{"revision":"`+revision+`"}`, withToken(adminToken)).status
	}
	if status := confirm(kit.Keys.Revision); status != http.StatusNoContent {
		t.Fatalf("confirm status = %d", status)
	}
	if got := s.get(path, withToken(adminToken)); !strings.Contains(got.body, `"confirmed":true`) {
		t.Fatal("confirmation is not visible")
	}
	got = s.do(http.MethodPost, path, `{"previous_revision":"`+kit.Keys.Revision+`"}`, withToken(adminToken))
	var next httpapi.GeneratedRecoveryKit
	if got.status != http.StatusCreated || json.Unmarshal([]byte(got.body), &next) != nil {
		t.Fatalf("rotation status = %d", got.status)
	}
	if next.Keys.InstallationID != kit.Keys.InstallationID || next.Keys.SigningFingerprint != kit.Keys.SigningFingerprint || next.Keys.RecipientFingerprint == kit.Keys.RecipientFingerprint || next.Keys.Confirmed {
		t.Fatal("rotation did not preserve trust and reset confirmation for a new recipient")
	}
	if status := confirm(kit.Keys.Revision); status != http.StatusConflict {
		t.Fatalf("stale confirmation status = %d", status)
	}
	if status := confirm(next.Keys.Revision); status != http.StatusNoContent {
		t.Fatalf("replacement confirmation status = %d", status)
	}
}
