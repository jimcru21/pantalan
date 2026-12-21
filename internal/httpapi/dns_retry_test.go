package httpapi_test

import (
	"net/http"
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

func TestARestartDoesNotDropTheSourceOfAMoveWithFailedDNS(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.deployNow(app, "")
	previous := s.liveContainer(app)
	upstream := s.router.table()["shop.example.com"]
	s.cloudflare.fail("unavailable")
	node, _, agent := s.readyAppNode("new")
	agent.publicIP.set(nodeBIP)
	s.backendOn(node)
	if got := s.moveNode(app, node); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %q", got.status, got.body)
	}
	s.runQueued()
	s.restart()
	s.wantRoutes("after restart during the DNS outage", map[string]string{"shop.example.com": upstream})
	if !s.running(previous) {
		t.Fatal("restart removed a container that is still in DNS")
	}
}

func TestAMoveWhileCloudflareFailsSwitchesTheRecordOnARetry(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.mustAddDomain(app, "other.example.com")
	s.mustAddDomain(app, "manual.example.test")
	s.deployNow(app, "")
	previous := s.liveContainer(app)
	upstream := s.router.table()["shop.example.com"]
	s.cloudflare.mu.Lock()
	s.cloudflare.failWriteHost = "shop.example.com"
	s.cloudflare.mu.Unlock()

	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)
	s.backendOn(node)
	if got := s.moveNode(app, node); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %q, want accepted", got.status, got.body)
	}
	s.runQueued()

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "failed" {
		t.Errorf("dns record after a failed switch = %q, want failed", st)
	}
	s.wantRoutes("while the managed DNS write is failing", map[string]string{"shop.example.com": upstream})
	if !s.running(previous) {
		t.Fatal("the previous container was removed while a managed record still points at it")
	}
	written := fakeRecord{Zone: "z1", ID: "rec2", Type: "A", Name: "other.example.com", Content: nodeBIP, Managed: true}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"), written)

	s.cloudflare.mu.Lock()
	s.cloudflare.failWriteHost = ""
	s.cloudflare.mu.Unlock()
	s.clock.waitForTimer(t)
	s.clock.advance(5 * time.Minute)
	s.waitForRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Managed: true}, written)
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		_, err := s.runtime.Running(t.Context(), previous)
		if err != nil && len(s.router.table()) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the old route or container still exists after DNS recovered: routes=%v, container error=%v", s.router.table(), err)
		}
	}
}
