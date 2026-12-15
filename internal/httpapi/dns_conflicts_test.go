package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A Domain whose hostname already has an A or CNAME record pointing
// elsewhere, or any AAAA record, has a conflict: adding it is refused
// until the Admin answers whether Pantalan replaces those records with its
// own marked A record, or leaves the record to them.

// conflicting are, by the record's type, a record of shop.example.com
// that isn't Pantalan's to keep.
var conflicting = []fakeRecord{
	{Zone: "z1", ID: "a", Type: "A", Name: "shop.example.com", Content: "198.51.100.1"},
	{Zone: "z1", ID: "cname", Type: "CNAME", Name: "shop.example.com", Content: "shops.example.net"},
	{Zone: "z1", ID: "aaaa", Type: "AAAA", Name: "shop.example.com", Content: "2001:db8::1"},
}

// addDomainAnswering adds hostname to the App, answering a conflict with
// replace: "true" to replace the records, "false" to keep them.
func (s *seam) addDomainAnswering(appID, hostname, replace string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/domains",
		fmt.Sprintf(`{"hostname":%q,"replace_dns_record":%s}`, hostname, replace), withToken(adminToken))
}

func TestAddingADomainWithAConflictingRecordReportsWhatItPointsAtAndSavesNothing(t *testing.T) {
	for _, other := range conflicting {
		s := withCloudflare(t)
		s.cloudflare.record(other)
		app := s.createPrivateApp("shop")

		got := s.addDomain(app, "shop.example.com")

		e := decode[struct{ Error, Field string }](t, got)
		if got.status != http.StatusConflict || e.Field != "replace_dns_record" ||
			!strings.Contains(e.Error, other.Type+" record pointing at "+other.Content) {
			t.Errorf("beside a %s record: add = %d %s, want a 409 on replace_dns_record saying what it points at", other.Type, got.status, got.body)
		}
		if hs := hostnamesIn(t, s.get("/api/v1/apps/"+app, withToken(adminToken))); len(hs) != 0 {
			t.Errorf("beside a %s record: Domains = %v, want none", other.Type, hs)
		}
		s.wantRecords(other)
	}
}

func TestConfirmingReplacesTheConflictingRecordWithAMarkedARecordAtThePublicIP(t *testing.T) {
	for _, other := range conflicting {
		s := withCloudflare(t)
		s.cloudflare.record(other)
		app := s.createPrivateApp("shop")

		got := s.addDomainAnswering(app, "shop.example.com", "true")

		if got.status != http.StatusCreated {
			t.Fatalf("beside a %s record: add = %d %s", other.Type, got.status, got.body)
		}
		if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
			t.Errorf("beside a %s record: dns record = %q, want managed", other.Type, st)
		}
		s.wantRecords(marked("z1", "rec1", "shop.example.com"))
	}
}

func TestConfirmingBesideAnARecordAtThePublicIPAdoptsItAndDeletesTheAAAARecord(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "mine", Type: "A", Name: "shop.example.com", Content: publicIP})
	s.cloudflare.record(conflicting[2])
	app := s.createPrivateApp("shop")

	if got := s.addDomain(app, "shop.example.com"); got.status != http.StatusConflict {
		t.Fatalf("add unanswered = %d %s, want 409 for the AAAA record", got.status, got.body)
	}
	s.addDomainAnswering(app, "shop.example.com", "true")

	s.wantRecords(marked("z1", "mine", "shop.example.com"))
}

func TestDecliningAddsTheDomainAsManualAndTouchesNoRecord(t *testing.T) {
	for _, other := range conflicting {
		s := withCloudflare(t)
		s.cloudflare.record(other)
		app := s.createPrivateApp("shop")

		got := s.addDomainAnswering(app, "shop.example.com", "false")

		if got.status != http.StatusCreated {
			t.Fatalf("beside a %s record: add = %d %s", other.Type, got.status, got.body)
		}
		if st := dnsRecordOf(t, got, "shop.example.com"); st != "manual" {
			t.Errorf("beside a %s record: dns record = %q, want manual", other.Type, st)
		}
		s.wantRecords(other)
	}
}

func TestADeclinedDomainStaysManualWhenTheTokenIsReplacedAndAfterARestart(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(conflicting[1])
	app := s.createPrivateApp("shop")
	if got := s.addDomainAnswering(app, "shop.example.com", "false"); got.status != http.StatusCreated {
		t.Fatalf("add, keeping its record: %d %s", got.status, got.body)
	}

	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("replace the token: %d %s", got.status, got.body)
	}
	if st := dnsRecordOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); st != "manual" {
		t.Errorf("dns record once the token is replaced = %q, want manual", st)
	}
	s.restart()
	if st := dnsRecordOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); st != "manual" {
		t.Errorf("dns record after a restart = %q, want manual", st)
	}
	s.wantRecords(conflicting[1])
}

// dnsConflictOf is what the conflict of the App's Domain hostname points
// at, as the App's answer got shows it; "" with no conflict.
func dnsConflictOf(t *testing.T, got response, hostname string) string {
	t.Helper()
	type app struct {
		Domains []struct {
			Hostname  string `json:"hostname"`
			DNSRecord struct {
				Status   string `json:"status"`
				Conflict string `json:"conflict"`
			} `json:"dns_record"`
		} `json:"domains"`
	}
	for _, d := range decode[app](t, got).Domains {
		if d.Hostname == hostname && d.DNSRecord.Status == "conflict" {
			return d.DNSRecord.Conflict
		}
	}
	return ""
}

// conflictLater adds shop.example.com to a new App while Cloudflare
// fails, and has a CNAME record made before the retry finds it, so the
// Domain is added with a conflict; it returns the App's ID.
func conflictLater(s *seam) string {
	s.t.Helper()
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.cloudflare.fail("")
	s.cloudflare.record(conflicting[1])
	s.clock.waitForTimer(s.t)
	s.clock.advance(5 * time.Minute)
	deadline := time.Now().Add(5 * time.Second)
	for dnsConflictOf(s.t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com") == "" {
		if time.Now().After(deadline) {
			s.t.Fatal("the retry found no conflict")
		}
		time.Sleep(time.Millisecond)
	}
	return app
}

func TestADomainWithAConflictShowsItOnItsRowWithWhatItPointsAt(t *testing.T) {
	s := withCloudflare(t)
	app := conflictLater(s)

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))

	if c := dnsConflictOf(t, got, "shop.example.com"); c != "a CNAME record pointing at shops.example.net" {
		t.Errorf("conflict = %q, want the CNAME record and where it points", c)
	}
	s.wantRecords(conflicting[1])
}

func TestTheRowsConfirmActionReplacesTheConflictingRecord(t *testing.T) {
	s := withCloudflare(t)
	app := conflictLater(s)

	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains/Shop.example.com/dns-record/replace", "", withToken(adminToken))

	if got.status != http.StatusOK {
		t.Fatalf("replace = %d %s", got.status, got.body)
	}
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
		t.Errorf("dns record = %q, want managed", st)
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
}

func TestTheRowsConfirmActionOfAnUnknownDomainIsNotFound(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")

	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains/shop.example.com/dns-record/replace", "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("replace = %d %s, want 404", got.status, got.body)
	}
}
