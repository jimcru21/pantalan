package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

const notificationStream = "/api/v1/notifications/stream"

// wantChanged fails the test unless the stream's next event is a bare
// "changed" signal.
func wantChanged(t *testing.T, es *eventStream) {
	t.Helper()
	if ev, ok := es.next(); !ok || ev.event != "changed" || ev.id != "" {
		t.Fatalf("event = %+v (open: %v), want a changed event with no id", ev, ok)
	}
}

func TestTheNotificationStreamSignalsAFailedDeployment(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	es := s.stream(notificationStream, withToken(adminToken))

	s.failDeployment(app, "boom")

	wantChanged(t, es)
}

func TestTheNotificationStreamSignalsNotificationsMarkedSeen(t *testing.T) {
	s := newSeam(t)
	s.failDeployment(s.createApp("web"), "boom")
	session := s.signedIn()
	es := s.stream(notificationStream, withSession(session))

	if got := s.do(http.MethodPost, "/api/v1/notifications/seen", seenBody(s.listNotifications()), withSession(session)); got.status != http.StatusNoContent {
		t.Fatalf("POST seen = %d %q, want 204", got.status, got.body)
	}

	wantChanged(t, es)
}

func TestTheNotificationStreamSignalsClearedNotifications(t *testing.T) {
	s := newSeam(t)
	s.failDeployment(s.createApp("web"), "boom")
	session := s.signedIn()
	es := s.stream(notificationStream, withSession(session))

	if got := s.do(http.MethodPost, "/api/v1/notifications/clear", seenBody(s.listNotifications()), withSession(session)); got.status != http.StatusNoContent {
		t.Fatalf("POST clear = %d %q, want 204", got.status, got.body)
	}

	wantChanged(t, es)
}

func TestTheNotificationStreamSendsNothingForARepeatDroppedByTheHourlyLimit(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "first")
	es := s.stream(notificationStream, withToken(adminToken))

	s.failDeployment(app, "again") // within the hour: dropped

	s.stop()
	es.ended()
}

func TestTheNotificationStreamClosesWithinAMinuteOfItsSessionEnding(t *testing.T) {
	s := newSeam(t)
	session := s.signedIn()
	es := s.stream(notificationStream, withSession(session))
	s.clock.waitForTimer(t)

	if err := s.admins.SignOut(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	s.clock.advance(time.Minute)

	es.ended()
	if got := s.get(notificationStream, withSession(session)); got.status != http.StatusUnauthorized {
		t.Errorf("reconnect after sign-out = %d, want 401", got.status)
	}
}

func TestTheNotificationStreamEndsWhenTheServiceShutsDown(t *testing.T) {
	s := newSeam(t)
	es := s.stream(notificationStream, withToken(adminToken))

	s.stop()

	es.ended()
}

func TestTheNotificationStreamNeedsACredential(t *testing.T) {
	s := newSeam(t)
	if got := s.get(notificationStream); got.status != http.StatusUnauthorized {
		t.Errorf("GET %s with no credential = %d, want 401", notificationStream, got.status)
	}
}
