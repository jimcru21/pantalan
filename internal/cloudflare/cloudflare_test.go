package cloudflare_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/cloudflare"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// A local server stands in for api.cloudflare.com/client/v4.
func newClient(t *testing.T, handler http.HandlerFunc) *cloudflare.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := cloudflare.New()
	c.API = srv.URL
	return c
}

func answer(w http.ResponseWriter, status int, result string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"success":%t,"errors":[],"messages":[],"result":%s}`, status < 300, result)
}

func refuse(w http.ResponseWriter, status, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"success":false,"errors":[{"code":%d,"message":%q}],"messages":[],"result":null}`, code, message)
}

// cloudflareAPI answers as Cloudflare does a token that sees the zones
// example.com and example.org, a page each, refusing what denied names
// ("dns", "certificates", "settings") as a token without that
// permission. It records the Authorization of every request.
func cloudflareAPI(denied string, auth *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		*auth = append(*auth, r.Header.Get("Authorization"))
		probe := ""
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			if r.URL.Query().Get("per_page") != "50" {
				refuse(w, http.StatusBadRequest, 1001, "per_page "+r.URL.Query().Get("per_page"))
				return
			}
			zone := map[string]string{"1": `{"id":"z1","name":"example.com","account":{"id":"acc1","name":"Alice's Account"}}`,
				"2": `{"id":"z2","name":"example.org","account":{"id":"acc1","name":"Alice's Account"}}`}[r.URL.Query().Get("page")]
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":[%s],"result_info":{"page":1,"per_page":50,"count":1,"total_count":2,"total_pages":2}}`, zone)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/zones/z1/dns_records":
			probe = "dns"
		case r.Method == http.MethodGet && r.URL.Path == "/certificates":
			answer(w, http.StatusOK, "[]") // SSL and Certificates Read lists them: no proof of Edit
			return
		case r.Method == http.MethodPost && r.URL.Path == "/certificates":
			probe = "certificates"
		case r.Method == http.MethodGet && r.URL.Path == "/zones/z1/settings/ssl":
			probe = "settings"
		default:
			refuse(w, http.StatusNotFound, 7003, "No route for the URI")
			return
		}
		switch {
		case strings.Contains(denied, probe):
			refuse(w, http.StatusForbidden, 10000, "Authentication error")
		case probe == "dns":
			refuse(w, http.StatusBadRequest, 9005, "Content for A record is invalid.")
		case probe == "certificates":
			refuse(w, http.StatusBadRequest, 1010, "csr is required")
		default:
			answer(w, http.StatusOK, `{"id":"ssl","value":"strict","editable":true}`)
		}
	}
}

func TestCheckTokenAnswersTheAccountAndEveryPageOfZonesAskedWithTheToken(t *testing.T) {
	var auth []string
	c := newClient(t, cloudflareAPI("", &auth))

	got, err := c.CheckToken(t.Context(), "cf-token")

	if err != nil {
		t.Fatal(err)
	}
	want := domain.CloudflareConnection{AccountID: "acc1", AccountName: "Alice's Account", Token: "cf-token",
		Zones:              []domain.CloudflareZone{{ID: "z1", Name: "example.com"}, {ID: "z2", Name: "example.org"}},
		MissingPermissions: []domain.CloudflarePermission{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("connection = %+v, want %+v", got, want)
	}
	for _, a := range auth {
		if a != "Bearer cf-token" {
			t.Errorf("Authorization = %q, want Bearer cf-token", a)
		}
	}
}

func TestCheckTokenNamesThePermissionsCloudflareRefuses(t *testing.T) {
	for denied, want := range map[string][]domain.CloudflarePermission{
		"dns":                   {domain.CloudflareDNSEdit},
		"certificates settings": {domain.CloudflareSSLEdit, domain.CloudflareZoneSettingsRead},
	} {
		var auth []string
		c := newClient(t, cloudflareAPI(denied, &auth))

		got, err := c.CheckToken(t.Context(), "cf-token")

		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.MissingPermissions, want) {
			t.Errorf("denied %s: missing = %v, want %v", denied, got.MissingPermissions, want)
		}
	}
}

func TestATokenThatSeesNoZoneLacksEveryPermission(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":1,"per_page":50,"count":0,"total_count":0,"total_pages":0}}`))
	})

	got, err := c.CheckToken(t.Context(), "cf-token")

	if err != nil {
		t.Fatal(err)
	}
	want := []domain.CloudflarePermission{domain.CloudflareDNSEdit, domain.CloudflareSSLEdit, domain.CloudflareZoneSettingsRead}
	if !reflect.DeepEqual(got.MissingPermissions, want) || len(got.Zones) != 0 {
		t.Errorf("connection = %+v, want no zones and every permission missing", got)
	}
}

func TestATokenCloudflareRefusesIsAnInvalidTokenField(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusForbidden, 9109, "Invalid access token")
	})

	_, err := c.CheckToken(t.Context(), "bogus")

	var field *domain.FieldError
	if !errors.As(err, &field) || field.Field != "token" || !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want an invalid token field", err)
	}
	if !strings.Contains(field.Msg, "Invalid access token") {
		t.Errorf("message = %q, want Cloudflare's", field.Msg)
	}
}

func TestACloudflareErrorSaysOnlyTheMethodPathStatusAndMessage(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusInternalServerError, 1000, "Internal error")
	})

	_, err := c.CheckToken(t.Context(), "cf-secret-token")

	if !errors.Is(err, service.ErrCloudflare) {
		t.Errorf("err = %v, want it to wrap service.ErrCloudflare", err)
	}
	if want := "cloudflare: GET /zones?per_page=50&page=1: 500 Internal error"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// recordsAPI answers zone z1's DNS records as Cloudflare does, two a
// page, and records each write's method, path and body.
func recordsAPI(records []string, writes *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			refuse(w, http.StatusForbidden, 9109, "Invalid access token")
			return
		}
		if r.Method != http.MethodGet {
			body, _ := io.ReadAll(r.Body)
			*writes = append(*writes, r.Method+" "+r.URL.Path+" "+string(body))
			answer(w, http.StatusOK, `{"id":"new"}`)
			return
		}
		if r.URL.Path != "/zones/z1/dns_records" || r.URL.Query().Get("name") != "shop.example.com" {
			refuse(w, http.StatusNotFound, 7003, "No route for the URI "+r.URL.String())
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from, to := min(2*(page-1), len(records)), min(2*page, len(records))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":[%s],"result_info":{"page":%d,"per_page":2,"total_pages":%d}}`,
			strings.Join(records[from:to], ","), page, (len(records)+1)/2)
	}
}

func TestRecordsAreAHostnamesAAAAAAndCNAMERecordsFromEveryPageMarkedOnesManaged(t *testing.T) {
	var writes []string
	c := newClient(t, recordsAPI([]string{
		`{"id":"r1","type":"A","name":"shop.example.com","content":"203.0.113.7","proxied":false,"comment":"managed by Pantalan"}`,
		`{"id":"r2","type":"TXT","name":"shop.example.com","content":"v=spf1"}`,
		`{"id":"r3","type":"AAAA","name":"shop.example.com","content":"2001:db8::1","proxied":true,"comment":"mine"}`,
		`{"id":"r4","type":"CNAME","name":"shop.example.com","content":"elsewhere.example.net"}`,
	}, &writes))

	got, err := c.Records(t.Context(), "cf-token", "z1", "shop.example.com")

	if err != nil {
		t.Fatal(err)
	}
	want := []service.CloudflareRecord{
		{ID: "r1", Type: "A", Content: "203.0.113.7", Managed: true},
		{ID: "r3", Type: "AAAA", Content: "2001:db8::1", Proxied: true},
		{ID: "r4", Type: "CNAME", Content: "elsewhere.example.net"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("records = %+v, want %+v", got, want)
	}
}

func TestWriteRecordCreatesOrOverwritesAMarkedARecord(t *testing.T) {
	var writes []string
	c := newClient(t, recordsAPI(nil, &writes))

	if err := c.WriteRecord(t.Context(), "cf-token", "z1", "", "shop.example.com", "203.0.113.7", false); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteRecord(t.Context(), "cf-token", "z1", "r1", "shop.example.com", "203.0.113.7", true); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRecord(t.Context(), "cf-token", "z1", "r1"); err != nil {
		t.Fatal(err)
	}

	record := `{"comment":"managed by Pantalan","content":"203.0.113.7","name":"shop.example.com","proxied":%t,"ttl":1,"type":"A"}`
	want := []string{
		"POST /zones/z1/dns_records " + fmt.Sprintf(record, false),
		"PUT /zones/z1/dns_records/r1 " + fmt.Sprintf(record, true),
		"DELETE /zones/z1/dns_records/r1 ",
	}
	if !reflect.DeepEqual(writes, want) {
		t.Errorf("writes = %q, want %q", writes, want)
	}
}

func TestSignOriginCertificateAsksForA15YearECDSACertificateForTheHostnameAndRevokeRevokesIt(t *testing.T) {
	var requests []string
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			refuse(w, http.StatusForbidden, 9109, "Invalid access token")
			return
		}
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		switch r.Method {
		case http.MethodPost:
			answer(w, http.StatusOK, `{"id":"1234","certificate":"-----BEGIN CERTIFICATE-----\nsigned\n-----END CERTIFICATE-----\n","expires_on":"2041-12-11 05:20:00 +0000 UTC"}`)
		case http.MethodDelete:
			answer(w, http.StatusOK, `{"id":"1234","revoked_at":"2026-12-15T18:43:47.928893Z"}`)
		}
	})

	chain, err := c.SignOriginCertificate(t.Context(), "cf-token", "shop.example.com", []byte("-----BEGIN CERTIFICATE REQUEST-----\ncsr\n-----END CERTIFICATE REQUEST-----\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "-----BEGIN CERTIFICATE-----\nsigned\n-----END CERTIFICATE-----\n"; string(chain) != want {
		t.Errorf("chain = %q, want %q", chain, want)
	}
	if err := c.RevokeOriginCertificate(t.Context(), "cf-token", "1234"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		`POST /certificates {"csr":"-----BEGIN CERTIFICATE REQUEST-----\ncsr\n-----END CERTIFICATE REQUEST-----\n","hostnames":["shop.example.com"],"request_type":"origin-ecc","requested_validity":5475}`,
		"DELETE /certificates/1234 ",
	}
	if !reflect.DeepEqual(requests, want) {
		t.Errorf("requests = %q, want %q", requests, want)
	}
}

func TestSSLModeReadsTheZonesSSLSettingWithTheToken(t *testing.T) {
	var asked []string
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		answer(w, http.StatusOK, `{"id":"ssl","value":"flexible","editable":true,"modified_on":null}`)
	})

	mode, err := c.SSLMode(t.Context(), "cf-token", "z1")

	if err != nil || mode != "flexible" {
		t.Errorf("SSLMode = %q, %v, want flexible", mode, err)
	}
	if want := []string{"GET /zones/z1/settings/ssl Bearer cf-token"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}
