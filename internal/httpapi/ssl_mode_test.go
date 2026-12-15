package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// A Domain on Cloudflare Origin CA warns when its zone's Cloudflare SSL
// mode isn't Full (strict): in Flexible, Cloudflare reaches the origin
// over plain HTTP and Pantalan's redirect to HTTPS loops. Pantalan reads
// the mode and never writes it.

// sslModeOf is the Cloudflare SSL mode the App's Domain hostname shows,
// "" for none.
func sslModeOf(t *testing.T, got response, hostname string) string {
	t.Helper()
	type app struct {
		Domains []struct {
			Hostname string `json:"hostname"`
			SSLMode  string `json:"cloudflare_ssl_mode"`
		} `json:"domains"`
	}
	for _, d := range decode[app](t, got).Domains {
		if d.Hostname == hostname {
			return d.SSLMode
		}
	}
	t.Fatalf("no Domain %s in %s", hostname, got.body)
	return ""
}

func TestAnOriginCADomainShowsItsZonesSSLModeAndPantalanNeverChangesIt(t *testing.T) {
	for _, mode := range []string{"flexible", "full", "strict"} {
		t.Run(mode, func(t *testing.T) {
			s := withCloudflare(t)
			s.cloudflare.setSSLMode("z1", mode)
			app := s.originDomain("shop.example.com")

			got := s.get("/api/v1/apps/"+app, withToken(adminToken))

			if m := sslModeOf(t, got, "shop.example.com"); m != mode {
				t.Errorf("SSL mode = %q, want %q", m, mode)
			}
			if m := s.cloudflare.sslModeNow("z1"); m != mode {
				t.Errorf("Cloudflare's SSL mode = %q, want %q unchanged", m, mode)
			}
		})
	}
}

func TestWithoutZoneSettingsReadAnOriginCADomainSaysItsSSLModeIsUnchecked(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	s.cloudflareToken("cf-token", domain.CloudflareZoneSettingsRead)
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save the Cloudflare Connection: %d %s", got.status, got.body)
	}
	s.cloudflare.setSSLMode("z1", "flexible")
	app := s.originDomain("shop.example.com")

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))

	if m := sslModeOf(t, got, "shop.example.com"); m != "unchecked" {
		t.Errorf("SSL mode = %q, want unchecked", m)
	}
}

func TestAnOriginCADomainShowsNoSSLModeOnceTheConnectionIsRemoved(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")

	if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("remove the Connection = %d %s", got.status, got.body)
	}

	if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != "" {
		t.Errorf("SSL mode = %q, want none: there is no zone to read it from", m)
	}
}

func TestADomainOnAnotherAuthorityShowsNoSSLMode(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.setSSLMode("z1", "flexible")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))

	if m := sslModeOf(t, got, "shop.example.com"); m != "" {
		t.Errorf("SSL mode = %q, want none on letsencrypt", m)
	}
}
