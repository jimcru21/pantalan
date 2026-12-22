package httpapi_test

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// Setting up the Cloudflare Connection, or replacing its token, picks up
// the Domains already there under the same adopt-or-conflict rule as an
// added one; removing it leaves every record as it is, and every Domain's
// record to the Admin.

func TestSettingUpTheConnectionPicksUpTheDomainsInZonesItSees(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	app := s.createPrivateApp("shop")
	for _, h := range []string{"shop.example.com", "mine.example.com", "blog.example.com", "shop.example.net"} {
		s.mustAddDomain(app, h)
	}
	mine := fakeRecord{Zone: "z1", ID: "mine", Type: "A", Name: "mine.example.com", Content: publicIP}
	cname := fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"}
	s.cloudflare.record(mine)
	s.cloudflare.record(cname)
	s.cloudflareToken("cf-token")

	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save: %d %s", got.status, got.body)
	}

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	want := map[string]string{"shop.example.com": "managed", "mine.example.com": "managed", "blog.example.com": "conflict", "shop.example.net": "manual"}
	for h, st := range want {
		if got := dnsRecordOf(t, got, h); got != st {
			t.Errorf("%s: dns record = %q, want %s", h, got, st)
		}
	}
	mine.Managed = true
	s.wantRecords(mine, cname, marked("z1", "rec1", "shop.example.com"))
}

func TestReplacingTheTokenPicksUpTheDomainsInZonesItNowSees(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	s.cloudflare.token("narrow", domain.CloudflareConnection{Zones: aliceZones[:1], MissingPermissions: []domain.CloudflarePermission{}})
	s.cloudflareToken("wide")
	s.saveCloudflareToken("narrow")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.mustAddDomain(app, "shop.example.org")

	if got := s.saveCloudflareToken("wide"); got.status != http.StatusOK {
		t.Fatalf("replace: %d %s", got.status, got.body)
	}

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.org"); st != "managed" {
		t.Errorf("dns record = %q, want managed", st)
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"), marked("z2", "rec2", "shop.example.org"))
}

func TestRefreshingTheConnectionPicksUpNewZonesWithTheSavedToken(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	const refresh = "/api/v1/cloudflare-connection/refresh"
	if got := s.do(http.MethodPost, refresh, "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Fatalf("refresh without a connection: %d %s", got.status, got.body)
	}
	s.cloudflare.token("cf-token", domain.CloudflareConnection{Zones: aliceZones[:1]})
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save: %d %s", got.status, got.body)
	}
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.org")
	s.cloudflareToken("cf-token")

	updated := s.do(http.MethodPost, refresh, "", withToken(adminToken))
	if updated.status != http.StatusOK {
		t.Fatalf("refresh: %d %s", updated.status, updated.body)
	}
	if c := decode[cloudflareConnectionAnswer](t, updated).Connection; c == nil || !reflect.DeepEqual(c.Zones, aliceZones) {
		t.Fatalf("refresh connection = %+v, want zones %+v", c, aliceZones)
	}
	s.wantRecords(marked("z2", "rec1", "shop.example.org"))

	s.cloudflare.fail("Cloudflare unavailable")
	if got := s.do(http.MethodPost, refresh, "", withToken(adminToken)); got.status != http.StatusBadGateway {
		t.Fatalf("refresh while Cloudflare is down: %d %s", got.status, got.body)
	}
	if c := s.cloudflareConnection(); c == nil || !reflect.DeepEqual(c.Zones, aliceZones) {
		t.Errorf("saved connection after failed refresh = %+v, want zones %+v", c, aliceZones)
	}
}

func TestTheConnectionListsTheDomainsWhoseRecordsItKeeps(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	app := s.createPrivateApp("shop")
	for _, h := range []string{"shop.example.com", "blog.example.com", "shop.example.net"} {
		s.mustAddDomain(app, h)
	}
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"})
	s.cloudflareToken("cf-token")
	s.saveCloudflareToken("cf-token")

	got := s.get("/api/v1/cloudflare-connection", withToken(adminToken))

	want := []string{"blog.example.com", "shop.example.com"}
	if d := decode[struct {
		Domains []string `json:"domains"`
	}](t, got).Domains; !reflect.DeepEqual(d, want) {
		t.Errorf("domains = %q, want %q", d, want)
	}
}

// connectionDomains are the Domains the Cloudflare Connection's answer
// says depend on it.
func (s *seam) connectionDomains() []string {
	s.t.Helper()
	return decode[struct {
		Domains []string `json:"domains"`
	}](s.t, s.get("/api/v1/cloudflare-connection", withToken(adminToken))).Domains
}

func TestTheConnectionListsAnOriginCADomainWhoseRecordIsManual(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(conflicting[1])
	app := s.createPrivateApp("shop")
	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains",
		`{"hostname":"shop.example.com","certificate_authority":"cloudflare-origin-ca","replace_dns_record":false}`, withToken(adminToken))
	if got.status != http.StatusCreated {
		t.Fatalf("add on Origin CA, keeping its record: %d %s", got.status, got.body)
	}

	if d := s.connectionDomains(); !reflect.DeepEqual(d, []string{"shop.example.com"}) {
		t.Errorf("domains = %q, want the Origin CA Domain, whose renewal needs the Connection", d)
	}
}

func TestTheConnectionDoesntListARemovedDomainWhoseRecordIsStillBeingDeleted(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.cloudflare.fail("503 Service Unavailable")
	s.removeDomain(app, "shop.example.com")
	s.cloudflare.fail("")

	if d := s.connectionDomains(); len(d) != 0 {
		t.Errorf("domains = %q, want none", d)
	}
}

func TestRemovingTheConnectionDeletesNoRecordAndLeavesEveryRecordToTheAdmin(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.mustAddDomain(app, "blog.example.com")
	cname := fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"}
	s.cloudflare.record(cname)
	s.cloudflareToken("cf-token")
	s.saveCloudflareToken("cf-token") // shop.example.com managed, blog.example.com in conflict

	if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("remove: %d %s", got.status, got.body)
	}

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	for _, h := range []string{"shop.example.com", "blog.example.com"} {
		if st := dnsRecordOf(t, got, h); st != "manual" {
			t.Errorf("%s: dns record = %q, want manual", h, st)
		}
	}
	s.wantRecords(cname, marked("z1", "rec1", "shop.example.com"))
}
