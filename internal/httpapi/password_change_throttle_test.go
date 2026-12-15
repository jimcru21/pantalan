package httpapi_test

import (
	"net/http"
	"sync"
	"testing"
	"time"
)

// A Password change checks the current password the way a sign-in checks
// its password: one failure count and back-off, and the same hash slots.

func TestWrongCurrentPasswordsAndFailedSignInsShareOneBackOff(t *testing.T) {
	for name, fail := range map[string]func(s *seam, session string){
		"failed sign-ins throttle a Password change": func(s *seam, _ string) {
			if got := s.signIn("alice", "not-the-password"); got.status != http.StatusUnauthorized {
				t.Fatalf("failed sign-in = %d %q, want 401", got.status, got.body)
			}
		},
		"wrong current passwords throttle a sign-in": func(s *seam, session string) {
			fieldError(t, s.changeAdminPassword("not-the-password", chosenPassword, withSession(session)), "currentPassword")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			old := s.adminPassword()
			session := s.signInAs(old)
			for range 5 { // the free failures
				fail(s, session)
			}

			// Even the right password is refused unchecked, both ways.
			for what, got := range map[string]response{
				"Password change": s.changeAdminPassword(old, chosenPassword, withSession(session)),
				"sign-in":         s.signIn("alice", old),
			} {
				if got.status != http.StatusTooManyRequests || got.header.Get("Retry-After") != "1" {
					t.Errorf("%s after 5 failures = %d Retry-After %q %q, want 429 Retry-After 1", what, got.status, got.header.Get("Retry-After"), got.body)
				}
			}
			if got := s.get("/api/v1/sessions/current", withSession(session)); got.status != http.StatusNoContent {
				t.Errorf("session check after a throttled Password change = %d, want 204", got.status)
			}

			// The refused attempts weren't counted: once the wait is over,
			// the right current password goes through.
			s.clock.advance(time.Second)
			if got := s.changeAdminPassword(old, chosenPassword, withSession(session)); got.status != http.StatusNoContent {
				t.Errorf("Password change once the wait is over = %d %q, want 204", got.status, got.body)
			}
		})
	}
}

func TestACorrectCurrentPasswordClearsTheFailureCount(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := s.signInAs(old)
	fail := func() {
		if got := s.signIn("alice", "not-the-password"); got.status != http.StatusUnauthorized {
			t.Fatalf("failed sign-in = %d %q, want 401", got.status, got.body)
		}
	}
	for range 4 {
		fail()
	}

	if got := s.changeAdminPassword(old, chosenPassword, withSession(session)); got.status != http.StatusNoContent {
		t.Fatalf("Password change = %d %q, want 204", got.status, got.body)
	}

	// 4 more would make 8 failures, past the free 5, had the count stayed.
	for range 4 {
		fail()
	}
	if got := s.signIn("alice", chosenPassword); got.status != http.StatusNoContent {
		t.Errorf("sign-in after 4 failures since the Password change = %d Retry-After %q %q, want 204", got.status, got.header.Get("Retry-After"), got.body)
	}
}

func TestAPasswordChangeThatGetsNoHashSlotIsA503WithRetryAfter5(t *testing.T) {
	s := newSeam(t)
	old := s.adminPassword()
	session := s.signInAs(old)

	// Two sign-ins take both hash slots and keep them.
	waiting, release := s.hasher.hold()
	defer release()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { _, _ = s.admins.SignIn(t.Context(), "alice", old) })
	}
	defer wg.Wait()
	<-waiting
	<-waiting
	s.hashWait.expire() // the 5 s wait for a slot runs out

	got := s.changeAdminPassword(old, chosenPassword, withSession(session))
	if got.status != http.StatusServiceUnavailable || got.header.Get("Retry-After") != "5" {
		t.Errorf("Password change with both hash slots busy = %d Retry-After %q %q, want 503 Retry-After 5", got.status, got.header.Get("Retry-After"), got.body)
	}
	release()
	wg.Wait()
	if got := s.signIn("alice", old); got.status != http.StatusNoContent {
		t.Errorf("sign-in with the unchanged password = %d %q, want 204", got.status, got.body)
	}
}
