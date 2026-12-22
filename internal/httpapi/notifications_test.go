package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// notification is what a test reads from one Notification in a response.
type notification struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Subject struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		ProjectID   string `json:"project_id"`
		ProjectName string `json:"project_name"`
		AppID       string `json:"app_id"`
	} `json:"subject"`
	Message   string `json:"message"`
	CreatedAt string `json:"created_at"`
	Seen      bool   `json:"seen"`
}

// listNotifications reads GET /api/v1/notifications, failing unless it is a
// 200 JSON list.
func (s *seam) listNotifications() []notification {
	s.t.Helper()
	got := s.get("/api/v1/notifications", withToken(adminToken))
	var ns []notification
	if err := json.Unmarshal([]byte(got.body), &ns); got.status != http.StatusOK || err != nil {
		s.t.Fatalf("GET /api/v1/notifications = %d %q, want 200 with a JSON list", got.status, got.body)
	}
	return ns
}

// failDeployment deploys app with its build failing for reason, and runs
// the Deployment to its end.
func (s *seam) failDeployment(app, reason string) {
	s.t.Helper()
	s.builder.fail(reason)
	s.deploy(app, "")
	s.runQueued()
}

func TestAFailedDeploymentRecordsANotification(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("storefront")
	s.deploy(app, "")
	s.runQueued() // live: no Notification
	if ns := s.listNotifications(); len(ns) != 0 {
		t.Fatalf("after a live Deployment, Notifications = %+v, want none", ns)
	}

	s.failDeployment(app, "compile error")

	ns := s.listNotifications()
	if len(ns) != 1 {
		t.Fatalf("Notifications = %+v, want one", ns)
	}
	n := ns[0]
	if n.ID == "" || n.Kind != "deployment_failed" || n.Subject.ID != app || n.Subject.Name != "storefront" ||
		n.Subject.ProjectID != s.project() || n.Subject.ProjectName != "default" || n.CreatedAt != "2026-01-02T03:04:05Z" || n.Seen {
		t.Errorf("Notification = %+v, want an unseen deployment_failed of storefront in default, now", n)
	}
	if !strings.HasPrefix(n.Message, "storefront in default failed to deploy: ") || !strings.Contains(n.Message, "compile error") {
		t.Errorf("message = %q, want storefront in default failed to deploy, with the error", n.Message)
	}
}

// unseen reads GET /api/v1/notifications/unseen's count.
func (s *seam) unseen() float64 {
	s.t.Helper()
	got := s.get("/api/v1/notifications/unseen", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET unseen = %d %q, want 200", got.status, got.body)
	}
	return field(s.t, got, "count").(float64)
}

// markSeen sends POST /api/v1/notifications/seen with body and answers
// its status.
func (s *seam) markSeen(body string) int {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/notifications/seen", body, withToken(adminToken)).status
}

// seenBody is the mark-seen body naming the ids of ns.
func seenBody(ns []notification) string {
	ids := []string{}
	for _, n := range ns {
		ids = append(ids, n.ID)
	}
	b, _ := json.Marshal(map[string][]string{"ids": ids})
	return string(b)
}

func TestMarkingTheShownNotificationsSeen(t *testing.T) {
	s := newSeam(t)
	s.failDeployment(s.createApp("web"), "boom")
	s.failDeployment(s.createApp("api"), "boom")
	if got := s.unseen(); got != 2 {
		t.Fatalf("unseen = %v, want 2", got)
	}

	if got := s.markSeen(seenBody(s.listNotifications())); got != http.StatusNoContent {
		t.Fatalf("POST seen = %d, want 204", got)
	}
	if got := s.unseen(); got != 0 {
		t.Errorf("unseen after marking them seen = %v, want 0", got)
	}
	for _, n := range s.listNotifications() {
		if !n.Seen {
			t.Errorf("Notification %+v, want seen", n)
		}
	}
}

func TestOneRecordedAfterTheListWasShownStaysUnseen(t *testing.T) {
	s := newSeam(t)
	s.failDeployment(s.createApp("web"), "boom")
	shown := s.listNotifications()

	s.failDeployment(s.createApp("api"), "boom") // lands before the mark-seen request
	if got := s.markSeen(seenBody(shown)); got != http.StatusNoContent {
		t.Fatalf("POST seen = %d, want 204", got)
	}

	if got := s.unseen(); got != 1 {
		t.Errorf("unseen = %v, want 1: the one recorded after the list was shown", got)
	}
	for _, n := range s.listNotifications() {
		if want := n.ID == shown[0].ID; n.Seen != want {
			t.Errorf("Notification %s seen = %v, want %v", n.Subject.Name, n.Seen, want)
		}
	}
}

func TestMarkingSeenNeedsAListOfIds(t *testing.T) {
	s := newSeam(t)
	s.failDeployment(s.createApp("web"), "boom")
	for _, body := range []string{"", "{", `{"ids": "n1"}`} {
		if got := s.markSeen(body); got != http.StatusBadRequest {
			t.Errorf("POST seen with %q = %d, want 400", body, got)
		}
	}
	for _, body := range []string{`{"ids": []}`, `{"ids": ["no-such-id"]}`} {
		if got := s.markSeen(body); got != http.StatusNoContent {
			t.Errorf("POST seen with %q = %d, want 204", body, got)
		}
	}
	if got := s.unseen(); got != 1 {
		t.Errorf("unseen = %v, want 1: nothing marked", got)
	}
}

func TestClearingNotificationsLeavesNewArrivalsAndKeepsTheRepeatLimit(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "first")
	shown := s.listNotifications()
	s.failDeployment(s.createApp("api"), "new arrival")

	for _, body := range []string{`{"ids": "bad"}`, seenBody(shown), seenBody(shown)} {
		want := http.StatusNoContent
		if body == `{"ids": "bad"}` {
			want = http.StatusBadRequest
		}
		if got := s.do(http.MethodPost, "/api/v1/notifications/clear", body, withToken(adminToken)); got.status != want {
			t.Fatalf("POST clear with %s = %d %q, want %d", body, got.status, got.body, want)
		}
	}
	s.clock.advance(time.Minute)
	s.failDeployment(app, "repeat")
	if ns := s.listNotifications(); len(ns) != 1 || !strings.Contains(ns[0].Message, "new arrival") {
		t.Fatalf("Notifications = %+v, want only the newer one", ns)
	}
	if got := s.unseen(); got != 1 {
		t.Errorf("unseen = %v, want 1", got)
	}
}

func TestTheNotificationsNeedACredential(t *testing.T) {
	s := newSeam(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notifications"},
		{http.MethodGet, "/api/v1/notifications/unseen"},
		{http.MethodPost, "/api/v1/notifications/seen"},
		{http.MethodPost, "/api/v1/notifications/clear"},
	} {
		if got := s.do(r.method, r.path, ""); got.status != http.StatusUnauthorized {
			t.Errorf("%s %s with no credential = %d, want 401", r.method, r.path, got.status)
		}
	}
}

func TestTheSameAppFailingAgainWithinTheHourNotifiesOnce(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "first")

	s.clock.advance(59 * time.Minute)
	s.failDeployment(app, "second")
	if ns := s.listNotifications(); len(ns) != 1 || !strings.Contains(ns[0].Message, "first") {
		t.Fatalf("Notifications after a second failure within the hour = %+v, want only the first", ns)
	}

	// Another App's failure is its own.
	s.failDeployment(s.createApp("api"), "other")
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Fatalf("Notifications after another App failed = %+v, want 2", ns)
	}

	s.clock.advance(time.Minute)
	s.failDeployment(app, "third")
	ns := s.listNotifications()
	if len(ns) != 3 || !strings.Contains(ns[0].Message, "third") {
		t.Errorf("Notifications after the hour = %+v, want the third failure newest", ns)
	}
}

func TestTheHourlyLimitHoldsAcrossARestart(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "before")

	s.restart()
	s.clock.advance(30 * time.Minute)
	s.failDeployment(app, "after")

	if ns := s.listNotifications(); len(ns) != 1 || !strings.Contains(ns[0].Message, "before") {
		t.Errorf("Notifications after a restart within the hour = %+v, want only the one before", ns)
	}
}

func TestOnlyTheNewest100NotificationsAreKept(t *testing.T) {
	s := newSeam(t)
	for i := range 100 {
		subject := domain.NotificationSubject{ID: fmt.Sprintf("app-%d", i), Name: fmt.Sprintf("app%d", i)}
		if err := s.notifications.Notify(t.Context(), domain.NotificationDeploymentFailed, subject, subject.Name+" failed"); err != nil {
			t.Fatal(err)
		}
		s.clock.advance(time.Second)
	}
	if ns := s.listNotifications(); len(ns) != 100 || ns[99].Message != "app0 failed" {
		t.Fatalf("with 100 recorded, the list has %d, oldest %q; want 100, oldest app0", len(ns), ns[len(ns)-1].Message)
	}

	s.failDeployment(s.createApp("web"), "boom")

	ns := s.listNotifications()
	if len(ns) != 100 || !strings.HasPrefix(ns[0].Message, "web in default failed") || ns[99].Message != "app1 failed" {
		t.Errorf("after one more, the list has %d, newest %q, oldest %q; want 100, newest web's, oldest app1", len(ns), ns[0].Message, ns[99].Message)
	}
}

func TestTheHourlyLimitHoldsPastAHundredNotificationsInTheHour(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "first")

	// A hundred others within the hour push the first one out of the list.
	for i := range 100 {
		subject := domain.NotificationSubject{ID: fmt.Sprintf("app-%d", i), Name: fmt.Sprintf("app%d", i)}
		if err := s.notifications.Notify(t.Context(), domain.NotificationDeploymentFailed, subject, subject.Name+" failed"); err != nil {
			t.Fatal(err)
		}
	}
	s.clock.advance(30 * time.Minute)
	s.failDeployment(app, "second")

	for _, n := range s.listNotifications() {
		if strings.Contains(n.Message, "second") {
			t.Errorf("Notifications hold %q, want no second one within the hour", n.Message)
		}
	}
}

func TestANotificationOutlivesItsApp(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.failDeployment(app, "boom")
	before := s.listNotifications()

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q, want 204", got.status, got.body)
	}

	if after := s.listNotifications(); len(after) != 1 || after[0] != before[0] {
		t.Errorf("Notifications after deleting the App = %+v, want %+v unchanged", after, before)
	}
}
