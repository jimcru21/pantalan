package cloudflare_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		case r.Method == http.MethodGet && r.URL.Path == "/certificates" && r.URL.Query().Get("zone_id") == "z1":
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
			answer(w, http.StatusOK, "[]")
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
