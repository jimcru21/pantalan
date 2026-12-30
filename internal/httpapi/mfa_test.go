package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/adminmfa"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/testtotp"
)

const sessionsPath = "/api/v1/sessions"

func (s *seam) postMFA(suffix string, req any, opts ...option) response {
	s.t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.do(http.MethodPost, sessionsPath+suffix, string(body), opts...)
}

func (s *seam) pending(username, password, next string) string {
	s.t.Helper()
	got := s.signIn(username, password)
	wantStatus(s.t, got, http.StatusAccepted)
	pending := decode[httpapi.SignInResponse](s.t, got)
	if pending.Next != next || pending.Challenge == "" || got.header.Get("Set-Cookie") != "" {
		s.t.Fatalf("password step: next = %q, want %q and a challenge without a cookie", pending.Next, next)
	}
	return pending.Challenge
}

func (s *seam) authorize(challenge, method, code string) response {
	s.t.Helper()
	return s.postMFA("/authorize", httpapi.SetupAuthorizationRequest{Challenge: challenge, Method: method, Code: code})
}

func (s *seam) verify(challenge, code string, opts ...option) response {
	s.t.Helper()
	return s.postMFA("/verify", httpapi.AuthenticatorVerificationRequest{Challenge: challenge, Code: code}, opts...)
}

func (s *seam) confirm(challenge string, saved bool, opts ...option) response {
	s.t.Helper()
	return s.postMFA("/confirm", httpapi.RecoveryCodesConfirmationRequest{Challenge: challenge, Saved: saved}, opts...)
}

func (s *seam) enrollmentCode() string {
	s.t.Helper()
	code, err := s.admins.IssueEnrollmentCode(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return code
}

func (s *seam) enroll(username, password string) []string {
	s.t.Helper()
	code := s.enrollmentCode()
	challenge := s.pending(username, password, "enrollment")
	got := s.authorize(challenge, "enrollment", code)
	wantStatus(s.t, got, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](s.t, got)
	// Use the previous TOTP step so the first sign-in keeps the fixture's clock.
	got = s.verify(setup.Challenge, testtotp.Code(s.t, setup.Secret, s.clock.Now().Add(-30*time.Second)))
	wantStatus(s.t, got, http.StatusOK)
	codes := decode[httpapi.RecoveryCodesResponse](s.t, got)
	wantStatus(s.t, s.confirm(codes.Challenge, true), http.StatusNoContent)
	s.mfaSecret = setup.Secret
	return codes.Codes
}

func (s *seam) completeSignIn(username, password string, opts ...option) response {
	s.t.Helper()
	first := s.mfaSecret == ""
	if first {
		s.enroll(username, password)
	}
	got := s.signIn(username, password, opts...)
	if got.status != http.StatusAccepted {
		return got
	}
	if !first {
		// Move beyond the previous session or Account operation's TOTP.
		s.clock.advance(time.Minute)
	}
	pending := decode[httpapi.SignInResponse](s.t, got)
	return s.verify(pending.Challenge, testtotp.Code(s.t, s.mfaSecret, s.clock.Now()), opts...)
}

func wantStatus(t *testing.T, got response, want int) {
	t.Helper()
	if got.status != want {
		t.Fatalf("HTTP status %d, want %d", got.status, want)
	}
}

func TestPendingSecondFactorCannotOpenEitherDashboardAddressOrDatabaseTools(t *testing.T) {
	s := newSeam(t, withProxy())
	wantStatus(t, s.setDashboardDomain("dash.test"), http.StatusOK)
	s.proxy.Dashboard = *s.handler.Load() // same wiring as serve
	onDomain := func(path string, credential option) int {
		r := httptest.NewRequest(http.MethodGet, "https://dash.test"+path, nil)
		credential(r)
		w := httptest.NewRecorder()
		s.proxy.ServeHTTP(w, r)
		return w.Code
	}

	password := s.adminPassword()
	s.enroll("alice", password)
	challenge := s.pending("alice", password, "totp")
	wantStatus(t, s.get("/api/v1/sessions/current", withSession(challenge)), http.StatusUnauthorized)
	wantStatus(t, s.get("/api/v1/apps", withSession(challenge)), http.StatusUnauthorized)
	wantStatus(t, s.get("/apps", withSession(challenge)), http.StatusSeeOther)
	if got := onDomain("/apps", withSession(challenge)); got != http.StatusSeeOther {
		t.Errorf("Dashboard Domain with a pending challenge = %d, want login redirect", got)
	}
	wantStatus(t, s.toolGet(pgAdminPath(s.project()), withSession(challenge)), http.StatusUnauthorized)
	fieldError(t, s.verify(challenge, "12345"), "code")
	session := s.signInAs(password)
	if got := onDomain("/apps", withSession(session)); got != http.StatusOK {
		t.Errorf("Dashboard Domain with a full session = %d, want 200", got)
	}
	wantStatus(t, s.get("/apps", withToken(adminToken)), http.StatusUnauthorized)
	wantStatus(t, s.toolGet(pgAdminPath(s.project()), withToken(adminToken)), http.StatusUnauthorized)
	if got := onDomain("/apps", withToken(adminToken)); got != http.StatusUnauthorized {
		t.Errorf("Dashboard Domain page with an Admin Token = %d, want 401", got)
	}
	if got := onDomain("/api/v1/apps", withToken(adminToken)); got != http.StatusOK {
		t.Errorf("Dashboard Domain API with an Admin Token = %d, want 200", got)
	}

	wantStatus(t, s.do(http.MethodDelete, sessionsPath+"/current", "", withSession(session)), http.StatusNoContent)
	wantStatus(t, s.get("/apps", withSession(session)), http.StatusSeeOther)
	wantStatus(t, s.get("/api/v1/apps", withSession(session)), http.StatusUnauthorized)
	wantStatus(t, s.toolGet(pgAdminPath(s.project()), withSession(session)), http.StatusUnauthorized)
	if got := onDomain("/apps", withSession(session)); got != http.StatusSeeOther {
		t.Errorf("Dashboard Domain with a revoked session = %d, want login redirect", got)
	}
}

func TestCLIEnrollmentRevokesPasswordOnlySessions(t *testing.T) {
	s := newSeam(t)
	password := s.adminPassword()
	got := s.signIn("alice", password)
	wantStatus(t, got, http.StatusNoContent)
	session := withSession(sessionCookie(t, got).Value)
	code := s.enrollmentCode()
	wantStatus(t, s.get(sessionsPath+"/current", session), http.StatusUnauthorized)
	wantStatus(t, s.authorize(s.pending("alice", password, "enrollment"), "enrollment", code), http.StatusOK)
}

func TestDashboardTwoFactorIsOptInAndCanBeTurnedOff(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	signIn := func() option {
		t.Helper()
		got := s.signIn("alice", pw)
		wantStatus(t, got, http.StatusNoContent)
		return withSession(sessionCookie(t, got).Value)
	}
	status := func(session option, enabled bool) {
		t.Helper()
		got := s.get(sessionsPath+"/current", session)
		wantStatus(t, got, http.StatusOK)
		if decode[httpapi.CurrentSession](t, got).AuthenticatorEnabled != enabled {
			t.Fatalf("authenticator status does not match %t", enabled)
		}
	}
	owner := signIn()
	status(owner, false)
	proof := httpapi.AuthenticatorProofRequest{CurrentPassword: pw}
	wantStatus(t, s.postMFA("/current/authenticator", proof, withToken(adminToken)), http.StatusUnauthorized)
	fieldError(t, s.postMFA("/current/authenticator", httpapi.AuthenticatorProofRequest{CurrentPassword: "wrong"}, owner), "currentPassword")
	got := s.postMFA("/current/authenticator", proof, owner)
	wantStatus(t, got, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](t, got)
	code := testtotp.Code(t, setup.Secret, s.clock.Now())
	wantStatus(t, s.verify(setup.Challenge, code), http.StatusUnauthorized)
	got = s.verify(setup.Challenge, code, owner)
	wantStatus(t, got, http.StatusOK)
	recovery := decode[httpapi.RecoveryCodesResponse](t, got)
	other := signIn() // Verification alone does not turn two-factor sign-in on.
	wantStatus(t, s.confirm(recovery.Challenge, true, owner), http.StatusNoContent)
	status(owner, true)
	wantStatus(t, s.get(sessionsPath+"/current", other), http.StatusUnauthorized)
	s.clock.advance(time.Minute)
	pending := s.pending("alice", pw, "totp")
	got = s.verify(pending, testtotp.Code(t, setup.Secret, s.clock.Now()))
	wantStatus(t, got, http.StatusNoContent)
	other = withSession(sessionCookie(t, got).Value)
	pending = s.pending("alice", pw, "totp")

	disable := func(proof httpapi.AuthenticatorProofRequest, credential option) response {
		t.Helper()
		body, err := json.Marshal(proof)
		if err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodDelete, sessionsPath+"/current/authenticator", string(body), credential)
	}
	wantStatus(t, disable(proof, withToken(adminToken)), http.StatusUnauthorized)
	fieldError(t, disable(proof, owner), "currentCode")
	s.clock.advance(time.Minute)
	proof.CurrentCode = testtotp.Code(t, setup.Secret, s.clock.Now())
	fieldError(t, disable(httpapi.AuthenticatorProofRequest{CurrentPassword: "wrong", CurrentCode: proof.CurrentCode}, owner), "currentPassword")
	wantStatus(t, disable(proof, owner), http.StatusNoContent)
	status(owner, false)
	wantStatus(t, s.get(sessionsPath+"/current", other), http.StatusUnauthorized)
	wantStatus(t, s.authorize(pending, "recovery", recovery.Codes[0]), http.StatusConflict)
	status(signIn(), false)
	s.wantAdminMessages("Two-factor sign-in turned off.", "Authenticator enrolled.")

	newPassword := "a different password for this test"
	body, err := json.Marshal(httpapi.PasswordChangeRequest{CurrentPassword: pw, NewPassword: newPassword})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, s.do(http.MethodPut, sessionsPath+"/current/password", string(body), owner), http.StatusNoContent)
	wantStatus(t, s.signIn("alice", newPassword), http.StatusNoContent)
}

func TestEnrollmentRequiresTheLatestUnexpiredCLICodeAndSafekeeping(t *testing.T) {
	s := newSeam(t)
	password := s.adminPassword()
	expired := s.enrollmentCode()
	s.clock.advance(15 * time.Minute)
	fieldError(t, s.authorize(s.pending("alice", password, "enrollment"), "enrollment", expired), "code")
	oldCode := s.enrollmentCode()
	stale := s.pending("alice", password, "enrollment")
	code := s.enrollmentCode()
	wantStatus(t, s.authorize(stale, "enrollment", code), http.StatusConflict)
	pending := s.pending("alice", password, "enrollment")
	fieldError(t, s.authorize(pending, "enrollment", oldCode), "code")
	got := s.authorize(pending, "enrollment", code)
	wantStatus(t, got, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](t, got)
	uri, err := url.Parse(setup.OTPAuthURI)
	if err != nil || uri.Scheme != "otpauth" || uri.Host != "totp" || uri.Path != "/Pantalan:alice" || uri.Query().Get("secret") != setup.Secret {
		t.Fatal("setup URI and manual key do not describe the same Pantalan authenticator")
	}
	wantStatus(t, s.authorize(pending, "enrollment", code), http.StatusConflict)
	fieldError(t, s.authorize(s.pending("alice", password, "enrollment"), "enrollment", code), "code")
	fieldError(t, s.verify(setup.Challenge, "12345"), "code")

	totp := testtotp.Code(t, setup.Secret, s.clock.Now())
	got = s.verify(setup.Challenge, totp)
	wantStatus(t, got, http.StatusOK)
	codes := decode[httpapi.RecoveryCodesResponse](t, got)
	if len(codes.Codes) != 10 || got.header.Get("Set-Cookie") != "" {
		t.Fatal("verification must show ten codes without a session cookie")
	}
	wantStatus(t, s.verify(setup.Challenge, totp), http.StatusConflict)
	fieldError(t, s.confirm(codes.Challenge, false), "saved")
	wantStatus(t, s.get("/api/v1/sessions/current", withSession(codes.Challenge)), http.StatusUnauthorized)
	wantStatus(t, s.confirm(codes.Challenge, true), http.StatusNoContent)
	wantStatus(t, s.confirm(codes.Challenge, true), http.StatusConflict)
	fieldError(t, s.verify(s.pending("alice", password, "totp"), totp), "code")

	s.mfaSecret = setup.Secret
	s.signInAs(password)
	if _, err := s.admins.IssueEnrollmentCode(t.Context()); err == nil {
		t.Error("an active authenticator allowed regular enrollment reissue")
	}
}

func TestSetupProofsExpireAndReissuingEnrollmentSupersedesSetup(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	begin := func() httpapi.AuthenticatorSetupResponse {
		t.Helper()
		code := s.enrollmentCode()
		got := s.authorize(s.pending("alice", pw, "enrollment"), "enrollment", code)
		wantStatus(t, got, http.StatusOK)
		return decode[httpapi.AuthenticatorSetupResponse](t, got)
	}
	setup := begin()
	s.clock.advance(5 * time.Minute)
	wantStatus(t, s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now())), http.StatusConflict)

	setup = begin()
	got := s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now()))
	wantStatus(t, got, http.StatusOK)
	codes := decode[httpapi.RecoveryCodesResponse](t, got)
	s.clock.advance(5 * time.Minute)
	wantStatus(t, s.confirm(codes.Challenge, true), http.StatusConflict)

	setup = begin()
	got = s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now()))
	wantStatus(t, got, http.StatusOK)
	codes = decode[httpapi.RecoveryCodesResponse](t, got)
	s.enrollmentCode()
	wantStatus(t, s.confirm(codes.Challenge, true), http.StatusConflict)

	setup = begin()
	s.enrollmentCode()
	wantStatus(t, s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now())), http.StatusConflict)
	s.pending("alice", pw, "enrollment")
}

func TestPendingSignInExpiresAndOnlyOneConcurrentTOTPIsAccepted(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	s.enroll("alice", pw)
	expired := s.pending("alice", pw, "totp")
	s.clock.advance(5 * time.Minute)
	code := testtotp.Code(t, s.mfaSecret, s.clock.Now())
	wantStatus(t, s.verify(expired, code), http.StatusConflict)
	first := s.pending("alice", pw, "totp")
	second := s.pending("alice", pw, "totp")
	results := make(chan response, 3)
	var wg sync.WaitGroup
	for _, c := range []string{first, first, second} {
		wg.Go(func() { results <- s.verify(c, code) })
	}
	wg.Wait()
	close(results)
	succeeded := 0
	for got := range results {
		switch got.status {
		case http.StatusNoContent:
			succeeded++
		case http.StatusBadRequest, http.StatusConflict:
			if got.header.Get("Set-Cookie") != "" {
				t.Error("a replay set a session cookie")
			}
		default:
			t.Errorf("concurrent verification returned %d", got.status)
		}
	}
	if succeeded != 1 {
		t.Fatalf("concurrent submissions created %d sessions; want one", succeeded)
	}
}

func TestPasswordTOTPAndRecoveryShareBackoff(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	s.enroll("alice", pw)
	for range 4 {
		wantStatus(t, s.signIn("alice", "wrong-password"), http.StatusUnauthorized)
	}
	pending := s.pending("alice", pw, "totp")
	fieldError(t, s.verify(pending, "12345"), "code")
	for _, got := range []response{s.signIn("alice", pw), s.authorize(pending, "recovery", "bad-code")} {
		wantStatus(t, got, http.StatusTooManyRequests)
		if got.header.Get("Retry-After") != "1" {
			t.Errorf("Retry-After = %s, want 1", got.header.Get("Retry-After"))
		}
	}
	s.clock.advance(time.Second)
	fieldError(t, s.authorize(pending, "recovery", "bad-code"), "code")
	wantStatus(t, s.signIn("alice", pw), http.StatusTooManyRequests)
	s.clock.advance(time.Minute)
	wantStatus(t, s.verify(pending, testtotp.Code(t, s.mfaSecret, s.clock.Now())), http.StatusNoContent)
	for range 5 {
		wantStatus(t, s.signIn("alice", "wrong-password"), http.StatusUnauthorized)
	}
}

func TestRecoveryCodeIsSingleUseAndOnlyAuthorizesReplacement(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	oldCodes := s.enroll("alice", pw)
	session := s.signInAs(pw)
	pending := []string{s.pending("alice", pw, "totp"), s.pending("alice", pw, "totp")}
	results := make(chan response, len(pending))
	var wg sync.WaitGroup
	for _, c := range pending {
		wg.Go(func() { results <- s.authorize(c, "recovery", oldCodes[0]) })
	}
	wg.Wait()
	close(results)
	var setup httpapi.AuthenticatorSetupResponse
	for got := range results {
		if got.header.Get("Set-Cookie") != "" {
			t.Fatal("a recovery code issued a session")
		}
		if got.status == http.StatusOK && setup.Challenge == "" {
			setup = decode[httpapi.AuthenticatorSetupResponse](t, got)
			continue
		}
		fieldError(t, got, "code")
	}
	if setup.Challenge == "" {
		t.Fatal("neither recovery attempt was authorized")
	}
	wantStatus(t, s.get("/api/v1/apps", withSession(setup.Challenge)), http.StatusUnauthorized)
	wantStatus(t, s.get("/api/v1/apps", withSession(session)), http.StatusOK)
	got := s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now()))
	wantStatus(t, got, http.StatusOK)
	fresh := decode[httpapi.RecoveryCodesResponse](t, got)
	wantStatus(t, s.confirm(fresh.Challenge, true), http.StatusNoContent)
	wantStatus(t, s.get("/api/v1/apps", withSession(session)), http.StatusUnauthorized)
	fieldError(t, s.authorize(s.pending("alice", pw, "totp"), "recovery", oldCodes[1]), "code")
	s.mfaSecret = setup.Secret
	s.signInAs(pw)
}

func TestAccountRequiresFreshProofAndRetainsOnlyTheReplacingSession(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	s.enroll("alice", pw)
	other := withSession(s.signInAs(pw))
	owner := withSession(s.signInAs(pw))
	proof := httpapi.AuthenticatorProofRequest{CurrentPassword: pw, CurrentCode: "12345"}
	fieldError(t, s.postMFA("/current/authenticator", proof, owner), "currentCode")
	fieldError(t, s.postMFA("/current/recovery-codes", proof, owner), "currentCode")
	proof.CurrentCode = testtotp.Code(t, s.mfaSecret, s.clock.Now().Add(30*time.Second))
	got := s.postMFA("/current/authenticator", proof, owner)
	wantStatus(t, got, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](t, got)
	fieldError(t, s.postMFA("/current/recovery-codes", proof, owner), "currentCode")
	s.wantAdminMessages("Authenticator enrolled.")
	// A working authenticator is still usable during its replacement.
	s.signInAs(pw)
	next := testtotp.Code(t, setup.Secret, s.clock.Now())
	wantStatus(t, s.verify(setup.Challenge, next, other), http.StatusUnauthorized)
	got = s.verify(setup.Challenge, next, owner)
	wantStatus(t, got, http.StatusOK)
	codes := decode[httpapi.RecoveryCodesResponse](t, got)
	wantStatus(t, s.confirm(codes.Challenge, true, other), http.StatusUnauthorized)
	wantStatus(t, s.confirm(codes.Challenge, true, owner), http.StatusNoContent)
	s.wantAdminMessages("Authenticator replaced.", "Authenticator enrolled.")
	wantStatus(t, s.get(sessionsPath+"/current", owner), http.StatusOK)
	wantStatus(t, s.get(sessionsPath+"/current", other), http.StatusUnauthorized)
	s.mfaSecret = setup.Secret
	s.signInAs(pw)
}

func TestRegeneratingRecoveryCodesImmediatelyReplacesTheSet(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	old := s.enroll("alice", pw)
	session := withSession(s.signInAs(pw))
	pending := s.pending("alice", pw, "totp")
	got := s.authorize(pending, "recovery", old[0])
	wantStatus(t, got, http.StatusOK)
	stale := decode[httpapi.AuthenticatorSetupResponse](t, got)
	code := testtotp.Code(t, s.mfaSecret, s.clock.Now().Add(30*time.Second))
	got = s.postMFA("/current/recovery-codes", httpapi.AuthenticatorProofRequest{CurrentPassword: pw, CurrentCode: code}, session)
	wantStatus(t, got, http.StatusOK)
	fresh := decode[httpapi.RecoveryCodesResponse](t, got)
	if len(fresh.Codes) != 10 || fresh.Challenge != "" {
		t.Fatal("regeneration must issue ten immediately usable codes")
	}
	wantStatus(t, s.verify(stale.Challenge, testtotp.Code(t, stale.Secret, s.clock.Now())), http.StatusConflict)
	pending = s.pending("alice", pw, "totp")
	fieldError(t, s.authorize(pending, "recovery", old[1]), "code")
	wantStatus(t, s.authorize(pending, "recovery", fresh.Codes[0]), http.StatusOK)
	wantStatus(t, s.get(sessionsPath+"/current", session), http.StatusOK)
}

func TestAuthenticatorResetRevokesProofsButPreservesThePassword(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	old := s.enroll("alice", pw)
	session := s.signInAs(pw)
	pending := s.pending("alice", pw, "totp")
	code, err := s.admins.ResetMFA(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, s.get("/api/v1/apps", withSession(session)), http.StatusUnauthorized)
	wantStatus(t, s.authorize(pending, "recovery", old[0]), http.StatusConflict)
	pending = s.pending("alice", pw, "enrollment")
	wantStatus(t, s.authorize(pending, "recovery", old[0]), http.StatusConflict)
	wantStatus(t, s.authorize(pending, "enrollment", code), http.StatusOK)
}

func TestEnrolledAuthenticatorSurvivesRestartButCannotSignInWithoutItsKey(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	s.enroll("alice", pw)
	s.restartWithReopenedStore()
	s.signInAs(pw)
	path := filepath.Join(s.dataDir, adminmfa.KeyFilename)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("authenticator key is not a restricted Node file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s.restartWithReopenedStore()
	s.clock.advance(time.Minute)
	pending := s.pending("alice", pw, "totp")
	got := s.verify(pending, testtotp.Code(t, s.mfaSecret, s.clock.Now()))
	wantStatus(t, got, http.StatusServiceUnavailable)
	if got.header.Get("Set-Cookie") != "" {
		t.Fatal("an unavailable key allowed a session cookie")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("sign-in provisioned a new key for an enrolled authenticator")
	}
}

func TestMFARoutesRejectTheAdminTokenAndCrossOrigin(t *testing.T) {
	s := newSeam(t)
	pw := s.adminPassword()
	session := s.signInAs(pw)
	for _, route := range []struct{ method, suffix string }{
		{http.MethodPost, ""},
		{http.MethodPost, "/authorize"},
		{http.MethodPost, "/verify"},
		{http.MethodPost, "/confirm"},
		{http.MethodPut, "/current/password"},
		{http.MethodPost, "/current/authenticator"},
		{http.MethodPost, "/current/recovery-codes"},
	} {
		path := sessionsPath + route.suffix
		for _, opts := range [][]option{{withToken(adminToken)}, {withToken(adminToken), withSession(session)}} {
			got := s.do(route.method, path, `{}`, opts...)
			if got.status != http.StatusUnauthorized || got.header.Get("Set-Cookie") != "" {
				t.Errorf("%s with Admin Token: %d; want 401 and no cookie", path, got.status)
			}
		}
		for _, crossSite := range crossOrigin {
			wantStatus(t, s.do(route.method, path, `{}`, withSession(session), crossSite), http.StatusForbidden)
		}
	}
	wantStatus(t, s.get("/api/v1/apps", withToken(adminToken)), http.StatusOK)
}
