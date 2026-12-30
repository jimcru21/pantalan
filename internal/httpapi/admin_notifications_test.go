package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/testtotp"
)

func TestAdminNotificationsDistinguishRecoveryConsumptionFromReplacement(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	codes := s.enroll("alice", pw)
	s.wantAdminMessages("Authenticator enrolled.")

	challenge := s.pending("alice", pw, "totp")
	fieldError(t, s.authorize(challenge, "recovery", "not-a-recovery-code"), "code")
	s.wantAdminMessages("Authenticator enrolled.")
	got := s.authorize(challenge, "recovery", codes[0])
	wantStatus(t, got, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](t, got)
	const consumed = "Sign-in recovery code consumed; authenticator replacement is not yet complete."
	s.wantAdminMessages(consumed, "Authenticator enrolled.")

	totp := testtotp.Code(t, setup.Secret, s.clock.Now())
	got = s.verify(setup.Challenge, totp)
	wantStatus(t, got, http.StatusOK)
	fresh := decode[httpapi.RecoveryCodesResponse](t, got)
	fieldError(t, s.confirm(fresh.Challenge, false), "saved")
	s.wantAdminMessages(consumed, "Authenticator enrolled.")
	wantStatus(t, s.confirm(fresh.Challenge, true), http.StatusNoContent)
	wantStatus(t, s.confirm(fresh.Challenge, true), http.StatusConflict)
	s.wantAdminMessages("Authenticator replaced.", consumed, "Authenticator enrolled.")

	body := s.get("/api/v1/notifications", withToken(adminToken)).body
	for _, secret := range []string{pw, codes[0], setup.Secret, setup.OTPAuthURI, "otpauth://", challenge, totp, fresh.Codes[0], "not-a-recovery-code"} {
		if strings.Contains(body, secret) {
			t.Fatal("notification included credential or authorization material")
		}
	}
}

func TestAdminNotificationsKeepEachPasswordChangeAndRecoveryCodeRegeneration(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := withSession(s.signInAs(old))
	const enrolled = "Authenticator enrolled."
	const changed = "Password changed."
	const regenerated = "Sign-in recovery codes regenerated."
	wantStatus(t, s.signIn("alice", "wrong-password"), http.StatusUnauthorized)
	fieldError(t, s.changeAdminPassword("wrong-password", chosenPassword, session), "currentPassword")
	fields := httpapi.AuthenticatorProofRequest{CurrentPassword: old, CurrentCode: "12345"}
	fieldError(t, s.postMFA("/current/recovery-codes", fields, session), "currentCode")
	s.wantAdminMessages(enrolled)

	const next = "another memorable passphrase"
	for _, password := range []string{chosenPassword, next} {
		s.clock.advance(time.Minute)
		wantStatus(t, s.changeAdminPassword(old, password, session), http.StatusNoContent)
		old = password
	}
	s.wantAdminMessages(changed, changed, enrolled)
	ns := s.listNotifications()
	if ns[0].ID == ns[1].ID {
		t.Fatal("two real Password changes shared a Notification ID")
	}

	fields.CurrentPassword = next
	for range 2 {
		s.clock.advance(time.Minute)
		fields.CurrentCode = testtotp.Code(t, s.mfaSecret, s.clock.Now())
		wantStatus(t, s.postMFA("/current/recovery-codes", fields, session), http.StatusOK)
	}
	s.wantAdminMessages(regenerated, regenerated, changed, changed, enrolled)
}

func TestAdminNotificationsRetryWebhookAfterRestartEvenWhenCleared(t *testing.T) {
	s := newSeam(t)
	const host = "security.test"
	hook := s.webhookAt(host, http.StatusServiceUnavailable, http.StatusNoContent)
	wantStatus(t, s.setWebhook("https://"+host+"/notify/private-hook-token"), http.StatusOK)
	pw := s.adminPassword()
	codes := s.enroll("alice", pw)
	s.wantAdminMessages("Authenticator enrolled.")
	first := hook.nextCall(t)

	session := s.signInAs(pw)
	wantStatus(t, s.do(http.MethodPost, "/api/v1/notifications/clear", seenBody(s.listNotifications()), withSession(session)), http.StatusNoContent)
	s.restartWithReopenedStore()
	s.clock.advance(2 * time.Minute)
	retry := hook.nextCall(t)
	payload, err := json.Marshal(retry.body)
	if err != nil {
		t.Fatal(err)
	}
	firstPayload, err := json.Marshal(first.body)
	if err != nil || string(firstPayload) != string(payload) || !strings.Contains(string(payload), `"message":"Authenticator enrolled."`) {
		t.Fatalf("retried webhook did not preserve the original event: %s", payload)
	}
	for _, secret := range []string{pw, codes[0], s.mfaSecret, session, "private-hook-token", "otpauth://"} {
		if strings.Contains(string(payload), secret) {
			t.Fatal("webhook included credential or authorization material")
		}
	}
	s.wantAdminMessages()
	s.signInAs(pw)
	s.clock.advance(2 * time.Minute)
	s.restartWithReopenedStore()
	hook.noCall(t)
}

func (s *seam) wantAdminMessages(want ...string) {
	s.t.Helper()
	ns := s.listNotifications()
	if len(ns) != len(want) {
		s.t.Fatalf("Notifications = %+v, want %v", ns, want)
	}
	for i, n := range ns {
		if n.Kind != "admin_security" || n.Message != want[i] || n.Subject.Name != "Admin" {
			s.t.Errorf("notification %d = %+v, want %q about Admin", i, n, want[i])
		}
	}
}
