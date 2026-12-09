package letsencrypt

import "testing"

func TestAuthorizationURLIsReadFromAutocertsError(t *testing.T) {
	// autocert v0.58.0's wording, from verifyRFC.
	err := `acme/autocert: unable to satisfy "https://acme-staging-v02.api.letsencrypt.org/acme/authz/1/2" for domain "a.example": no viable challenge type found`
	m := authorizationURL.FindStringSubmatch(err)
	if m == nil || m[1] != "https://acme-staging-v02.api.letsencrypt.org/acme/authz/1/2" {
		t.Fatalf("got %q", m)
	}
}
