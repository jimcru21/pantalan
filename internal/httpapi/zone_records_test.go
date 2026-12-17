package httpapi_test

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// The Admin changes any DNS record of a Zone the Cloudflare Connection
// sees, and Pantalan keeps no copy of them (ADR 0016). Changing the A
// record Pantalan keeps for a Domain sets that Domain's record by hand;
// any other change at a Domain's hostname has its record kept again.

func (s *seam) zoneRecord(method, zone, id, body string) response {
	s.t.Helper()
	path := "/api/v1/zones/" + zone + "/records"
	if id != "" {
		path += "/" + id
	}
	return s.do(method, path, body, withToken(adminToken))
}

// dnsRecordNow is the DNS record status of the App's Domain hostname.
func (s *seam) dnsRecordNow(app, hostname string) string {
	s.t.Helper()
	return dnsRecordOf(s.t, s.get("/api/v1/apps/"+app, withToken(adminToken)), hostname)
}

func TestAZoneAnswersEveryRecordCloudflareHasInIt(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "mx1", Type: "MX", Name: "example.com", Content: "mail.example.com", TTL: 1, Priority: 10})
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "ns1", Type: "NS", Name: "example.com", Content: "ada.ns.cloudflare.com", TTL: 86400})
	s.cloudflare.record(fakeRecord{Zone: "z2", ID: "txt1", Type: "TXT", Name: "example.org", Content: "v=spf1 -all", TTL: 1})
	s.mustAddDomain(s.createPrivateApp("shop"), "shop.example.com")

	got := s.zoneRecord(http.MethodGet, "example.com", "", "")

	if got.status != http.StatusOK {
		t.Fatalf("get: %d %s", got.status, got.body)
	}
	want := []domain.ZoneRecord{
		{ID: "mx1", Type: "MX", Name: "example.com", Content: "mail.example.com", TTL: 1, Priority: 10, Editable: true},
		{ID: "ns1", Type: "NS", Name: "example.com", Content: "ada.ns.cloudflare.com", TTL: 86400},
		{ID: "rec1", Type: "A", Name: "shop.example.com", Content: publicIP, Kept: true, Editable: true},
	}
	if records := decode[[]domain.ZoneRecord](t, got); !reflect.DeepEqual(records, want) {
		t.Errorf("records = %+v, want %+v", records, want)
	}
}

func TestAZoneTheConnectionDoesntSeeIsNotFound(t *testing.T) {
	if got := withCloudflare(t).zoneRecord(http.MethodGet, "example.net", "", ""); got.status != http.StatusNotFound {
		t.Errorf("zone it doesn't see: %d %s, want 404", got.status, got.body)
	}
	if got := newSeam(t).zoneRecord(http.MethodGet, "example.com", "", ""); got.status != http.StatusNotFound {
		t.Errorf("no Connection: %d %s, want 404", got.status, got.body)
	}
}

func TestCreatingAZoneRecordWritesItUnmarkedToCloudflare(t *testing.T) {
	s := withCloudflare(t)

	got := s.zoneRecord(http.MethodPost, "example.com", "", `{"type":"mx","name":"Example.com.","content":"mail.example.com","priority":10}`)

	if got.status != http.StatusCreated {
		t.Fatalf("create: %d %s", got.status, got.body)
	}
	want := domain.ZoneRecord{ID: "rec1", Type: "MX", Name: "example.com", Content: "mail.example.com", TTL: 1, Priority: 10, Editable: true}
	if made := decode[domain.ZoneRecord](t, got); made != want {
		t.Errorf("made = %+v, want %+v", made, want)
	}
	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "MX", Name: "example.com", Content: "mail.example.com", TTL: 1, Priority: 10})
}

func TestAZoneRecordPantalanCantWriteIsRefusedBesideItsField(t *testing.T) {
	s := withCloudflare(t)
	for _, c := range []struct{ body, field string }{
		{`{"type":"NS","name":"example.com","content":"ada.ns.cloudflare.com"}`, "type"},
		{`{"type":"A","name":"shop.example.org","content":"198.51.100.9"}`, "name"},
		{`{"type":"A","name":"shop.example.com","content":"not an address"}`, "content"},
		{`{"type":"TXT","name":"example.com","content":"v=spf1 -all","proxied":true}`, "proxied"},
		{`{"type":"SRV","name":"_sip._tcp.example.com","content":"443 sip.example.com"}`, "content"},
		{`{"type":"CAA","name":"example.com","content":"0 issue"}`, "content"},
		{`{"type":"A","name":"shop.example.com","content":"198.51.100.9","ttl":5}`, "ttl"},
	} {
		got := s.zoneRecord(http.MethodPost, "example.com", "", c.body)
		if field := decode[struct{ Field string }](t, got).Field; got.status != http.StatusBadRequest || field != c.field {
			t.Errorf("%s: %d %s, want a 400 on %s", c.body, got.status, got.body, c.field)
		}
	}
	s.wantRecords()
}

func TestARecordOfATypePantalanDoesntWriteIsLeftAsItIs(t *testing.T) {
	s := withCloudflare(t)
	ns := fakeRecord{Zone: "z1", ID: "ns1", Type: "NS", Name: "example.com", Content: "ada.ns.cloudflare.com", TTL: 86400}
	s.cloudflare.record(ns)

	put := s.zoneRecord(http.MethodPut, "example.com", "ns1", `{"type":"A","name":"example.com","content":"198.51.100.9"}`)
	del := s.zoneRecord(http.MethodDelete, "example.com", "ns1", "")

	if put.status != http.StatusBadRequest || del.status != http.StatusBadRequest {
		t.Errorf("change an NS record: PUT %d %s, DELETE %d %s, want 400s", put.status, put.body, del.status, del.body)
	}
	s.wantRecords(ns)
	if got := s.zoneRecord(http.MethodDelete, "example.com", "gone", ""); got.status != http.StatusNotFound {
		t.Errorf("delete a record that isn't there: %d %s, want 404", got.status, got.body)
	}
}

func TestChangingTheRecordPantalanKeepsForADomainSetsItByHand(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	got := s.zoneRecord(http.MethodPut, "example.com", "rec1", `{"type":"A","name":"shop.example.com","content":"198.51.100.9"}`)

	if got.status != http.StatusOK || decode[domain.ZoneRecord](t, got).Kept {
		t.Fatalf("change: %d %s, want 200 and no longer kept", got.status, got.body)
	}
	byHand := fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: "198.51.100.9", TTL: 1}
	s.wantRecords(byHand)
	if status := s.dnsRecordNow(app, "shop.example.com"); status != "manual" {
		t.Errorf("DNS record = %s, want manual", status)
	}
	s.saveCloudflareToken("cf-token") // keeps every Domain's record Pantalan keeps
	s.wantRecords(byHand)
}

func TestDeletingTheRecordPantalanKeepsForADomainSetsItByHand(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	if got := s.zoneRecord(http.MethodDelete, "example.com", "rec1", ""); got.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", got.status, got.body)
	}

	s.wantRecords()
	if status := s.dnsRecordNow(app, "shop.example.com"); status != "manual" {
		t.Errorf("DNS record = %s, want manual", status)
	}
	s.saveCloudflareToken("cf-token")
	s.wantRecords()
}

func TestDeletingTheRecordInConflictLetsPantalanKeepTheDomain(t *testing.T) {
	s := withCloudflare(t)
	app := conflictLater(s)

	if got := s.zoneRecord(http.MethodDelete, "example.com", conflicting[1].ID, ""); got.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", got.status, got.body)
	}

	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
	if status := s.dnsRecordNow(app, "shop.example.com"); status != "managed" {
		t.Errorf("DNS record = %s, want managed", status)
	}
}

func TestAddingAnAddressRecordBesideAKeptOneShowsTheConflict(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	got := s.zoneRecord(http.MethodPost, "example.com", "", `{"type":"AAAA","name":"shop.example.com","content":"2001:db8::1"}`)

	if got.status != http.StatusCreated {
		t.Fatalf("create: %d %s", got.status, got.body)
	}
	if status := s.dnsRecordNow(app, "shop.example.com"); status != "conflict" {
		t.Errorf("DNS record = %s, want conflict", status)
	}
}

func TestReplaceHandsADomainSetByHandBackToPantalan(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.zoneRecord(http.MethodPut, "example.com", "rec1", `{"type":"A","name":"shop.example.com","content":"198.51.100.9"}`)

	got := s.do(http.MethodPost, fmt.Sprintf("/api/v1/apps/%s/domains/shop.example.com/dns-record/replace", app), "", withToken(adminToken))

	if got.status != http.StatusOK || dnsRecordOf(t, got, "shop.example.com") != "managed" {
		t.Fatalf("replace: %d %s, want 200 and managed", got.status, got.body)
	}
	s.wantRecords(marked("z1", "rec2", "shop.example.com"))
	// Pantalan keeps it again for good: a token saved again recreates it.
	s.cloudflare.forgetRecords()
	s.saveCloudflareToken("cf-token")
	s.wantRecords(marked("z1", "rec3", "shop.example.com"))
}
