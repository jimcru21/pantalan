package httpapi_test

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func newVerifierKey(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return private, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: encoded}))
}

func TestInstallationBackupVerificationAPI(t *testing.T) {
	s := newSeam(t, withInstallationCapture)
	kit := s.generateInstallationKit("")
	const path = "/api/v1/installation-backup-verification"
	marshal := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	call := func(method, suffix, body string, code int, want string) domain.InstallationBackupVerification {
		t.Helper()
		got := s.do(method, path+suffix, body, withToken(adminToken))
		if got.status != code || !strings.Contains(got.body, want) {
			t.Fatalf("%s %s: got %d %s, want %d containing %q", method, suffix, got.status, got.body, code, want)
		}
		var status domain.InstallationBackupVerification
		if code == http.StatusOK {
			if err := json.Unmarshal([]byte(got.body), &status); err != nil {
				t.Fatalf("invalid status JSON: %s", got.body)
			}
		}
		return status
	}
	requireStatus := func(status domain.InstallationBackupVerification, reason string) {
		t.Helper()
		if status.Valid != (reason == "") || status.Reason != reason {
			t.Fatalf("status = %+v, want valid=%t and reason=%q", status, reason == "", reason)
		}
	}
	status := func(want string) domain.InstallationBackupVerification {
		t.Helper()
		got := call(http.MethodGet, "", "", http.StatusOK, "")
		requireStatus(got, want)
		return got
	}
	for _, req := range []struct{ method, suffix string }{{"GET", ""}, {"PUT", "/verifier"}, {"POST", ""}} {
		if got := s.do(req.method, path+req.suffix, `{}`); got.status != 401 {
			t.Fatalf("unauthenticated %s %s: %d", req.method, req.suffix, got.status)
		}
	}
	session := sessionCookie(t, s.completeSignIn("fixture-admin", installationAdminPassword)).Value
	for _, req := range []struct{ method, suffix string }{{"PUT", "/verifier"}, {"POST", ""}} {
		if got := s.do(req.method, path+req.suffix, `{}`, withSession(session), withHeader("Sec-Fetch-Site", "cross-site")); got.status != 403 {
			t.Fatalf("cross-site %s %s: %d", req.method, req.suffix, got.status)
		}
	}
	status("verifier_not_registered")
	private, public := newVerifierKey(t)
	change := func(revision int, public string, code int, want string) domain.InstallationBackupVerification {
		t.Helper()
		body := marshal(map[string]any{"previous_revision": revision, "public_key": public})
		if code != http.StatusOK {
			return call(http.MethodPut, "/verifier", body, code, want)
		}
		got := call(http.MethodPut, "/verifier", body, code, "")
		requireStatus(got, want)
		return got
	}
	change(0, kit.RecoveryKey, 400, `"field":"public_key"`)
	registered := change(0, public, 200, "receipt_missing")
	if registered.VerifierFingerprint == "" {
		t.Fatal("cannot identify registered verifier")
	}
	now := s.clock.Now().UTC()
	payload := domain.VerificationReceiptPayload{
		Version: 1, ArtifactDigest: "sha256:" + strings.Repeat("12", 32),
		InstallationID: kit.Keys.InstallationID, Release: pantalanVersion, RecipientFingerprint: kit.Keys.RecipientFingerprint,
		CapturedAt: now.Add(-24 * time.Hour), VerifiedAt: now.Add(-24 * time.Hour),
	}
	sign := func(payload domain.VerificationReceiptPayload, private ed25519.PrivateKey) domain.VerificationReceipt {
		input := []byte("pantalan:installation-backup-verification:v1\x00" + marshal(payload))
		return domain.VerificationReceipt{Payload: payload, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, input))}
	}
	post := func(receipt domain.VerificationReceipt, code int, want string) domain.InstallationBackupVerification {
		t.Helper()
		return call(http.MethodPost, "", marshal(receipt), code, want)
	}
	unsupported := payload
	unsupported.Version = 2
	post(sign(unsupported, private), 400, `"field":"receipt"`)
	status("receipt_missing")

	atBoundary := sign(payload, private)
	if got := post(atBoundary, 200, `"valid":true`); !got.Valid || got.Reason != "" || got.Receipt == nil ||
		got.Receipt.Version != 1 || got.Receipt.ArtifactDigest != payload.ArtifactDigest {
		t.Fatalf("a version 1 receipt exactly 24 hours old should be accepted and returned: %+v", got)
	}
	tampered := atBoundary
	tampered.Payload.ArtifactDigest = "sha256:" + strings.Repeat("34", 32)
	post(tampered, 400, "signature does not match")
	if current := status(""); current.Receipt == nil || current.Receipt.ArtifactDigest != payload.ArtifactDigest {
		t.Fatal("rejected import displaced accepted verification")
	}
	s.clock.advance(time.Nanosecond)
	status("receipt_expired")
	post(atBoundary, 400, "more than 24 hours old")
	payload.VerifiedAt = s.clock.Now().UTC()
	post(sign(payload, private), 400, "more than 24 hours old")
	payload.CapturedAt = payload.VerifiedAt
	for _, tc := range []struct {
		name string
		edit func(*domain.VerificationReceiptPayload)
		want string
	}{
		{"installation", func(p *domain.VerificationReceiptPayload) { p.InstallationID = "other" }, "different installation"},
		{"Release", func(p *domain.VerificationReceiptPayload) { p.Release = "v0.0.1" }, "different Release"},
		{"recipient", func(p *domain.VerificationReceiptPayload) { p.RecipientFingerprint = "other" }, "current Recovery Kit recipient"},
		{"verification before capture", func(p *domain.VerificationReceiptPayload) { p.VerifiedAt = p.VerifiedAt.Add(-time.Nanosecond) }, "capture time is after verification"},
		{"future verification", func(p *domain.VerificationReceiptPayload) { p.VerifiedAt = p.VerifiedAt.Add(time.Nanosecond) }, "in the future"},
		{"future capture", func(p *domain.VerificationReceiptPayload) {
			p.CapturedAt = p.CapturedAt.Add(time.Nanosecond)
			p.VerifiedAt = p.CapturedAt
		}, "in the future"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := payload
			tc.edit(&p)
			post(sign(p, private), 400, tc.want)
		})
	}
	fresh := sign(payload, private)
	post(fresh, 200, `"valid":true`)
	s.restartWithReopenedStore()
	status("")
	newPrivate, newPublic := newVerifierKey(t)
	change(0, newPublic, 409, "changed")
	replaced := change(registered.VerifierRevision, newPublic, 200, "receipt_missing")
	post(fresh, 400, "signature does not match")
	fresh = sign(payload, newPrivate)
	post(fresh, 200, `"valid":true`)
	rotatedKit := s.generateInstallationKit(kit.Keys.Revision)
	status("recipient_mismatch")
	post(fresh, 400, "current Recovery Kit recipient")
	payload.RecipientFingerprint = rotatedKit.Keys.RecipientFingerprint
	fresh = sign(payload, newPrivate)
	post(fresh, 200, `"valid":true`)
	change(replaced.VerifierRevision, "", 200, "verifier_not_registered")
	if got := status("verifier_not_registered"); got.Valid || got.Receipt != nil {
		t.Fatal("revoked verifier still has accepted evidence")
	}
	post(fresh, 400, "Register an independent verifier")
}
