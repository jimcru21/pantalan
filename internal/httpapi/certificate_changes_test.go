package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// What happens to a Domain's Certificate once it has one, as the Admin
// changes the Domain: switching between Let's Encrypt and its staging
// environment serves the old Certificate until the new one is issued;
// none and off stop HTTPS at once but keep the files, so switching or
// turning back reuses them; removing the Domain, or deleting its App,
// deletes its files under both authorities.

// servedOverHTTPS is the authority whose Certificate the HTTPS listener
// serves for hostname, "" when it serves none.
func (s *seam) servedOverHTTPS(hostname string) string {
	s.t.Helper()
	authority, issued := s.certificates.Lookup(hostname)
	if !issued {
		return ""
	}
	return string(authority)
}

func (s *seam) setAuthority(appID, hostname, authority string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"certificate_authority":%q}`, authority)
	return s.do(http.MethodPatch, "/api/v1/apps/"+appID+"/domains/"+hostname, body, withToken(adminToken))
}

// issuedDomain adds hostname to a new App with authority and issues its
// Certificate, and returns the App's ID.
func (s *seam) issuedDomain(hostname, authority string) string {
	s.t.Helper()
	app := s.createPrivateApp("shop")
	s.addDomainOn(app, hostname, authority)
	s.certs.issue(s.t, hostname, authority, time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC))
	s.waitForCertificate(app, hostname, "issued")
	return app
}

func TestSwitchingAuthorityServesTheOldCertificateUntilTheNewOneIsIssued(t *testing.T) {
	for _, c := range []struct{ from, to string }{
		{"letsencrypt-staging", "letsencrypt"},
		{"letsencrypt", "letsencrypt-staging"},
	} {
		t.Run(c.from+" to "+c.to, func(t *testing.T) {
			s := newSeam(t)
			app := s.issuedDomain("shop.test", c.from)

			got := s.setAuthority(app, "shop.test", c.to)
			old := time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339) // see issuedDomain
			if cert := certificateOf(t, got, "shop.test"); got.status != http.StatusOK || cert["status"] != "pending" || cert["expires_at"] != old {
				t.Errorf("switch to %s = %d %q, want 200 with certificate status pending, expires_at %s: the old one is served", c.to, got.status, got.body, old)
			}
			if served := s.servedOverHTTPS("shop.test"); served != c.from {
				t.Errorf("HTTPS serves %q while the switch is pending, want the old Certificate from %s", served, c.from)
			}

			expires := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
			s.certs.issue(t, "shop.test", c.to, expires)
			cert := s.waitForCertificate(app, "shop.test", "issued")
			if cert["expires_at"] != expires.Format(time.RFC3339) {
				t.Errorf("certificate once switched = %v, want the new one, expiring %s", cert, expires.Format(time.RFC3339))
			}
			if served := s.servedOverHTTPS("shop.test"); served != c.to {
				t.Errorf("HTTPS serves %q once the new Certificate is issued, want %s", served, c.to)
			}
		})
	}
}

func TestSwitchingToNoneStopsHTTPSAtOnceAndSwitchingBackReusesTheCertificate(t *testing.T) {
	s := newSeam(t)
	app := s.issuedDomain("shop.test", "letsencrypt")

	got := s.setAuthority(app, "shop.test", "none")
	if cert := certificateOf(t, got, "shop.test"); got.status != http.StatusOK || cert["status"] != "none" {
		t.Errorf("switch to none = %d %q, want 200 with certificate status none", got.status, got.body)
	}
	if served := s.servedOverHTTPS("shop.test"); served != "" {
		t.Errorf("HTTPS serves %q for a Domain switched to none, want nothing", served)
	}

	got = s.setAuthority(app, "shop.test", "letsencrypt")
	if cert := certificateOf(t, got, "shop.test"); cert["status"] != "issued" {
		t.Errorf("switch back to letsencrypt = %v, want the Certificate kept on disk issued at once", cert)
	}
	if s.certs.requested("shop.test") {
		t.Error("switching back requested a new Certificate, want the one on disk reused")
	}
	if served := s.servedOverHTTPS("shop.test"); served != "letsencrypt" {
		t.Errorf("HTTPS serves %q once switched back, want letsencrypt", served)
	}
}

func TestTurningADomainOffStopsHTTPSAtOnceAndTurningItOnReusesTheCertificate(t *testing.T) {
	s := newSeam(t)
	app := s.issuedDomain("shop.test", "letsencrypt")

	got := s.setEnabled(app, "shop.test", false)
	if cert := certificateOf(t, got, "shop.test"); got.status != http.StatusOK || cert["status"] != "none" {
		t.Errorf("turn off = %d %q, want 200 with certificate status none", got.status, got.body)
	}
	if served := s.servedOverHTTPS("shop.test"); served != "" {
		t.Errorf("HTTPS serves %q for a Domain that's off, want nothing", served)
	}
	s.setAuthority(app, "shop.test", "letsencrypt-staging")
	s.setAuthority(app, "shop.test", "letsencrypt")
	if s.certs.requested("shop.test") {
		t.Error("a Certificate was requested for a Domain that's off")
	}

	got = s.setEnabled(app, "shop.test", true)
	if cert := certificateOf(t, got, "shop.test"); cert["status"] != "issued" {
		t.Errorf("turn back on = %v, want the Certificate kept on disk issued at once", cert)
	}
	if s.certs.requested("shop.test") {
		t.Error("turning back on requested a new Certificate, want the one on disk reused")
	}
	if served := s.servedOverHTTPS("shop.test"); served != "letsencrypt" {
		t.Errorf("HTTPS serves %q once turned back on, want letsencrypt", served)
	}
}

// heldBy is whether a Certificate for hostname from authority is on disk:
// adding the Domain on authority to a new App issues it at once.
func (s *seam) heldBy(hostname, authority string) bool {
	s.t.Helper()
	probe := s.createPrivateApp("probe")
	defer s.do(http.MethodDelete, "/api/v1/apps/"+probe, "", withToken(adminToken))
	got := s.addDomainOn(probe, hostname, authority)
	if got.status != http.StatusCreated {
		s.t.Fatalf("add %s on %s = %d %q, want 201", hostname, authority, got.status, got.body)
	}
	return certificateOf(s.t, got, hostname)["status"] == "issued"
}

func TestRemovingADomainDeletesItsCertificatesUnderBothAuthorities(t *testing.T) {
	s := newSeam(t)
	app := s.issuedDomain("shop.test", "letsencrypt-staging")
	s.setAuthority(app, "shop.test", "letsencrypt")
	s.certs.issue(t, "shop.test", "letsencrypt", time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC))
	s.waitForCertificate(app, "shop.test", "issued")

	if got := s.removeDomain(app, "shop.test"); got.status != http.StatusOK {
		t.Fatalf("remove = %d %q, want 200", got.status, got.body)
	}
	if served := s.servedOverHTTPS("shop.test"); served != "" {
		t.Errorf("HTTPS serves %q for a removed Domain, want nothing", served)
	}
	for _, authority := range []string{"letsencrypt", "letsencrypt-staging"} {
		if s.heldBy("shop.test", authority) {
			t.Errorf("the removed Domain's Certificate from %s is still on disk", authority)
		}
	}
}

func TestDeletingAnAppDeletesItsDomainsCertificatesUnderBothAuthorities(t *testing.T) {
	s := newSeam(t)
	app := s.issuedDomain("shop.test", "letsencrypt-staging")
	s.setAuthority(app, "shop.test", "letsencrypt")
	s.certs.issue(t, "shop.test", "letsencrypt", time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC))
	s.waitForCertificate(app, "shop.test", "issued")

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete the App = %d %q, want 204", got.status, got.body)
	}
	if served := s.servedOverHTTPS("shop.test"); served != "" {
		t.Errorf("HTTPS serves %q for a Domain of a deleted App, want nothing", served)
	}
	for _, authority := range []string{"letsencrypt", "letsencrypt-staging"} {
		if s.heldBy("shop.test", authority) {
			t.Errorf("the deleted App's Certificate from %s is still on disk", authority)
		}
	}
}
