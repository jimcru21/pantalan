package httpapi_test

import (
	"strings"
	"testing"
	"time"
)

// A DNS record Pantalan failed to write, or to delete, is retried on its
// own: after 5 minutes, then each time twice as long, up to an hour,
// until it is in sync. Each failure notifies, at most once an hour per
// Domain.

// waitForRecords waits until Cloudflare's zones hold want, oldest first.
func (s *seam) waitForRecords(want ...fakeRecord) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slicesEqual(s.cloudflare.recordsNow(), want) {
		if time.Now().After(deadline) {
			s.wantRecords(want...)
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func slicesEqual(a, b []fakeRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// failAttempts has each of the retries after delays fail, Cloudflare
// failing all along.
func (s *seam) failAttempts(delays ...time.Duration) {
	s.t.Helper()
	for _, delay := range delays {
		s.clock.waitForTimer(s.t)
		s.clock.advance(delay)
	}
	s.clock.waitForTimer(s.t) // the last retry failed and the next is set
}

func TestAFailedDNSRecordIsRetriedAfterFiveMinutesThenTwiceAsLongUntilItIsInSync(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.failAttempts(5*time.Minute, 10*time.Minute)

	s.cloudflare.fail("")
	s.clock.advance(20*time.Minute - time.Second)
	time.Sleep(10 * time.Millisecond)
	s.wantRecords()
	s.clock.advance(time.Second)

	s.waitForRecords(marked("z1", "rec1", "shop.example.com"))
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st, reason := dnsRecordErrorOf(t, got, "shop.example.com"); st != "managed" || reason != "" {
		t.Errorf("dns record once in sync = %q %q, want managed with no error", st, reason)
	}
}

func TestADNSRecordThatKeepsFailingNotifiesOnceAnHourNamingItsDomainAndApp(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	// Retried after 5, 10, 20 and 40 minutes: the fifth attempt is 75
	// minutes after the first.
	s.failAttempts(5*time.Minute, 10*time.Minute, 20*time.Minute)
	n := s.onlyNotification("after failures within the hour")
	if n.Kind != "dns_record_failed" || n.Subject.ID != "shop.example.com" || n.Subject.Name != "shop.example.com" || n.Subject.AppID != app ||
		n.Subject.ProjectName != "default" || n.Message != "shop.example.com of shop in default can't keep its DNS record pointing at its Public IP: cloudflare: 503 Service Unavailable" {
		t.Errorf("Notification = %+v, want a dns_record_failed of shop.example.com, of shop in default", n)
	}

	s.failAttempts(40 * time.Minute)
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications after a failure past the hour = %+v, want 2", ns)
	}
}

func TestRemovingADomainWhileCloudflareFailsStillRemovesItAndDeletesItsRecordOnARetry(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.cloudflare.fail("503 Service Unavailable")

	got := s.removeDomain(app, "shop.example.com")

	if got.status != 200 || strings.Contains(got.body, "shop.example.com") {
		t.Fatalf("remove = %d %s, want 200 without the Domain", got.status, got.body)
	}
	if n := s.onlyNotification("after a failed delete"); n.Kind != "dns_record_failed" ||
		n.Message != "shop.example.com was removed, but its DNS record can't be deleted: cloudflare: 503 Service Unavailable" {
		t.Errorf("Notification = %+v, want a dns_record_failed saying the record can't be deleted", n)
	}
	s.cloudflare.fail("")
	s.clock.waitForTimer(t)
	s.clock.advance(5 * time.Minute)
	s.waitForRecords()
}

func TestReaddingADomainWhoseRecordFailedToDeleteKeepsTheRecord(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.cloudflare.fail("503 Service Unavailable")
	s.removeDomain(app, "shop.example.com")
	s.cloudflare.fail("")

	s.mustAddDomain(app, "shop.example.com")
	s.clock.waitForTimer(t)
	s.clock.advance(5 * time.Minute)
	time.Sleep(10 * time.Millisecond)

	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
}

func TestAMoveWhileCloudflareFailsSwitchesTheRecordOnARetry(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.deployNow(app, "")
	s.cloudflare.fail("503 Service Unavailable")

	s.moveToNodeB(app)
	s.runQueued()

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "failed" {
		t.Errorf("dns record after a failed switch = %q, want failed", st)
	}
	s.cloudflare.fail("")
	s.clock.waitForTimer(t)
	s.clock.advance(5 * time.Minute)
	s.waitForRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Managed: true})
}
