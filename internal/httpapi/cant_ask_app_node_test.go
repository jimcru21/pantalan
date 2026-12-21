package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// When Pantalan asks an App Node which Certificate it holds, it holds
// one, holds none, or couldn't be asked: an App Node that doesn't answer
// may hold one. So its Domains' Certificates stay pending, with nothing
// requested or signed for them, until it answers.

// cantBeAsked has agent fail every question about its Certificates at
// once, as when Pantalan gives up waiting for its App Node, until answer.
func cantBeAsked(agent *fakeNodeAgent) (answer func()) {
	answer = agent.certs.stick()
	agent.certs.timeOut()
	return answer
}

// wantPendingAndNotRequested checks that app's hostname is pending, with
// no Notification and nothing requested from agent's authorities.
func (s *seam) wantPendingAndNotRequested(app, hostname string, agent *fakeNodeAgent) {
	s.t.Helper()
	if cert := certificateOf(s.t, s.get("/api/v1/apps/"+app, withToken(adminToken)), hostname); cert["status"] != "pending" {
		s.t.Errorf("the Certificate while its App Node can't be asked = %v, want pending", cert)
	}
	s.wantNoNotification("while its App Node can't be asked")
	time.Sleep(10 * time.Millisecond)
	if agent.certs.requested(hostname) {
		s.t.Errorf("a Certificate for %s was requested while its App Node couldn't be asked", hostname)
	}
}

func TestADomainWhoseAppNodeCantBeAskedStaysPendingUntilItAnswers(t *testing.T) {
	in90Days := func(s *seam) time.Time { return s.clock.Now().Add(90 * 24 * time.Hour) }

	t.Run("one it holds is served as it is, asked again after the first retry delay", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		answer := cantBeAsked(agent)
		s.mustAddDomain(app, "www.shop.example.test")
		s.wantPendingAndNotRequested(app, "www.shop.example.test", agent)

		agent.certs.renew("www.shop.example.test", "letsencrypt", in90Days(s))
		answer()
		s.clock.waitForTimer(t)
		s.clock.advance(5 * time.Minute)

		s.waitForCertificate(app, "www.shop.example.test", "issued")
		if agent.certs.requested("www.shop.example.test") {
			t.Error("node-b requested a Certificate, want the one on its disk served")
		}
	})

	t.Run("one it doesn't hold is requested, at once when its Node agent connects again", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		answer := cantBeAsked(agent)
		s.mustAddDomain(app, "www.shop.example.test")
		s.wantPendingAndNotRequested(app, "www.shop.example.test", agent)

		answer()
		agent.cut()
		agent.reconnect()

		agent.certs.issue(t, "www.shop.example.test", "letsencrypt", in90Days(s))
		s.waitForCertificate(app, "www.shop.example.test", "issued")
	})

	for _, c := range []struct {
		name   string
		change func(s *seam, app string) response
	}{
		{"removing it", func(s *seam, app string) response { return s.removeDomain(app, "www.shop.example.test") }},
		{"turning it off", func(s *seam, app string) response { return s.setEnabled(app, "www.shop.example.test", false) }},
	} {
		t.Run(c.name+" stops Pantalan asking about it", func(t *testing.T) {
			s, app, agent := withAppNodeToStick(t)
			answer := cantBeAsked(agent)
			s.mustAddDomain(app, "www.shop.example.test")
			s.wantPendingAndNotRequested(app, "www.shop.example.test", agent)
			answer()
			if got := c.change(s, app); got.status != http.StatusOK {
				t.Fatalf("%s = %d %q, want 200", c.name, got.status, got.body)
			}

			defer agent.certs.stick()()
			s.clock.advance(time.Hour)
			time.Sleep(10 * time.Millisecond)
			if asked := agent.certs.timesAsked(); asked != 0 {
				t.Errorf("node-b was asked %d times about a Certificate after %s, want none", asked, c.name)
			}
		})
	}

	t.Run("changing its authority asks about the new one", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		answer := cantBeAsked(agent)
		s.mustAddDomain(app, "www.shop.example.test")
		agent.certs.renew("www.shop.example.test", "letsencrypt", in90Days(s))
		answer()
		if got := s.setAuthority(app, "www.shop.example.test", "letsencrypt-staging"); got.status != http.StatusOK {
			t.Fatalf("switch authority = %d %q, want 200", got.status, got.body)
		}
		s.clock.advance(time.Hour)

		agent.certs.issue(t, "www.shop.example.test", "letsencrypt-staging", in90Days(s))
		s.waitForCertificate(app, "www.shop.example.test", "issued")
		if got := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "www.shop.example.test"); got["authority"] == "letsencrypt" {
			t.Errorf("the Certificate = %v, want the new authority's", got)
		}
	})
}

// waitForCertificateAsks counts Pantalan's requests, not the Node agent's
// own certificate lookups when it receives its routes again.
func (s *seam) waitForCertificateAsks(host string, n int) {
	s.t.Helper()
	warning := `msg="ask an App Node for a certificate" domain=` + host + " "
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if asked := strings.Count(s.notifyLog.String(), warning); asked >= n {
			return
		} else if time.Now().After(deadline) {
			s.t.Fatalf("Pantalan asked for %s's certificate %d times within 5s, want at least %d", host, asked, n)
		}
	}
}

func (s *seam) wantOnlyCertificateRetryIn(delay time.Duration) {
	s.t.Helper()
	c := s.clock
	c.waitForTimer(s.t)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.timers) != 1 {
		s.t.Fatalf("pending timers = %d, want one certificate retry", len(c.timers))
	}
	if got := c.timers[0].at.Sub(c.now); got != delay {
		s.t.Fatalf("certificate retry is due in %s, want %s", got, delay)
	}
}

func TestAnAppNodeThatCantBeAskedIsAskedAgainOnceAtATime(t *testing.T) {
	const host = "www.shop.example.test"

	t.Run("its Node agent connecting doesn't add a second retry", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		defer cantBeAsked(agent)()
		s.mustAddDomain(app, host)
		s.wantOnlyCertificateRetryIn(firstRetryDelay)

		agent.cut()
		agent.reconnect()
		s.waitForCertificateAsks(host, 2)
		s.wantOnlyCertificateRetryIn(firstRetryDelay)

		s.clock.advance(firstRetryDelay)
		s.wantOnlyCertificateRetryIn(2 * firstRetryDelay)
	})

	t.Run("once it answers, a failed request waits the first retry delay", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		answer := cantBeAsked(agent)
		s.mustAddDomain(app, host)
		s.wantOnlyCertificateRetryIn(firstRetryDelay)
		s.clock.advance(firstRetryDelay)
		s.wantOnlyCertificateRetryIn(2 * firstRetryDelay)

		answer()
		s.clock.advance(2 * firstRetryDelay)
		agent.certs.fail(t, host, "letsencrypt", "DNS problem: NXDOMAIN")

		s.wantNextRetry(s.waitForCertificate(app, host, "failed"), firstRetryDelay)
	})
}

func TestTheDailyCheckWaitsOnceForAnAppNodeThatCantBeAskedAndKeepsWhatItKnew(t *testing.T) {
	s, app, agent := withAppNodeToStick(t)
	s.mustAddDomain(app, "www.shop.example.test")
	agent.certs.issue(t, "www.shop.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "www.shop.example.test", "issued")
	before := map[string]any{}
	for _, host := range []string{"shop.example.test", "www.shop.example.test"} {
		before[host] = certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), host)["expires_at"]
	}
	// What the disks hold now is near expiry.
	in3Days := s.clock.Now().Add(3 * 24 * time.Hour)
	s.certs.renew("dash.test", "letsencrypt", in3Days)
	agent.certs.renew("shop.example.test", "letsencrypt", in3Days)
	agent.certs.renew("www.shop.example.test", "letsencrypt", in3Days)
	defer cantBeAsked(agent)()

	s.certificates.CheckExpiry(t.Context())

	if asked := agent.certs.timesAsked(); asked != 1 {
		t.Errorf("node-b was asked %d times in one daily check, want once", asked)
	}
	for host, expires := range before {
		if got := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), host); got["status"] != "issued" || got["expires_at"] != expires {
			t.Errorf("%s's Certificate after the check = %v, want still issued, expiring %v", host, got, expires)
		}
	}
	s.waitForDashboardCertificate("failed") // checked on the first Node all the same
}
