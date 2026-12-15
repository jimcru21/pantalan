package httpapi_test

import (
	"net/http"
	"testing"
)

// A Password reset from the CLI that lands while a Password change is
// checking the current password wins: the change stores nothing.
func TestAPasswordResetDuringAPasswordChangeWins(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := s.signInAs(old)

	// The change holds its hash slot, checking the current password.
	waiting, release := s.hasher.hold()
	defer release()
	changed := make(chan response, 1)
	go func() { changed <- s.changeAdminPassword(old, chosenPassword, withSession(session)) }()
	<-waiting

	reset, err := s.admins.ResetPassword(t.Context()) // as admin reset-password does
	if err != nil {
		t.Fatalf("reset password: %v", err)
	}
	release()

	fieldError(t, <-changed, "currentPassword")
	if got := s.signIn("alice", reset); got.status != http.StatusNoContent {
		t.Errorf("sign-in with the reset's password = %d %q, want 204", got.status, got.body)
	}
	if got := s.signIn("alice", chosenPassword); got.status != http.StatusUnauthorized {
		t.Errorf("sign-in with the password the change tried to set = %d, want 401", got.status)
	}
}
