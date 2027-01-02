package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
)

func TestDashboardVerifiesADownloadedInstallationBackup(t *testing.T) {
	s := newSeam(t, withInstallationCapture)
	const path = "/api/v1/installation-backup-verification"
	kitFile := func(kit httpapi.GeneratedRecoveryKit) string {
		return fmt.Sprintf("# Installation ID: %s\n# Trusted signing fingerprint: %s\n%s\n", kit.Keys.InstallationID, kit.Keys.SigningFingerprint, kit.RecoveryKey)
	}
	download := func() string {
		t.Helper()
		b := s.createInstallationBackup(domain.InstallationBackupLocal)
		got := s.get(installationBackupsURL+"/"+b.ID+"/download", withToken(adminToken))
		if got.status != http.StatusOK {
			t.Fatalf("download: %d", got.status)
		}
		return got.body
	}
	send := func(fields [][2]string, opts ...option) response {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, f := range fields {
			w, err := form.CreateFormFile(f[0], f[0])
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(f[1])); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodPost, path+"/copy", body.String(), append(opts, withHeader("Content-Type", form.FormDataContentType()))...)
	}
	verify := func(kit, backup string, code int, want string) {
		t.Helper()
		got := send([][2]string{{"recovery_kit", kit}, {"backup", backup}}, withToken(adminToken))
		if got.status != code || !strings.Contains(got.body, want) {
			t.Fatalf("verify: got %d %s, want %d containing %q", got.status, got.body, code, want)
		}
		if strings.Contains(got.body, "AGE-SECRET-KEY") {
			t.Fatal("answer contains the Recovery Key")
		}
	}
	status := func(reason string) {
		t.Helper()
		got := s.get(path, withToken(adminToken))
		var v domain.InstallationBackupVerification
		if err := json.Unmarshal([]byte(got.body), &v); err != nil || v.Valid != (reason == "") || v.Reason != reason {
			t.Fatalf("status %s, want reason %q", got.body, reason)
		}
	}

	kit := s.generateInstallationKit("")
	backup := download()
	good := [][2]string{{"recovery_kit", kitFile(kit)}, {"backup", backup}}
	if got := send(good); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d", got.status)
	}
	session := sessionCookie(t, s.completeSignIn("fixture-admin", installationAdminPassword)).Value
	if got := send(good, withSession(session), withHeader("Sec-Fetch-Site", "cross-site")); got.status != http.StatusForbidden {
		t.Fatalf("cross-site: %d", got.status)
	}
	if got := send([][2]string{good[1], good[0]}, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Fatalf("parts out of order: %d", got.status)
	}
	verify("not a kit", backup, 400, `"field":"recovery_kit"`)
	external := fmt.Sprintf(`{"installation_id":%q,"signing_fingerprint":%q}`, kit.Keys.InstallationID, kit.Keys.SigningFingerprint)
	verify(external, backup, 400, "no Recovery Key")
	verify(kitFile(kit), "not a backup", 400, `"field":"backup"`)
	verify(kitFile(kit), backup[:len(backup)-1], 400, `"field":"backup"`)
	verify(kitFile(kit), backup+"x", 400, `"field":"backup"`)
	status("verifier_not_registered")

	verify(kitFile(kit), backup, 200, `"valid":true`)
	s.restartWithReopenedStore()
	status("")
	// Only the check itself may record unsigned evidence.
	var current domain.InstallationBackupVerification
	if err := json.Unmarshal([]byte(s.get(path, withToken(adminToken)).body), &current); err != nil {
		t.Fatal(err)
	}
	unsigned, err := json.Marshal(domain.VerificationReceipt{Payload: *current.Receipt})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.do(http.MethodPost, path, string(unsigned), withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Fatalf("imported an unsigned receipt: %d %s", got.status, got.body)
	}
	if err := filepath.WalkDir(s.storeDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err == nil && bytes.Contains(data, []byte(kit.RecoveryKey)) {
			t.Errorf("%s contains the Recovery Key", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	s.clock.advance(24*time.Hour + time.Second)
	status("receipt_expired")
	verify(kitFile(kit), backup, 400, "more than 24 hours old")

	rotated := s.generateInstallationKit(kit.Keys.Revision)
	status("recipient_mismatch")
	verify(kitFile(rotated), backup, 400, "different Installation Backup")
	fresh := download()
	verify(kitFile(rotated), fresh, 200, `"valid":true`)

	// A registered verifier is stronger evidence this check can't replace.
	_, public := newVerifierKey(t)
	body, err := json.Marshal(map[string]any{"previous_revision": 0, "public_key": public})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.do(http.MethodPut, path+"/verifier", string(body), withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("register verifier: %d %s", got.status, got.body)
	}
	status("receipt_missing")
	verify(kitFile(rotated), fresh, 409, "independent verifier is registered")
}
