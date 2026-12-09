package letsencrypt_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/letsencrypt"
	"github.com/pantalan/pantalan/internal/proxy"
)

// The ACME conversation itself is checked by hand only; the http-01
// challenge's place in front of the proxy needs no ACME server.

// shopOnly is the Domains when shop.test alone has a Certificate, from
// Let's Encrypt.
type shopOnly struct{}

func (shopOnly) Lookup(host string) (domain.CertificateAuthority, bool) {
	if host != "shop.test" {
		return "", false
	}
	return domain.AuthorityLetsEncrypt, true
}

func (shopOnly) Requested(host string) domain.CertificateAuthority {
	authority, _ := shopOnly{}.Lookup(host)
	return authority
}

func TestTheHTTP01ChallengeIsAnsweredAheadOfTheRedirectToHTTPS(t *testing.T) {
	dir := t.TempDir()
	// autocert keeps a token it is asked about under <token>+http-01.
	if err := os.MkdirAll(filepath.Join(dir, "letsencrypt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "letsencrypt", "tok3n+http-01"), []byte("tok3n.key"), 0o600); err != nil {
		t.Fatal(err)
	}
	issued := func(host string) bool { return host == "shop.test" }
	authorities := letsencrypt.New(dir, shopOnly{})
	p := proxy.New(slog.New(slog.DiscardHandler), issued)
	p.SetRoute("shop.test", "127.0.0.1:1")
	front := httptest.NewServer(authorities.HTTPHandler(p))
	defer front.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for path, want := range map[string]int{
		"/.well-known/acme-challenge/tok3n": http.StatusOK,
		"/elsewhere":                        http.StatusPermanentRedirect,
	} {
		req, _ := http.NewRequest(http.MethodGet, front.URL+path, nil)
		req.Host = "shop.test"
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d %q, want %d", path, resp.StatusCode, body, want)
		}
		if want == http.StatusOK && string(body) != "tok3n.key" {
			t.Errorf("challenge answer = %q, want the token's key authorization", body)
		}
	}
}
