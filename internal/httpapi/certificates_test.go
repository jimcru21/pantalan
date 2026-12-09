package httpapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A Domain that's on and has a Let's Encrypt authority gets a Certificate
// requested as soon as it is added, in the background, whether or not its
// App is live. Each Domain's certificate object shows how that stands:
// none, pending, issued (with when it expires) or failed (with the
// authority's error).

// certificateOf is the certificate object of the Domain hostname of the
// App in got.
func certificateOf(t *testing.T, got response, hostname string) map[string]any {
	t.Helper()
	var app struct {
		Domains []struct {
			Hostname    string         `json:"hostname"`
			Certificate map[string]any `json:"certificate"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(got.body), &app); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	for _, d := range app.Domains {
		if d.Hostname == hostname {
			return d.Certificate
		}
	}
	t.Fatalf("body %s has no Domain %s", got.body, hostname)
	return nil
}

// waitForCertificate reads the App until its Domain hostname's
// certificate status is want, and returns the certificate object.
func (s *seam) waitForCertificate(appID, hostname, want string) map[string]any {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		cert := certificateOf(s.t, s.get("/api/v1/apps/"+appID, withToken(adminToken)), hostname)
		if cert["status"] == want {
			return cert
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("certificate of %s = %v, want status %s within 5s", hostname, cert, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *seam) addDomainOn(appID, hostname, authority string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"hostname":%q,"certificate_authority":%q}`, hostname, authority)
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/domains", body, withToken(adminToken))
}

func TestAFailedCertificateRequestShowsTheAuthoritysError(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	s.certs.fail(t, "shop.test", "letsencrypt", "DNS problem: NXDOMAIN looking up A for shop.test")

	cert := s.waitForCertificate(app, "shop.test", "failed")
	if cert["error"] != "DNS problem: NXDOMAIN looking up A for shop.test" || cert["expires_at"] != nil {
		t.Errorf("failed certificate = %v, want the authority's error and no expires_at", cert)
	}
}

func TestADomainOnNoneGetsNoCertificate(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")

	got := s.addDomainOn(app, "shop.test", "none")
	if cert := certificateOf(t, got, "shop.test"); got.status != http.StatusCreated || cert["status"] != "none" {
		t.Errorf("add a Domain on none = %d %q, want 201 with certificate status none", got.status, got.body)
	}
	if s.certs.requested("shop.test") {
		t.Error("a Certificate was requested for a Domain on none")
	}
}

func TestADomainThatsOffGetsNoCertificate(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.addDomainOn(app, "shop.test", "none")
	s.setEnabled(app, "shop.test", false)

	got := s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/shop.test", `{"certificate_authority":"letsencrypt"}`, withToken(adminToken))
	if cert := certificateOf(t, got, "shop.test"); got.status != http.StatusOK || cert["status"] != "none" {
		t.Errorf("switch a Domain that's off to letsencrypt = %d %q, want 200 with certificate status none", got.status, got.body)
	}
	if s.certs.requested("shop.test") {
		t.Error("a Certificate was requested for a Domain that's off")
	}
}

func TestADomainTurnedOffWhileItsCertificateIsPendingGetsNone(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	got := s.setEnabled(app, "shop.test", false)
	if cert := certificateOf(t, got, "shop.test"); cert["status"] != "none" {
		t.Errorf("turn off = %v, want certificate status none", cert)
	}
	s.certs.issue(t, "shop.test", "letsencrypt", time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC))
	time.Sleep(10 * time.Millisecond) // let the answer land, if it were to
	if cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.test"); cert["status"] != "none" {
		t.Errorf("certificate once the request made before turning off came back = %v, want status none", cert)
	}
}

func TestARestartKeepsEachCertificateHeldAndRequestsTheRest(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	expires := time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC)
	s.mustAddDomain(app, "kept.shop.test")
	s.certs.issue(t, "kept.shop.test", "letsencrypt", expires)
	s.waitForCertificate(app, "kept.shop.test", "issued")
	s.mustAddDomain(app, "old.shop.test")
	old := s.clock.Now().Add(3 * 24 * time.Hour) // renewal has been failing for weeks
	s.certs.issue(t, "old.shop.test", "letsencrypt", old)
	s.waitForCertificate(app, "old.shop.test", "failed")
	s.addDomainOn(app, "fresh.shop.test", "letsencrypt-staging")
	s.addDomainOn(app, "plain.shop.test", "none")
	s.addDomainOn(app, "parked.shop.test", "none")
	s.setEnabled(app, "parked.shop.test", false)
	s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/parked.shop.test", `{"certificate_authority":"letsencrypt"}`, withToken(adminToken))

	s.restartCertificates()

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if cert := certificateOf(t, got, "kept.shop.test"); cert["status"] != "issued" || cert["expires_at"] != expires.Format(time.RFC3339) {
		t.Errorf("certificate held before the restart = %v, want issued at once, expiring %s", cert, expires.Format(time.RFC3339))
	}
	if cert := certificateOf(t, got, "old.shop.test"); cert["status"] != "issued" || cert["expires_at"] != old.Format(time.RFC3339) {
		t.Errorf("certificate held near expiry before the restart = %v, want issued, expiring %s: the daily check judges expiry", cert, old.Format(time.RFC3339))
	}
	if s.certs.requested("old.shop.test") {
		t.Error("a Certificate held near expiry was requested again at the restart")
	}
	for _, host := range []string{"plain.shop.test", "parked.shop.test"} {
		if cert := certificateOf(t, got, host); cert["status"] != "none" {
			t.Errorf("certificate of %s after the restart = %v, want status none", host, cert)
		}
		if s.certs.requested(host) {
			t.Errorf("a Certificate was requested for %s after the restart", host)
		}
	}
	if cert := certificateOf(t, got, "fresh.shop.test"); cert["status"] != "pending" {
		t.Errorf("certificate never issued before the restart = %v, want pending", cert)
	}
	s.certs.issue(t, "fresh.shop.test", "letsencrypt-staging", expires)
	s.waitForCertificate(app, "fresh.shop.test", "issued")
}

func TestADomainAddedToAnAppNeverDeployedGetsItsCertificateInTheBackground(t *testing.T) {
	for _, authority := range []string{"letsencrypt", "letsencrypt-staging"} {
		t.Run(authority, func(t *testing.T) {
			s := newSeam(t)
			app := s.createPrivateApp("shop")

			got := s.addDomainOn(app, "shop.test", authority)
			if got.status != http.StatusCreated || certificateOf(t, got, "shop.test")["status"] != "pending" {
				t.Fatalf("add a Domain = %d %q, want 201 with its certificate pending", got.status, got.body)
			}
			expires := time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC)
			s.certs.issue(t, "shop.test", authority, expires)

			cert := s.waitForCertificate(app, "shop.test", "issued")
			if cert["expires_at"] != expires.Format(time.RFC3339) || cert["error"] != nil {
				t.Errorf("issued certificate = %v, want expires_at %s and no error", cert, expires.Format(time.RFC3339))
			}
		})
	}
}

// Without its HTTPS listener (its address couldn't be bound), Pantalan
// serves Apps over plain HTTP only: a Let's Encrypt Domain shows failed,
// is never requested, and has no Certificate, so the proxy neither sends
// it to https nor redirects to it over https.
func TestWithoutHTTPSALetsEncryptDomainFailsAndIsNeverRequested(t *testing.T) {
	s := newSeam(t, withoutHTTPS(errors.New("listen tcp :443: bind: address already in use")))
	app := s.createPrivateApp("shop")
	s.certs.renew("held.shop.test", "letsencrypt", time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC))

	for _, host := range []string{"shop.test", "held.shop.test"} {
		got := s.addDomainOn(app, host, "letsencrypt")
		cert := certificateOf(t, got, host)
		if got.status != http.StatusCreated || cert["status"] != "failed" || cert["expires_at"] != nil {
			t.Errorf("add %s without HTTPS = %d %v, want 201 with its certificate failed and no expires_at", host, got.status, cert)
		}
		if msg, _ := cert["error"].(string); !strings.Contains(msg, "HTTPS") || !strings.Contains(msg, "address already in use") {
			t.Errorf("error of %s without HTTPS = %q, want it to say HTTPS isn't served, and why", host, msg)
		}
		s.wantNoRequest(host, "without HTTPS")
		if served := s.servedOverHTTPS(host); served != "" {
			t.Errorf("HTTPS serves %q for %s while there is no HTTPS listener, want nothing", served, host)
		}
	}

	s.restartCertificates()
	cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "held.shop.test")
	if cert["status"] != "failed" || s.servedOverHTTPS("held.shop.test") != "" {
		t.Errorf("certificate held at a restart without HTTPS = %v, want failed and not served", cert)
	}
	s.wantNoRequest("shop.test", "a restart without HTTPS")
}
