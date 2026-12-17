package httpapi_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

// A Domain on Cloudflare Origin CA warns when its zone's Cloudflare SSL
// mode isn't Full (strict): in Flexible, Cloudflare reaches the origin
// over plain HTTP and Pantalan's redirect to HTTPS loops. So a Domain
// going on Cloudflare Origin CA puts its zone on Full (strict), and
// Pantalan never puts it back (ADR 0017).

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

// wantSSLModeWrites checks the SSL modes Cloudflare was asked to write,
// as "zone=mode".
func (s *seam) wantSSLModeWrites(want ...string) {
	s.t.Helper()
	if got := s.cloudflare.sslModeWrites(); !slices.Equal(got, want) {
		s.t.Errorf("SSL mode writes = %q, want %q", got, want)
	}
}

func TestAddingAnOriginCADomainPutsItsZoneOnFullStrict(t *testing.T) {
	for _, mode := range []string{"off", "flexible", "full"} {
		t.Run(mode, func(t *testing.T) {
			s := withCloudflare(t)
			s.cloudflare.setSSLMode("z1", mode)

			app := s.originDomain("shop.example.com")

			s.wantSSLModeWrites("z1=strict")
			if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != "strict" {
				t.Errorf("SSL mode = %q, want strict", m)
			}
		})
	}
}

func TestWithoutZoneSettingsEditAnOriginCADomainSaysItsSSLModeIsUnchecked(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	s.cloudflareToken("cf-token", domain.CloudflareZoneSettingsEdit)
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save the Cloudflare Connection: %d %s", got.status, got.body)
	}
	s.cloudflare.setSSLMode("z1", "flexible")
	app := s.originDomain("shop.example.com")

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))

	if m := sslModeOf(t, got, "shop.example.com"); m != "unchecked" {
		t.Errorf("SSL mode = %q, want unchecked", m)
	}
	s.wantSSLModeWrites()
	s.wantRecords(proxiedRecord("z1", "rec1", "shop.example.com"))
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

func TestSwitchingADomainToOriginCAPutsItsZoneOnFullStrict(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.setSSLMode("z1", "flexible")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.wantSSLModeWrites() // on Let's Encrypt, none

	if got := s.setAuthority(app, "shop.example.com", originCA); got.status != http.StatusOK {
		t.Fatalf("switch to %s = %d %s", originCA, got.status, got.body)
	}

	s.wantSSLModeWrites("z1=strict")
}

func TestAZoneAlreadyOnFullStrictGetsNoWrite(t *testing.T) {
	s := withCloudflare(t) // the fake's zones are on strict

	s.originDomain("shop.example.com")

	s.wantSSLModeWrites()
}

func TestAFailedSSLModeWriteStillAddsTheDomainAndOnlyItsRowWarns(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.setSSLMode("z1", "flexible")
	s.cloudflare.failSSLWrites("Internal error")

	app := s.originDomain("shop.example.com")

	s.wantRecords(proxiedRecord("z1", "rec1", "shop.example.com"))
	if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != "flexible" {
		t.Errorf("SSL mode = %q, want flexible, the zone's actual mode", m)
	}
	if ns := s.listNotifications(); len(ns) != 0 {
		t.Errorf("Notifications = %+v, want none", ns)
	}

	// Once a write goes through, the row shows it at once, not a minute on.
	s.cloudflare.failSSLWrites("")
	s.addDomainOn(app, "www.example.com", originCA)
	if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != "strict" {
		t.Errorf("SSL mode after the write = %q, want strict", m)
	}
}

func TestLeavingOriginCARemovingTheDomainOrTheConnectionWritesNoMode(t *testing.T) {
	for _, leave := range []string{"switch away", "remove the Domain", "remove the Connection"} {
		t.Run(leave, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain("shop.example.com")
			s.cloudflare.setSSLMode("z1", "flexible") // as the Admin may, in Cloudflare

			var got response
			switch leave {
			case "switch away":
				got = s.setAuthority(app, "shop.example.com", "letsencrypt")
			case "remove the Domain":
				got = s.removeDomain(app, "shop.example.com")
			default:
				got = s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken))
			}

			if got.status != http.StatusOK {
				t.Fatalf("%s = %d %s", leave, got.status, got.body)
			}
			s.wantSSLModeWrites()
		})
	}
}

func TestAnOriginCADomainOnAnAddedAppNodePutsItsZoneOnFullStrict(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.setSSLMode("z1", "flexible")

	s.liveOriginOnNodeB()

	s.wantSSLModeWrites("z1=strict")
}

// replaceToken saves cf-token-2, lacking missing, in place of the token
// the Cloudflare Connection had.
func (s *seam) replaceToken(missing ...domain.CloudflarePermission) {
	s.t.Helper()
	s.cloudflareToken("cf-token-2", missing...)
	if got := s.saveCloudflareToken("cf-token-2"); got.status != http.StatusOK {
		s.t.Fatalf("replace the token = %d %s", got.status, got.body)
	}
}

func TestSavingOrReplacingTheTokenPutsEveryOriginCAZoneOnFullStrict(t *testing.T) {
	for _, save := range []string{"save", "replace"} {
		t.Run(save, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain("shop.example.com")
			s.addDomainOn(app, "www.example.com", originCA)
			s.mustAddDomain(s.createPrivateApp("blog"), "blog.example.org")
			s.cloudflare.setSSLMode("z1", "flexible")
			s.cloudflare.setSSLMode("z2", "flexible") // holds no Domain on Origin CA

			if save == "save" {
				if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusOK {
					t.Fatalf("remove the Connection = %d %s", got.status, got.body)
				}
				if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
					t.Fatalf("save the token = %d %s", got.status, got.body)
				}
			} else {
				s.replaceToken()
			}

			s.wantSSLModeWrites("z1=strict")
			if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != "strict" {
				t.Errorf("SSL mode = %q, want strict", m)
			}
		})
	}
}

func TestReplacingTheTokenPutsTheZoneOfAnOriginCADomainWithAManualRecordOnFullStrict(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(conflicting[1])
	app := s.createPrivateApp("shop")
	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains",
		`{"hostname":"shop.example.com","certificate_authority":"cloudflare-origin-ca","replace_dns_record":false}`, withToken(adminToken))
	if got.status != http.StatusCreated {
		t.Fatalf("add on Origin CA, keeping its record: %d %s", got.status, got.body)
	}
	s.cloudflare.setSSLMode("z1", "flexible")

	s.replaceToken()

	s.wantSSLModeWrites("z1=strict")
}

func TestReplacingTheTokenSetsTheModeOfAZoneOnce(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")
	s.addDomainOn(app, "www.example.com", originCA)
	s.cloudflare.setSSLMode("z1", "flexible")
	s.cloudflare.failSSLWrites("Internal error") // so each Domain would try again

	s.replaceToken()

	s.cloudflare.mu.Lock()
	defer s.cloudflare.mu.Unlock()
	if n := s.cloudflare.sslWritesTried; n != 1 {
		t.Errorf("SSL mode writes tried = %d, want 1 for the one zone", n)
	}
}

func TestReplacingTheTokenSucceedsAndOnlyTheRowWarnsWhenTheModeCantBeSet(t *testing.T) {
	for _, why := range []string{"without Zone Settings Edit", "a failed write"} {
		t.Run(why, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain("shop.example.com")
			s.cloudflare.setSSLMode("z1", "flexible")

			want := "flexible"
			if why == "a failed write" {
				s.cloudflare.failSSLWrites("Internal error")
				s.replaceToken()
			} else {
				want = "unchecked"
				s.replaceToken(domain.CloudflareZoneSettingsEdit)
			}

			s.wantSSLModeWrites()
			if m := sslModeOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); m != want {
				t.Errorf("SSL mode = %q, want %s", m, want)
			}
			if ns := s.listNotifications(); len(ns) != 0 {
				t.Errorf("Notifications = %+v, want none", ns)
			}
		})
	}
}
