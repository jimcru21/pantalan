package httpapi_test

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// cloudflareConnection is the Cloudflare Connection as the API shows it.
type cloudflareConnection struct {
	AccountID          string                  `json:"account_id"`
	AccountName        string                  `json:"account_name"`
	Zones              []domain.CloudflareZone `json:"zones"`
	MissingPermissions []string                `json:"missing_permissions"`
}

// cloudflareConnectionAnswer is the body of every answer of
// /api/v1/cloudflare-connection.
type cloudflareConnectionAnswer struct {
	Connection *cloudflareConnection `json:"connection"`
}

// aliceZones are what Alice's Cloudflare tokens see.
var aliceZones = []domain.CloudflareZone{{ID: "z1", Name: "example.com"}, {ID: "z2", Name: "example.org"}}

// cloudflareToken makes token a token Cloudflare knows, seeing aliceZones
// in Alice's account and lacking missing.
func (s *seam) cloudflareToken(token string, missing ...domain.CloudflarePermission) {
	s.cloudflare.token(token, domain.CloudflareConnection{AccountID: "acc1", AccountName: "Alice's Account",
		Zones: aliceZones, MissingPermissions: append([]domain.CloudflarePermission{}, missing...)})
}

func (s *seam) saveCloudflareToken(token string) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/cloudflare-connection", fmt.Sprintf(`{"token":%q}`, token), withToken(adminToken))
}

func (s *seam) cloudflareConnection() *cloudflareConnection {
	s.t.Helper()
	got := s.get("/api/v1/cloudflare-connection", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("get: %d %s", got.status, got.body)
	}
	return decode[cloudflareConnectionAnswer](s.t, got).Connection
}

func TestCheckingACloudflareTokenAnswersWhatItSeesAndSavesNothing(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("cf-token", domain.CloudflareZoneSettingsRead)

	got := s.do(http.MethodPost, "/api/v1/cloudflare-connection/check", `{"token":"cf-token"}`, withToken(adminToken))

	if got.status != http.StatusOK {
		t.Fatalf("check: %d %s", got.status, got.body)
	}
	want := cloudflareConnection{AccountID: "acc1", AccountName: "Alice's Account", Zones: aliceZones, MissingPermissions: []string{"Zone Settings Read"}}
	if c := decode[cloudflareConnection](t, got); !reflect.DeepEqual(c, want) {
		t.Errorf("checked = %+v, want %+v", c, want)
	}
	if strings.Contains(got.body, "cf-token") {
		t.Errorf("the check answered the token: %s", got.body)
	}
	if c := s.cloudflareConnection(); c != nil {
		t.Errorf("after a check: %+v, want no Connection", c)
	}
}

func TestATokenCloudflareRefusesIsRefusedOnItsField(t *testing.T) {
	s := newSeam(t)

	got := s.do(http.MethodPost, "/api/v1/cloudflare-connection/check", `{"token":"bogus"}`, withToken(adminToken))

	if msg := fieldError(t, got, "token"); !strings.Contains(msg, "Invalid access token") {
		t.Errorf("message = %q, want Cloudflare's", msg)
	}
}

func TestSavingATokenWithoutDNSEditIsRefusedNamingIt(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("dns-read-only", domain.CloudflareDNSEdit, domain.CloudflareSSLEdit)

	got := s.saveCloudflareToken("dns-read-only")

	if msg := fieldError(t, got, "token"); !strings.Contains(msg, "DNS Edit") {
		t.Errorf("message = %q, want it to name DNS Edit", msg)
	}
	if c := s.cloudflareConnection(); c != nil {
		t.Errorf("after a refused save: %+v, want no Connection", c)
	}
}

func TestATokenWithoutSSLEditIsSavedShowingWhatItLacksButNeverTheToken(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("cf-secret", domain.CloudflareSSLEdit)

	got := s.saveCloudflareToken("cf-secret")

	if got.status != http.StatusOK {
		t.Fatalf("save: %d %s", got.status, got.body)
	}
	s.restart()
	read := s.get("/api/v1/cloudflare-connection", withToken(adminToken))
	want := &cloudflareConnection{AccountID: "acc1", AccountName: "Alice's Account", Zones: aliceZones, MissingPermissions: []string{"SSL and Certificates Edit"}}
	for _, answer := range []response{got, read} {
		if c := decode[cloudflareConnectionAnswer](t, answer).Connection; !reflect.DeepEqual(c, want) {
			t.Errorf("connection = %+v, want %+v", c, want)
		}
		if strings.Contains(answer.body, "cf-secret") {
			t.Errorf("an answer carries the token: %s", answer.body)
		}
	}
}

func TestSavingAgainReplacesTheTokenAndWhatWasLearnedFromIt(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("narrow", domain.CloudflareSSLEdit, domain.CloudflareZoneSettingsRead)
	s.cloudflare.token("wide", domain.CloudflareConnection{AccountID: "acc2", AccountName: "Bob's Account",
		Zones: []domain.CloudflareZone{{ID: "z9", Name: "bob.dev"}}, MissingPermissions: []domain.CloudflarePermission{}})
	s.saveCloudflareToken("narrow")

	if got := s.saveCloudflareToken("wide"); got.status != http.StatusOK {
		t.Fatalf("replace: %d %s", got.status, got.body)
	}

	want := &cloudflareConnection{AccountID: "acc2", AccountName: "Bob's Account", Zones: []domain.CloudflareZone{{ID: "z9", Name: "bob.dev"}}, MissingPermissions: []string{}}
	if c := s.cloudflareConnection(); !reflect.DeepEqual(c, want) {
		t.Errorf("connection = %+v, want %+v", c, want)
	}
}

func TestRemovingTheCloudflareConnectionForgetsIt(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("cf-token")
	s.saveCloudflareToken("cf-token")

	got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken))

	if got.status != http.StatusOK || decode[cloudflareConnectionAnswer](t, got).Connection != nil {
		t.Errorf("remove: %d %s, want 200 with no Connection", got.status, got.body)
	}
	if c := s.cloudflareConnection(); c != nil {
		t.Errorf("after remove: %+v, want no Connection", c)
	}
}

func TestACloudflareFailureAnswers502WithCloudflaresMessage(t *testing.T) {
	s := newSeam(t)
	s.cloudflareToken("cf-token")
	s.cloudflare.fail("GET /zones?per_page=50&page=1: 500 Internal error")

	got := s.saveCloudflareToken("cf-token")

	if got.status != http.StatusBadGateway || !strings.Contains(got.body, "500 Internal error") {
		t.Errorf("%d %s, want 502 with Cloudflare's answer", got.status, got.body)
	}
}
