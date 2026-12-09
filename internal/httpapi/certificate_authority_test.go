package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// Each Domain has a Certificate authority: none, Let's Encrypt (the
// default) or Let's Encrypt staging. The Admin picks it when adding a
// Domain and changes it later.

// authoritiesIn is, by hostname, the Certificate authority of each Domain
// of the App in got.
func authoritiesIn(t *testing.T, got response) map[string]string {
	t.Helper()
	var app struct {
		Domains []struct {
			Hostname             string `json:"hostname"`
			CertificateAuthority string `json:"certificate_authority"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(got.body), &app); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	out := map[string]string{}
	for _, d := range app.Domains {
		out[d.Hostname] = d.CertificateAuthority
	}
	return out
}

func TestADomainAddedWithoutACertificateAuthorityGetsLetsEncrypt(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")

	got := s.addDomain(app, "shop.test")
	if got.status != http.StatusCreated || authoritiesIn(t, got)["shop.test"] != "letsencrypt" {
		t.Errorf("add a Domain = %d %q, want 201 with certificate_authority letsencrypt", got.status, got.body)
	}
}

func TestADomainCanBeAddedWithACertificateAuthority(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")

	for hostname, authority := range map[string]string{"none.shop.test": "none", "staging.shop.test": "letsencrypt-staging", "le.shop.test": "letsencrypt"} {
		body := fmt.Sprintf(`{"hostname":%q,"certificate_authority":%q}`, hostname, authority)
		got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains", body, withToken(adminToken))
		if got.status != http.StatusCreated || authoritiesIn(t, got)[hostname] != authority {
			t.Errorf("add %s on %s = %d %q, want 201 with that authority", hostname, authority, got.status, got.body)
		}
	}
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if a := authoritiesIn(t, got); a["none.shop.test"] != "none" || a["staging.shop.test"] != "letsencrypt-staging" {
		t.Errorf("Domains read back = %v, want their authorities kept", a)
	}
}

func TestChangingADomainsCertificateAuthorityKeepsTheRestOfIt(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.setEnabled(app, "shop.test", false)

	got := s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/shop.test", `{"certificate_authority":"letsencrypt-staging"}`, withToken(adminToken))
	if got.status != http.StatusOK || authoritiesIn(t, got)["shop.test"] != "letsencrypt-staging" || enabledIn(t, got)["shop.test"] {
		t.Fatalf("change the authority = %d %q, want 200 with letsencrypt-staging and the Domain still off", got.status, got.body)
	}
	got = s.setEnabled(app, "shop.test", true)
	if authoritiesIn(t, got)["shop.test"] != "letsencrypt-staging" {
		t.Errorf("turn on = %q, want the authority kept", got.body)
	}
}

func TestAnUnknownCertificateAuthorityIsRefused(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains", `{"hostname":"www.shop.test","certificate_authority":"zerossl"}`, withToken(adminToken))
	if got.status != http.StatusBadRequest || fieldOf(t, got) != "certificate_authority" {
		t.Errorf("add with an unknown authority = %d %q, want 400 about certificate_authority", got.status, got.body)
	}
	got = s.do(http.MethodPatch, "/api/v1/apps/"+app+"/domains/shop.test", `{"certificate_authority":"zerossl"}`, withToken(adminToken))
	if got.status != http.StatusBadRequest || fieldOf(t, got) != "certificate_authority" {
		t.Errorf("update to an unknown authority = %d %q, want 400 about certificate_authority", got.status, got.body)
	}
	got = s.get("/api/v1/apps/"+app, withToken(adminToken))
	if a := authoritiesIn(t, got); len(a) != 1 || a["shop.test"] != "letsencrypt" {
		t.Errorf("Domains after the refusals = %v, want shop.test on letsencrypt only", a)
	}
}
