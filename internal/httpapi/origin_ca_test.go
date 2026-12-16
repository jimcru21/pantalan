package httpapi_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Cloudflare Origin CA is a Certificate authority for a Domain in a zone
// the Cloudflare Connection sees, when its token has SSL and
// Certificates Edit. Pantalan makes the key and CSR, has Cloudflare sign
// a 15-year Certificate and serves it, and proxies the Domain's record
// through Cloudflare. It renews it from 30 days before expiry, and
// revokes it once the Domain is removed or leaves the authority.

const originCA = "cloudflare-origin-ca"

// fifteenYears is how long an Origin CA Certificate is valid.
const fifteenYears = 5475 * 24 * time.Hour

// proxiedRecord is the marked A record Pantalan keeps for hostname in zone,
// through Cloudflare's proxy.
func proxiedRecord(zone, id, hostname string) fakeRecord {
	r := marked(zone, id, hostname)
	r.Proxied = true
	return r
}

// originDomain adds hostname, on Cloudflare Origin CA, to a new App and
// waits for its Certificate, and returns the App's ID.
func (s *seam) originDomain(hostname string) string {
	s.t.Helper()
	app := s.createPrivateApp("shop")
	if got := s.addDomainOn(app, hostname, originCA); got.status != http.StatusCreated {
		s.t.Fatalf("add %s on %s = %d %s, want 201", hostname, originCA, got.status, got.body)
	}
	s.waitForCertificate(app, hostname, "issued")
	return app
}

func TestAnOriginCADomainRemovedWhileItsCertificateIsSignedKeepsNoCertificate(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	release := s.cloudflare.stick("SignOriginCertificate")
	defer release()
	if got := s.addDomainOn(app, "shop.example.com", originCA); got.status != http.StatusCreated {
		t.Fatalf("add shop.example.com on %s = %d %s, want 201", originCA, got.status, got.body)
	}
	s.cloudflare.waitAsked(t)

	removed := inBackground(func() response { return s.removeDomain(app, "shop.example.com") })
	time.Sleep(10 * time.Millisecond)
	release()

	if r := waitFor(t, removed); r.status != http.StatusOK {
		t.Fatalf("remove shop.example.com = %d %q, want 200", r.status, r.body)
	}
	time.Sleep(10 * time.Millisecond) // for a signing that were to go on
	if _, held, _ := s.certs.Held(t.Context(), "shop.example.com", originCA); held {
		t.Error("the first Node holds an Origin CA Certificate for the removed shop.example.com")
	}
	if signed, revoked := s.cloudflare.originCertificates(); len(signed) != len(revoked) {
		t.Errorf("Cloudflare signed %q and revoked %q, want every Certificate signed revoked", signed, revoked)
	}
}

// waitForRevoked waits for Cloudflare to have revoked the Origin CA
// certificates with serials want, and no other.
func (s *seam) waitForRevoked(want ...string) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, revoked := s.cloudflare.originCertificates()
		if slices.Equal(revoked, want) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("revoked = %q, want %q within 5s", revoked, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPickingCloudflareOriginCAGetsA15YearCertificateSignedByCloudflareAndServesIt(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")

	got := s.addDomainOn(app, "shop.example.com", originCA)

	if got.status != http.StatusCreated || authoritiesIn(t, got)["shop.example.com"] != originCA {
		t.Fatalf("add on %s = %d %s, want 201 with that authority", originCA, got.status, got.body)
	}
	cert := s.waitForCertificate(app, "shop.example.com", "issued")
	if want := s.clock.Now().Add(fifteenYears).UTC().Format(time.RFC3339); cert["expires_at"] != want {
		t.Errorf("certificate = %v, want issued, expiring %s, in 15 years", cert, want)
	}
	if signed, _ := s.cloudflare.originCertificates(); !slices.Equal(signed, []string{"shop.example.com"}) {
		t.Errorf("Cloudflare signed %q, want one for shop.example.com", signed)
	}
	if served := s.servedOverHTTPS("shop.example.com"); served != originCA {
		t.Errorf("HTTPS serves %q, want the Origin CA Certificate", served)
	}
}

func TestTheRecordIsProxiedOnOriginCAAndUnproxiedOnAnyOtherAuthority(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	if got := s.addDomain(app, "shop.example.com"); authoritiesIn(t, got)["shop.example.com"] != "letsencrypt" {
		t.Fatalf("add = %d %s, want letsencrypt, the default", got.status, got.body)
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"))

	if got := s.setAuthority(app, "shop.example.com", originCA); got.status != http.StatusOK {
		t.Fatalf("switch to %s = %d %s", originCA, got.status, got.body)
	}
	s.wantRecords(proxiedRecord("z1", "rec1", "shop.example.com"))

	if got := s.setAuthority(app, "shop.example.com", "letsencrypt-staging"); got.status != http.StatusOK {
		t.Fatalf("switch to letsencrypt-staging = %d %s", got.status, got.body)
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
}

func TestSwitchingAwayFromOriginCARevokesItsCertificate(t *testing.T) {
	for _, to := range []string{"letsencrypt", "none"} {
		t.Run(to, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain("shop.example.com")

			if got := s.setAuthority(app, "shop.example.com", to); got.status != http.StatusOK {
				t.Fatalf("switch to %s = %d %s", to, got.status, got.body)
			}

			s.waitForRevoked("1")
			if served := s.servedOverHTTPS("shop.example.com"); served == originCA {
				t.Error("HTTPS still serves the revoked Origin CA Certificate")
			}
			s.setAuthority(app, "shop.example.com", originCA)
			s.waitForCertificate(app, "shop.example.com", "issued")
			if signed, _ := s.cloudflare.originCertificates(); len(signed) != 2 {
				t.Errorf("switching back signed %q, want a new Certificate, not the revoked one reused", signed)
			}
		})
	}
}

func TestRemovingAnOriginCADomainRevokesItsCertificate(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")

	if got := s.removeDomain(app, "shop.example.com"); got.status != http.StatusOK {
		t.Fatalf("remove = %d %s", got.status, got.body)
	}

	s.waitForRevoked("1")
	s.addDomainOn(app, "shop.example.com", originCA)
	s.waitForCertificate(app, "shop.example.com", "issued")
	if signed, _ := s.cloudflare.originCertificates(); len(signed) != 2 {
		t.Errorf("adding it again signed %q, want a new Certificate, not the revoked one reused", signed)
	}
}

func TestAFailedRevokeStillCompletesTheChange(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")
	s.cloudflare.fail("Internal error")

	if got := s.removeDomain(app, "shop.example.com"); got.status != http.StatusOK || len(authoritiesIn(t, got)) != 0 {
		t.Errorf("remove while Cloudflare fails = %d %s, want 200 without the Domain", got.status, got.body)
	}
}

func TestOriginCARenewsFrom30DaysBeforeExpiry(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")

	s.clock.advance(fifteenYears - 31*24*time.Hour)
	s.certificates.CheckExpiry(t.Context())
	if signed, _ := s.cloudflare.originCertificates(); len(signed) != 1 {
		t.Errorf("31 days before expiry, Cloudflare signed %q, want no renewal yet", signed)
	}

	s.clock.advance(2 * 24 * time.Hour)
	s.certificates.CheckExpiry(t.Context())
	renewed := s.clock.Now().Add(fifteenYears).UTC().Format(time.RFC3339)
	deadline := time.Now().Add(5 * time.Second)
	for {
		cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com")
		if cert["status"] == "issued" && cert["expires_at"] == renewed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("certificate 29 days before expiry = %v, want renewed, expiring %s", cert, renewed)
		}
		time.Sleep(time.Millisecond)
	}
	if served := s.servedOverHTTPS("shop.example.com"); served != originCA {
		t.Errorf("HTTPS serves %q once renewed, want the Origin CA Certificate", served)
	}
}

func TestAFailedOriginCARequestNotifies(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("Internal error")
	app := s.createPrivateApp("shop")

	s.addDomainOn(app, "shop.example.com", originCA)

	cert := s.waitForCertificate(app, "shop.example.com", "failed")
	if !strings.Contains(cert["error"].(string), "Internal error") {
		t.Errorf("certificate = %v, want Cloudflare's error", cert)
	}
	// The DNS record's write fails too and notifies of its own.
	ns := s.listNotifications()
	if !slices.ContainsFunc(ns, func(n notification) bool { return n.Kind == "certificate_failed" && n.Subject.AppID == app }) {
		t.Errorf("Notifications = %+v, want a certificate_failed of shop.example.com", ns)
	}
}

// As with Let's Encrypt, a renewal that keeps failing turns the Domain
// failed, and notifies, only once its Certificate is near expiry.
func TestWithTheConnectionRemovedTheCertificateKeepsServingAndFailsNearExpiryNotifyingItIsGone(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")

	if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("remove the Connection = %d %s", got.status, got.body)
	}
	if served := s.servedOverHTTPS("shop.example.com"); served != originCA {
		t.Errorf("HTTPS serves %q once the Connection is removed, want the Origin CA Certificate still", served)
	}

	s.clock.advance(fifteenYears - 29*24*time.Hour)
	s.certificates.CheckExpiry(t.Context())
	time.Sleep(10 * time.Millisecond) // the renewal fails in the background
	if cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); cert["status"] != "issued" {
		t.Errorf("certificate 29 days before expiry, its renewal failed = %v, want still issued", cert)
	}
	s.wantNoNotification("29 days before expiry")

	s.clock.advance(23 * 24 * time.Hour)
	s.certificates.CheckExpiry(t.Context())

	s.waitForCertificate(app, "shop.example.com", "failed")
	if n := s.onlyNotification("after a renewal without the Connection"); n.Kind != "certificate_failed" || !strings.Contains(n.Message, "Cloudflare Connection") {
		t.Errorf("Notification = %+v, want a certificate_failed saying the Cloudflare Connection is gone", n)
	}
	if served := s.servedOverHTTPS("shop.example.com"); served != originCA {
		t.Errorf("HTTPS serves %q after the failed renewal, want the Origin CA Certificate still", served)
	}
}

func TestOriginCAIsRefusedOutsideAVisibleZoneOrWithoutSSLAndCertificatesEdit(t *testing.T) {
	for name, c := range map[string]struct {
		hostname string
		missing  []domain.CloudflarePermission
		connect  bool
	}{
		"no Connection":                {hostname: "shop.example.com"},
		"a zone it doesn't see":        {hostname: "shop.test", connect: true},
		"no SSL and Certificates Edit": {hostname: "shop.example.com", connect: true, missing: []domain.CloudflarePermission{domain.CloudflareSSLEdit}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			s.publicIP.set(publicIP)
			if c.connect {
				s.cloudflareToken("cf-token", c.missing...)
				s.saveCloudflareToken("cf-token")
			}
			app := s.createPrivateApp("shop")

			got := s.addDomainOn(app, c.hostname, originCA)
			if got.status != http.StatusBadRequest || fieldOf(t, got) != "certificate_authority" {
				t.Errorf("add on %s = %d %s, want 400 about certificate_authority", originCA, got.status, got.body)
			}
			s.mustAddDomain(app, c.hostname)
			got = s.setAuthority(app, c.hostname, originCA)
			if got.status != http.StatusBadRequest || fieldOf(t, got) != "certificate_authority" {
				t.Errorf("switch to %s = %d %s, want 400 about certificate_authority", originCA, got.status, got.body)
			}
			got = s.get("/api/v1/apps/"+app, withToken(adminToken))
			if a := authoritiesIn(t, got); !reflect.DeepEqual(a, map[string]string{c.hostname: "letsencrypt"}) {
				t.Errorf("Domains after the refusals = %v, want %s on letsencrypt", a, c.hostname)
			}
			if signed, _ := s.cloudflare.originCertificates(); len(signed) != 0 {
				t.Errorf("Cloudflare signed %q, want nothing", signed)
			}
		})
	}
}
