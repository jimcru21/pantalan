package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

// A Certificate request that failed is retried on its own: after 5
// minutes, then each time twice as long, up to an hour, forever. The
// Admin can retry at once, and any change that should yield a
// Certificate retries at once too; either starts the delays over.

// retryCertificate is the Retry now button.
func (s *seam) retryCertificate(appID, hostname string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/domains/"+hostname+"/certificate/retry", "", withToken(adminToken))
}

// failAndWait fails the request waiting for hostname's Certificate from
// authority and returns the certificate object once it shows failed.
func (s *seam) failAndWait(appID, hostname, authority string) map[string]any {
	s.t.Helper()
	s.certs.fail(s.t, hostname, authority, "DNS problem: NXDOMAIN")
	return s.waitForCertificate(appID, hostname, "failed")
}

// wantNextRetry checks that cert says the next retry is after delay.
func (s *seam) wantNextRetry(cert map[string]any, delay time.Duration) {
	s.t.Helper()
	if want := s.clock.Now().Add(delay).Format(time.RFC3339); cert["next_retry_at"] != want {
		s.t.Errorf("failed certificate = %v, want next_retry_at %s (in %s)", cert, want, delay)
	}
}

// wantNoRequest checks that no Certificate for hostname is requested,
// giving a request that were to come a moment to arrive.
func (s *seam) wantNoRequest(hostname, when string) {
	s.t.Helper()
	time.Sleep(10 * time.Millisecond)
	if s.certs.requested(hostname) {
		s.t.Errorf("%s: a Certificate for %s was requested", when, hostname)
	}
}

func TestAFailedCertificateIsRetriedAfterFiveMinutesThenTwiceAsLongUpToAnHourForever(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	var attempts []time.Time
	for _, delay := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour, time.Hour} {
		attempts = append(attempts, s.clock.Now())
		cert := s.failAndWait(app, "shop.test", "letsencrypt")
		s.wantNextRetry(cert, delay)

		s.clock.advance(delay - time.Second)
		s.wantNoRequest("shop.test", "a second before the retry")
		s.clock.advance(time.Second)
		if got := s.waitForCertificate(app, "shop.test", "pending"); got["error"] != nil || got["next_retry_at"] != nil {
			t.Errorf("certificate being retried = %v, want pending, with no error or next_retry_at", got)
		}
	}
	// Let's Encrypt allows 5 failed validations per hostname per hour.
	for i, start := range attempts {
		n := 0
		for _, at := range attempts[i:] {
			if at.Sub(start) < time.Hour {
				n++
			}
		}
		if n >= 5 {
			t.Errorf("%d requests in the hour from %s, want fewer than 5", n, start)
		}
	}
}

// The retry a stopped Pantalan had scheduled doesn't run: the one started
// since requests the Certificate at its start, and only then.
func TestACertificateRetryScheduledBeforeARestartDoesntRunAfterIt(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.failAndWait(app, "shop.test", "letsencrypt")

	s.restart()

	s.certs.issue(t, "shop.test", "letsencrypt", time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC))
	s.waitForCertificate(app, "shop.test", "issued")
	s.clock.advance(5 * time.Minute)
	s.wantNoRequest("shop.test", "once the retry scheduled before the restart was due")
}

func TestRetryNowRequestsAFailedCertificateAtOnceAndStartsTheDelaysOver(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	for _, delay := range []time.Duration{5 * time.Minute, 10 * time.Minute} {
		s.failAndWait(app, "shop.test", "letsencrypt")
		s.clock.advance(delay)
	}
	s.failAndWait(app, "shop.test", "letsencrypt") // next retry in 20 minutes

	got := s.retryCertificate(app, "shop.test")
	if got.status != http.StatusOK || certificateOf(t, got, "shop.test")["status"] != "pending" {
		t.Fatalf("retry now = %d %q, want 200 with the certificate pending", got.status, got.body)
	}
	s.wantNextRetry(s.failAndWait(app, "shop.test", "letsencrypt"), 5*time.Minute)

	s.clock.advance(20 * time.Minute) // the retry due before Retry now
	s.certs.fail(t, "shop.test", "letsencrypt", "DNS problem: NXDOMAIN")
	s.wantNoRequest("shop.test", "after the one retry due 5 minutes after Retry now")
}

func TestRetryNowIsRefusedForADomainThatsOffOrOnNone(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.addDomainOn(app, "plain.shop.test", "none")
	s.addDomainOn(app, "parked.shop.test", "none")
	s.setEnabled(app, "parked.shop.test", false)
	s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/parked.shop.test", `{"certificate_authority":"letsencrypt"}`, withToken(adminToken))

	for host, field := range map[string]string{"plain.shop.test": "certificate_authority", "parked.shop.test": "enabled"} {
		got := s.retryCertificate(app, host)
		if got.status != http.StatusConflict || fieldOf(t, got) != field {
			t.Errorf("retry now for %s = %d %q, want 409 about %s", host, got.status, got.body, field)
		}
	}
	s.wantNoRequest("plain.shop.test", "retry now on none")
	s.wantNoRequest("parked.shop.test", "retry now while off")
	if got := s.retryCertificate(app, "nope.shop.test"); got.status != http.StatusNotFound {
		t.Errorf("retry now for a Domain the App lacks = %d %q, want 404", got.status, got.body)
	}
}

func TestTurningADomainOnOrSwitchingItsAuthorityRetriesAtOnceAndStartsTheDelaysOver(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.failAndWait(app, "shop.test", "letsencrypt")
	s.clock.advance(5 * time.Minute)
	s.failAndWait(app, "shop.test", "letsencrypt") // next retry in 10 minutes

	got := s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/shop.test", `{"certificate_authority":"letsencrypt-staging"}`, withToken(adminToken))
	if cert := certificateOf(t, got, "shop.test"); cert["status"] != "pending" {
		t.Errorf("switch authority = %v, want the certificate pending at once", cert)
	}
	s.wantNextRetry(s.failAndWait(app, "shop.test", "letsencrypt-staging"), 5*time.Minute)

	s.setEnabled(app, "shop.test", false)
	if cert := certificateOf(t, s.setEnabled(app, "shop.test", true), "shop.test"); cert["status"] != "pending" {
		t.Errorf("turn back on = %v, want the certificate pending at once", cert)
	}
	s.wantNextRetry(s.failAndWait(app, "shop.test", "letsencrypt-staging"), 5*time.Minute)
}

func TestRetriesStopWhenTheDomainIsRemovedTurnedOffOrSwitchedToNone(t *testing.T) {
	for name, stop := range map[string]func(s *seam, app string){
		"removed":    func(s *seam, app string) { s.removeDomain(app, "shop.test") },
		"turned off": func(s *seam, app string) { s.setEnabled(app, "shop.test", false) },
		"switched to none": func(s *seam, app string) {
			s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/shop.test", `{"certificate_authority":"none"}`, withToken(adminToken))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			app := s.createPrivateApp("shop")
			s.mustAddDomain(app, "shop.test")
			s.failAndWait(app, "shop.test", "letsencrypt")

			stop(s, app)
			s.clock.advance(time.Hour)
			s.wantNoRequest("shop.test", "once the retry was due")
		})
	}
}

// autocert renews a Certificate on its own and tells no one when that
// fails, so the daily maintenance tick checks what is held: a Domain turns
// failed only once its Certificate is near expiry.
func TestTheDailyCheckFailsADomainWhoseCertificateIsNearExpiry(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	expires := s.clock.Now().Add(60 * 24 * time.Hour)
	s.certs.issue(t, "shop.test", "letsencrypt", expires)
	s.waitForCertificate(app, "shop.test", "issued")

	s.clock.advance(40 * 24 * time.Hour) // renewal, 30 days before expiry, has been failing
	s.certificates.CheckExpiry(t.Context())
	if cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.test"); cert["status"] != "issued" {
		t.Errorf("certificate 20 days before expiry = %v, want still issued", cert)
	}

	s.clock.advance(14 * 24 * time.Hour)
	s.certificates.CheckExpiry(t.Context())
	cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.test")
	if cert["status"] != "failed" || cert["expires_at"] != expires.Format(time.RFC3339) || cert["error"] == nil {
		t.Errorf("certificate 6 days before expiry = %v, want failed, with an error and expires_at %s", cert, expires.Format(time.RFC3339))
	}
	s.wantNextRetry(cert, 5*time.Minute)
	if _, served := s.certificates.Lookup("shop.test"); !served {
		t.Error("a Certificate near expiry is no longer served over HTTPS")
	}

	renewed := s.clock.Now().Add(90 * 24 * time.Hour)
	s.clock.advance(5 * time.Minute)
	s.certs.issue(t, "shop.test", "letsencrypt", renewed)
	if cert := s.waitForCertificate(app, "shop.test", "issued"); cert["expires_at"] != renewed.Format(time.RFC3339) {
		t.Errorf("certificate once renewed = %v, want expires_at %s", cert, renewed.Format(time.RFC3339))
	}
}

func TestTheDailyCheckShowsACertificateRenewedMeanwhile(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.certs.issue(t, "shop.test", "letsencrypt", s.clock.Now().Add(60*24*time.Hour))
	s.waitForCertificate(app, "shop.test", "issued")

	s.clock.advance(35 * 24 * time.Hour)
	renewed := s.clock.Now().Add(90 * 24 * time.Hour)
	s.certs.renew("shop.test", "letsencrypt", renewed)
	s.certificates.CheckExpiry(t.Context())

	cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.test")
	if cert["status"] != "issued" || cert["expires_at"] != renewed.Format(time.RFC3339) {
		t.Errorf("certificate renewed in the background = %v, want issued, expiring %s", cert, renewed.Format(time.RFC3339))
	}
}

func TestRetryNowRequestsACertificateNearExpiryAgain(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	expires := s.clock.Now().Add(3 * 24 * time.Hour)
	s.certs.issue(t, "shop.test", "letsencrypt", expires)
	s.waitForCertificate(app, "shop.test", "failed")

	got := s.retryCertificate(app, "shop.test")
	if cert := certificateOf(t, got, "shop.test"); cert["status"] != "pending" || cert["expires_at"] != expires.Format(time.RFC3339) {
		t.Errorf("retry now of a Certificate near expiry = %v, want pending, still serving the one expiring %s", cert, expires.Format(time.RFC3339))
	}
	renewed := s.clock.Now().Add(90 * 24 * time.Hour)
	s.certs.issue(t, "shop.test", "letsencrypt", renewed)
	s.waitForCertificate(app, "shop.test", "issued")
}
