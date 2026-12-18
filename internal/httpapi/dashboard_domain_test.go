package httpapi_test

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The Dashboard Domain: one public hostname the Admin can give the
// Dashboard, served by the first Node's proxy over HTTPS with a Let's
// Encrypt Certificate. Set, changed and removed from Settings.

func (s *seam) setDashboardDomain(hostname string, opts ...option) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/dashboard-domain", fmt.Sprintf(`{"hostname":%q}`, hostname), append([]option{withToken(adminToken)}, opts...)...)
}

func (s *seam) removeDashboardDomain() response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/dashboard-domain", "", withToken(adminToken))
}

// dashboardDomain is GET /api/v1/dashboard-domain's body.
func (s *seam) dashboardDomain() map[string]any {
	s.t.Helper()
	got := s.get("/api/v1/dashboard-domain", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET the Dashboard Domain = %d %q, want 200", got.status, got.body)
	}
	return decode[map[string]any](s.t, got)
}

func TestTheDashboardDomainIsSetLowercasedAndKeptAcrossARestart(t *testing.T) {
	s := newSeam(t)
	if got := s.dashboardDomain(); got["hostname"] != "" {
		t.Errorf("Dashboard Domain before any is set = %v, want hostname \"\"", got)
	}

	got := s.setDashboardDomain("Dash.Example.Test")
	if got.status != http.StatusOK || field(t, got, "hostname") != "dash.example.test" {
		t.Fatalf("set the Dashboard Domain = %d %q, want 200 with dash.example.test", got.status, got.body)
	}
	s.restart()
	if got := s.dashboardDomain(); got["hostname"] != "dash.example.test" {
		t.Errorf("Dashboard Domain after a restart = %v, want dash.example.test", got)
	}
}

// waitForDashboardCertificate polls the Dashboard Domain until its
// Certificate's status is want, and returns the Certificate.
func (s *seam) waitForDashboardCertificate(want string) map[string]any {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		cert, _ := s.dashboardDomain()["certificate"].(map[string]any)
		if cert["status"] == want {
			return cert
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Dashboard Domain's certificate = %v, want status %s within 5s", cert, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTheDashboardDomainAndAppDomainsShareOneHostnameSpaceCaseAside(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	got := s.setDashboardDomain("SHOP.test")
	if got.status != http.StatusConflict || !strings.Contains(field(t, got, "error").(string), "shop") {
		t.Errorf("set the Dashboard Domain to an App's Domain = %d %q, want 409 naming the App", got.status, got.body)
	}
	s.setDashboardDomain("dash.test")
	got = s.addDomain(app, "Dash.Test")
	if got.status != http.StatusConflict || !strings.Contains(field(t, got, "error").(string), "Dashboard Domain") {
		t.Errorf("add the Dashboard Domain as an App's Domain = %d %q, want 409 saying it is the Dashboard Domain", got.status, got.body)
	}
	if got := s.setDashboardDomain("https://dash.test/"); got.status != http.StatusBadRequest || fieldOf(t, got) != "hostname" {
		t.Errorf("set the Dashboard Domain to a URL = %d %q, want 400 about hostname", got.status, got.body)
	}
}

func TestTheFirstNodesProxyServesTheDashboardDomainAndItsLetsEncryptCertificateIsRequested(t *testing.T) {
	s := newSeam(t)
	s.setDashboardDomain("dash.test")
	if route := s.router.table()["dash.test"]; route != "dashboard" {
		t.Errorf("route of the Dashboard Domain = %q, want the Dashboard", route)
	}
	s.waitForDashboardCertificate("pending")
	expires := s.clock.Now().Add(90 * 24 * time.Hour)
	s.certs.issue(t, "dash.test", "letsencrypt", expires)
	if cert := s.waitForDashboardCertificate("issued"); cert["expires_at"] != expires.UTC().Format(time.RFC3339) {
		t.Errorf("issued certificate = %v, want it to expire %s", cert, expires)
	}

	s.restart()
	if route := s.router.table()["dash.test"]; route != "dashboard" {
		t.Errorf("route of the Dashboard Domain after a restart = %q, want the Dashboard", route)
	}
	s.waitForDashboardCertificate("issued") // held: no request
	s.wantNoRequest("dash.test", "after a restart with its Certificate held")
}

func TestChangingOrRemovingTheDashboardDomainStopsServingTheOldHostnameAndDeletesItsCertificate(t *testing.T) {
	s := newSeam(t)
	s.setDashboardDomain("old.test")
	s.certs.issue(t, "old.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForDashboardCertificate("issued")

	s.setDashboardDomain("new.test")
	if routes := s.router.table(); routes["old.test"] != "" || routes["new.test"] != "dashboard" {
		t.Errorf("routes after the change = %v, want only new.test, to the Dashboard", routes)
	}
	if _, held, _ := s.certs.Held(t.Context(), "old.test", domain.AuthorityLetsEncrypt); held {
		t.Error("the old hostname's Certificate is still held")
	}
	s.certs.issue(t, "new.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForDashboardCertificate("issued")

	got := s.removeDashboardDomain()
	if got.status != http.StatusOK || field(t, got, "hostname") != "" || field(t, got, "certificate.status") != "none" {
		t.Errorf("remove the Dashboard Domain = %d %q, want 200 with none", got.status, got.body)
	}
	if routes := s.router.table(); len(routes) != 0 {
		t.Errorf("routes after removing it = %v, want none", routes)
	}
	if _, held, _ := s.certs.Held(t.Context(), "new.test", domain.AuthorityLetsEncrypt); held {
		t.Error("the removed hostname's Certificate is still held")
	}
}

func TestTheDashboardDomainStaysServedWhileAnAppOnTheFirstNodeChangesGoesLiveAndIsDeleted(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := func(when string) {
		t.Helper()
		if _, status, failure := s.deployed(app); status != "live" {
			t.Fatalf("%s: the Deployment = %s %q, want live", when, status, failure)
		}
	}
	// The App had the hostname first: its route is the Dashboard's from
	// then on, and no change of the App's may take it along.
	s.mustAddDomain(app, "dash.test")
	live("with dash.test the App's")
	if route := s.router.table()["dash.test"]; route == "" || route == "dashboard" {
		t.Fatalf("route of dash.test while it is the App's = %q, want the App", route)
	}
	if got := s.removeDomain(app, "dash.test"); got.status != http.StatusOK {
		t.Fatalf("remove dash.test from the App = %d %q, want 200", got.status, got.body)
	}
	if got := s.setDashboardDomain("dash.test"); got.status != http.StatusOK {
		t.Fatalf("set the Dashboard Domain = %d %q, want 200", got.status, got.body)
	}

	// wantRoutes checks that the proxy serves the Dashboard and, beside
	// it, the hostnames given and nothing else.
	wantRoutes := func(when string, hostnames ...string) {
		t.Helper()
		routes := s.router.table()
		if routes["dash.test"] != "dashboard" {
			t.Errorf("%s: route of the Dashboard Domain = %q, want the Dashboard", when, routes["dash.test"])
		}
		delete(routes, "dash.test")
		if got := slices.Sorted(maps.Keys(routes)); !slices.Equal(got, hostnames) {
			t.Errorf("%s: the proxy routes %v beside it, want %v", when, got, hostnames)
		}
	}
	s.mustAddDomain(app, "www.test")
	wantRoutes("after adding a Domain", "shop.example.test", "www.test")
	if got := s.setEnabled(app, "www.test", false); got.status != http.StatusOK {
		t.Fatalf("turn www.test off = %d %q, want 200", got.status, got.body)
	}
	wantRoutes("after turning a Domain off", "shop.example.test")
	live("again")
	wantRoutes("after going live", "shop.example.test")
	if got := s.removeDomain(app, "shop.example.test"); got.status != http.StatusOK {
		t.Fatalf("remove shop.example.test = %d %q, want 200", got.status, got.body)
	}
	wantRoutes("after removing a Domain")
	s.mustAddDomain(app, "shop.example.test")
	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete the App = %d %q, want 204", got.status, got.body)
	}
	wantRoutes("after deleting the App")
}

func TestAFailedDashboardCertificateShowsItsErrorCanBeRetriedAndNotifiesOnceAnHour(t *testing.T) {
	s := newSeam(t)
	s.setDashboardDomain("dash.test")
	s.certs.fail(t, "dash.test", "letsencrypt", "DNS problem: NXDOMAIN")
	if cert := s.waitForDashboardCertificate("failed"); cert["error"] != "DNS problem: NXDOMAIN" {
		t.Errorf("failed certificate = %v, want the authority's error", cert)
	}
	n := s.onlyNotification("after the failure")
	if n.Kind != "certificate_failed" || n.Subject.ID != "dash.test" || n.Subject.AppID != "" ||
		n.Message != "The Dashboard Domain dash.test can't get its Certificate: DNS problem: NXDOMAIN" {
		t.Errorf("Notification = %+v, want a certificate_failed of the Dashboard Domain", n)
	}

	got := s.do(http.MethodPost, "/api/v1/dashboard-domain/certificate/retry", "", withToken(adminToken))
	if got.status != http.StatusOK || field(t, got, "certificate.status") != "pending" {
		t.Fatalf("retry now = %d %q, want 200 with the certificate pending", got.status, got.body)
	}
	s.certs.fail(t, "dash.test", "letsencrypt", "DNS problem: NXDOMAIN")
	s.waitForDashboardCertificate("failed")
	s.onlyNotification("after a second failure within the hour")
}

func TestAGitHubConnectionVerifiesTLSOnlyOnTheDashboardDomainWithItsCertificateServed(t *testing.T) {
	s := newSeam(t)
	c := s.connect(withToken(adminToken), aliceApp) // on the Dashboard listener's address
	if s.github.verified(aliceApp.ID) {
		t.Error("webhook on the Dashboard listener's address verifies TLS, want it not to")
	}
	s.setDashboardDomain("dash.test")
	s.sendPushesTo(c.ID, "https://dash.test")
	if s.github.verified(aliceApp.ID) {
		t.Error("webhook on the Dashboard Domain before its Certificate is issued verifies TLS, want it not to")
	}
	s.certs.issue(t, "dash.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForDashboardCertificate("issued")
	s.sendPushesTo(c.ID, "https://dash.test")
	if !s.github.verified(aliceApp.ID) {
		t.Error("webhook on the Dashboard Domain with its Certificate issued skips TLS verification, want it verified")
	}
	s.sendPushesTo(c.ID, "https://dash.test:8443")
	if s.github.verified(aliceApp.ID) {
		t.Error("webhook on the Dashboard listener's port verifies TLS, want it not to")
	}
}

func TestTheDashboardDomainListsTheGitHubConnectionsStillOnAHostnameItHadBefore(t *testing.T) {
	s := newSeam(t)
	alice := s.connect(withToken(adminToken), aliceApp)
	s.setDashboardDomain("old.test")
	s.sendPushesTo(alice.ID, "https://old.test")
	if got := s.dashboardDomain()["stranded_connections"]; len(got.([]any)) != 0 {
		t.Errorf("stranded connections on the Dashboard Domain = %v, want none", got)
	}

	s.setDashboardDomain("new.test")
	stranded := s.dashboardDomain()["stranded_connections"].([]any)
	if len(stranded) != 1 || stranded[0].(map[string]any)["id"] != alice.ID {
		t.Errorf("stranded connections after the change = %v, want alice's", stranded)
	}
	s.sendPushesTo(alice.ID, "https://new.test")
	if got := s.dashboardDomain()["stranded_connections"]; len(got.([]any)) != 0 {
		t.Errorf("stranded connections once moved = %v, want none", got)
	}
}

func TestWithoutHTTPSTheDashboardDomainsCertificateIsFailedAndNeverRequested(t *testing.T) {
	s := newSeam(t, withoutHTTPS(errors.New("listen tcp :443: bind: address already in use")))
	got := s.setDashboardDomain("dash.test")
	if field(t, got, "certificate.status") != "failed" || !strings.Contains(field(t, got, "certificate.error").(string), ":443") {
		t.Errorf("set the Dashboard Domain without HTTPS = %q, want its certificate failed, naming the address", got.body)
	}
	s.wantNoRequest("dash.test", "without HTTPS")
}
