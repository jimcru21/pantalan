package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/httpapi"
)

// A Password change: the Admin, signed in, chooses a new password in
// Settings by giving the current one.

// changeAdminPassword is the Password panel's PUT /api/v1/sessions/current/password.
func (s *seam) changeAdminPassword(current, next string, opts ...option) response {
	s.t.Helper()
	body, err := json.Marshal(map[string]string{"currentPassword": current, "newPassword": next})
	if err != nil {
		s.t.Fatal(err)
	}
	return s.do(http.MethodPut, "/api/v1/sessions/current/password", string(body), opts...)
}

// signInAs signs in with password and returns the session token.
func (s *seam) signInAs(password string) string {
	s.t.Helper()
	got := s.signIn("alice", password)
	if got.status != http.StatusNoContent {
		s.t.Fatalf("sign-in = %d %q, want 204", got.status, got.body)
	}
	return sessionCookie(s.t, got).Value
}

// fieldError is the ErrorResponse in got, failing the test unless got is
// a 400 naming field.
func fieldError(t *testing.T, got response, field string) string {
	t.Helper()
	var body httpapi.ErrorResponse
	if err := json.Unmarshal([]byte(got.body), &body); err != nil || got.status != http.StatusBadRequest || body.Field != field || body.Error == "" {
		t.Fatalf("response = %d %q, want 400 with an error on %q", got.status, got.body, field)
	}
	return body.Error
}

const chosenPassword = "correct horse battery staple"

func TestAPasswordChangeReplacesThePasswordAtSignIn(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := s.signInAs(old)

	got := s.changeAdminPassword(old, chosenPassword, withSession(session))
	if got.status != http.StatusNoContent || got.header.Get("Set-Cookie") != "" {
		t.Fatalf("PUT /api/v1/sessions/current/password = %d Set-Cookie %q %q, want 204 and the cookie left alone", got.status, got.header.Get("Set-Cookie"), got.body)
	}
	if got := s.signIn("alice", old); got.status != http.StatusUnauthorized {
		t.Errorf("sign-in with the old password = %d, want 401", got.status)
	}
	if got := s.signIn("alice", chosenPassword); got.status != http.StatusNoContent {
		t.Errorf("sign-in with the new password = %d %q, want 204", got.status, got.body)
	}
}

func TestAPasswordChangeSignsOutEveryOtherSession(t *testing.T) {
	for name, next := range map[string]func(old string) string{
		"to a new password":             func(string) string { return chosenPassword },
		"to the password it already is": func(old string) string { return old },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			old := s.adminPassword()
			other := s.signInAs(old)
			session := s.signInAs(old)

			if got := s.changeAdminPassword(old, next(old), withSession(session)); got.status != http.StatusNoContent {
				t.Fatalf("PUT /api/v1/sessions/current/password = %d %q, want 204", got.status, got.body)
			}
			if got := s.get("/api/v1/sessions/current", withSession(session)); got.status != http.StatusNoContent {
				t.Errorf("session check for the changing session = %d, want 204", got.status)
			}
			if got := s.get("/api/v1/sessions/current", withSession(other)); got.status != http.StatusUnauthorized {
				t.Errorf("session check for another session = %d, want 401", got.status)
			}
		})
	}
}

func TestAWrongCurrentPasswordIsAFieldErrorAndKeepsTheSession(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := s.signInAs(old)

	got := s.changeAdminPassword("not-the-password", chosenPassword, withSession(session))
	if msg := fieldError(t, got, "currentPassword"); !strings.Contains(msg, "incorrect") {
		t.Errorf("error = %q, want it to say the current password is incorrect", msg)
	}
	if got := s.get("/api/v1/sessions/current", withSession(session)); got.status != http.StatusNoContent {
		t.Errorf("session check after a wrong current password = %d, want 204", got.status)
	}
	if got := s.signIn("alice", old); got.status != http.StatusNoContent {
		t.Errorf("sign-in with the unchanged password = %d %q, want 204", got.status, got.body)
	}
}

func TestTheNewPasswordIs15To256Characters(t *testing.T) {
	for name, tc := range map[string]struct {
		password string
		ok       bool
	}{
		"14 characters":  {strings.Repeat("a", 14), false},
		"15 characters":  {strings.Repeat("a", 15), true},
		"256 characters": {strings.Repeat("a", 256), true},
		"257 characters": {strings.Repeat("a", 257), false},
		// 15 characters but 16 bytes, and 256 characters in 512 bytes.
		"15 with a multi-byte one":  {strings.Repeat("a", 14) + "é", true},
		"256 multi-byte characters": {strings.Repeat("é", 256), true},
		"14 with a multi-byte one":  {strings.Repeat("a", 13) + "é", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			old := s.adminPassword()
			session := s.signInAs(old)

			got := s.changeAdminPassword(old, tc.password, withSession(session))
			if tc.ok {
				if got.status != http.StatusNoContent {
					t.Fatalf("PUT /api/v1/sessions/current/password = %d %q, want 204", got.status, got.body)
				}
				if got := s.signIn("alice", tc.password); got.status != http.StatusNoContent {
					t.Errorf("sign-in with the new password = %d, want 204", got.status)
				}
				return
			}
			fieldError(t, got, "newPassword")
			if got := s.signIn("alice", old); got.status != http.StatusNoContent {
				t.Errorf("sign-in with the unchanged password = %d, want 204", got.status)
			}
		})
	}
}

func TestAMalformedPasswordChangeIsA400(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())

	for _, body := range []string{"not json", `{"currentPassword":"x","newPassword":"y","extra":1}`} {
		if got := s.do(http.MethodPut, "/api/v1/sessions/current/password", body, session); got.status != http.StatusBadRequest {
			t.Errorf("PUT /api/v1/sessions/current/password %s = %d %q, want 400", body, got.status, got.body)
		}
	}
}

func TestOnlyASessionCanChangeThePassword(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()

	for name, creds := range map[string][]option{
		"the Admin Token": {withToken(adminToken)},
		"no credential":   nil,
		"unknown session": {withSession("NOSUCHSESSION")},
	} {
		if got := s.changeAdminPassword(old, chosenPassword, creds...); got.status != http.StatusUnauthorized {
			t.Errorf("%s: PUT /api/v1/sessions/current/password = %d %q, want 401", name, got.status, got.body)
		}
	}
	if got := s.signIn("alice", old); got.status != http.StatusNoContent {
		t.Errorf("sign-in with the unchanged password = %d, want 204", got.status)
	}
}

func TestAPasswordChangeRefusesCrossOriginRequests(t *testing.T) {
	for name, from := range crossOrigin {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			old := s.adminPassword()
			session := s.signInAs(old)

			if got := s.changeAdminPassword(old, chosenPassword, withSession(session), from); got.status != http.StatusForbidden {
				t.Errorf("cross-origin PUT /api/v1/sessions/current/password = %d %q, want 403", got.status, got.body)
			}
			if got := s.signIn("alice", old); got.status != http.StatusNoContent {
				t.Errorf("sign-in with the unchanged password = %d, want 204", got.status)
			}
		})
	}
}
