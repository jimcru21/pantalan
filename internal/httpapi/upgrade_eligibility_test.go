package httpapi_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

const upgradeVerificationURL = "/api/v1/installation-backup-verification"

func (s *seam) registerUpgradeVerifier() (httpapi.GeneratedRecoveryKit, ed25519.PrivateKey) {
	s.t.Helper()
	kit := s.generateInstallationKit("")
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		s.t.Fatal(err)
	}
	key := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	s.writeUpgradeVerification(http.MethodPut, "/verifier", httpapi.SetInstallationBackupVerifierRequest{PublicKey: &key})
	return kit, private
}

func (s *seam) writeUpgradeVerification(method, path string, value any) {
	s.t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		s.t.Fatal(err)
	}
	if got := s.do(method, upgradeVerificationURL+path, string(body), withToken(adminToken)); got.status != http.StatusOK {
		s.t.Fatalf("%s %s: %d %s", method, path, got.status, got.body)
	}
}

func (s *seam) submitUpgradeReceipt(kit httpapi.GeneratedRecoveryKit, private ed25519.PrivateKey, digest string, captured time.Time) {
	s.t.Helper()
	p := domain.VerificationReceiptPayload{
		Version: 1, ArtifactDigest: digest,
		InstallationID: kit.Keys.InstallationID, Release: s.edges.Version, RecipientFingerprint: kit.Keys.RecipientFingerprint,
		CapturedAt: captured, VerifiedAt: s.clock.Now().UTC(),
	}
	input, err := p.SigningBytes()
	if err != nil {
		s.t.Fatal(err)
	}
	s.writeUpgradeVerification(http.MethodPost, "", domain.VerificationReceipt{
		Payload: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, input)),
	})
}

func (s *seam) installUpgradeReceipt() {
	s.t.Helper()
	kit, private := s.registerUpgradeVerifier()
	s.submitUpgradeReceipt(kit, private, "sha256:"+strings.Repeat("12", 32), s.clock.Now().UTC())
}

func TestQueuedUpgradeRechecksItsPrerequisites(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		change       func(*seam)
	}{
		{"expired receipt", "receipt_expired", func(s *seam) { s.clock.advance(time.Second) }},
		{"revoked verifier", "verifier_not_registered", func(s *seam) {
			s.revokeUpgradeVerifier()
		}},
		{"different supported step", "upgrade_path", func(s *seam) {
			s.github.publish("v1.4.0", "v1.2.0")
			s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSeam(t)
			kit, private := s.registerUpgradeVerifier()
			s.submitUpgradeReceipt(kit, private, "sha256:"+strings.Repeat("12", 32), s.clock.Now().UTC().Add(-24*time.Hour))
			s.github.publish("v1.3.0")
			s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
			build := s.builder.hold()
			app := s.createApp("shop")
			dep := s.deploy(app, "")
			deployed := s.runQueuedInBackground()
			build.started(t)
			s.requestUpgradeWaitingFor(upgradeWork{Builds: 1})
			c.change(s)
			build.finish()
			<-deployed

			got := s.get("/api/v1/upgrade", withToken(adminToken))
			if got.status != http.StatusOK || !strings.Contains(got.body, `"state":"idle"`) ||
				!strings.Contains(got.body, `"deferred":"`+c.reason+`"`) || s.requestedUpgrade() != "" {
				t.Fatalf("queued Upgrade was not deferred before handoff: %d %s, root request %q", got.status, got.body, s.requestedUpgrade())
			}
			if s.deploymentStatus(app, dep) != "live" {
				t.Fatal("an Upgrade deferral disrupted the running build")
			}
		})
	}
}

func TestUpgradeRejectsAReleaseNoLongerOfferedAtConfirmation(t *testing.T) {
	s := newSeam(t)
	s.installUpgradeReceipt()
	s.github.publish("v1.3.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))
	s.github.publish("v1.4.0", "v1.2.0")
	s.do(http.MethodPost, "/api/v1/upgrade/check", "", withToken(adminToken))

	got := s.do(http.MethodPost, "/api/v1/upgrade", `{"release":"v1.3.0"}`, withToken(adminToken))
	if got.status != http.StatusConflict || !strings.Contains(got.body, "confirm it again") ||
		s.requestedUpgrade() != "" {
		t.Fatalf("stale confirmation: %d %s, root request %q", got.status, got.body, s.requestedUpgrade())
	}
	got = s.do(http.MethodPost, "/api/v1/upgrade", `{"release":"v1.4.0"}`, withToken(adminToken))
	if got.status != http.StatusAccepted || s.requestedUpgrade() != "v1.4.0" {
		t.Fatalf("current confirmation: %d %s, root request %q", got.status, got.body, s.requestedUpgrade())
	}
}

func (s *seam) revokeUpgradeVerifier() {
	s.t.Helper()
	empty := ""
	s.writeUpgradeVerification(http.MethodPut, "/verifier", httpapi.SetInstallationBackupVerifierRequest{PreviousRevision: 1, PublicKey: &empty})
}

func TestAutomaticUpgradeDefersOnceUntilManualEvidenceQualifies(t *testing.T) {
	s := newSeam(t, withInstallationCapture)
	s.github.publish("v1.3.0")
	s.setAutomaticUpgrades(true, withToken(adminToken))
	tick(s.releaseTicks)
	n := s.onlyNotification("after the first blocked daily check")
	if n.Kind != "upgrade_deferred" || !strings.Contains(n.Message, "Register an independent verifier") {
		t.Fatalf("notification = %+v, want deferral with remediation", n)
	}
	if s.requestedUpgrade() != "" {
		t.Fatal("automatic Upgrade requested without evidence")
	}
	s.clock.advance(24 * time.Hour)
	s.restartWithReopenedStore()
	tick(s.releaseTicks)
	s.onlyNotification("after another day and a restart with the same blocker")
	if st := decode[automaticState](t, s.get("/api/v1/upgrade", withToken(adminToken))); !st.Automatic || st.State != "idle" {
		t.Fatalf("after deferral: %+v, want enabled and idle", st)
	}

	// Retrieve a manual copy and verify it independently; S3 was never configured.
	kit, private := s.registerUpgradeVerifier()
	backup := s.createInstallationBackup(domain.InstallationBackupLocal)
	copy := s.get(installationBackupsURL+"/"+backup.ID+"/download", withToken(adminToken))
	if copy.status != http.StatusOK {
		t.Fatalf("manual retrieval: %d %s", copy.status, copy.body)
	}
	verified, err := installationArtifactState.Verify(t.Context(), strings.NewReader(copy.body), domain.InstallationBackupTrust{
		InstallationID: kit.Keys.InstallationID, SigningFingerprint: kit.Keys.SigningFingerprint, RecoveryKey: kit.RecoveryKey,
	}, pantalanVersion, s.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.submitUpgradeReceipt(kit, private, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(copy.body))), verified.CreatedAt)
	tick(s.releaseTicks)
	if got := s.requestedUpgrade(); got != "v1.3.0" {
		t.Fatalf("daily check after fresh receipt requested %q, want v1.3.0", got)
	}
	// The interval after the request matters too: the installer can refuse a
	// queued request after trust changes, without any Upgrade being attempted.
	s.revokeUpgradeVerifier()
	s.upgrader.WriteResult(service.UpgradeResult{
		StartedAt: s.clock.Now(), From: pantalanVersion, To: "v1.3.0",
		Deferred: service.UpgradeReceiptBlocker, Error: "Register an independent verifier public key.",
	})
	s.upgrader.DropRequest()
	tick(s.releaseTicks)
	ns := s.listNotifications()
	if len(ns) != 2 || ns[0].Kind != "upgrade_deferred" || ns[0].Message != n.Message {
		t.Fatalf("changed prerequisite at execution = %+v, want a second deferral, no failure", ns)
	}
	if st := decode[automaticState](t, s.get("/api/v1/upgrade", withToken(adminToken))); !st.Automatic || st.State != "idle" {
		t.Fatalf("installer deferral: %+v, want enabled and idle", st)
	}
}
