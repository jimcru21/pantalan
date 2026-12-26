package letsencrypt_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/letsencrypt"
)

const originCA = domain.AuthorityCloudflareOriginCA

// servesOriginCA is a Domains that serves every hostname's Cloudflare
// Origin CA Certificate.
type servesOriginCA struct{}

func (servesOriginCA) Lookup(string) (domain.CertificateAuthority, bool) { return originCA, true }
func (servesOriginCA) Requested(string) domain.CertificateAuthority      { return originCA }

// sign is Cloudflare signing csr, in PEM: a Certificate with serial
// number serial, expiring at expires, in PEM.
func sign(t *testing.T, csr []byte, serial int64, expires time.Time) []byte {
	t.Helper()
	block, _ := pem.Decode(csr)
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		t.Fatalf("csr = %q, want a PEM CERTIFICATE REQUEST", csr)
	}
	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := req.CheckSignature(); err != nil {
		t.Fatal(err)
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: req.DNSNames, NotBefore: expires.AddDate(-15, 0, 0), NotAfter: expires}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, req.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestAnOriginCACertificateIsSignedForAKeyThatStaysInItsOwnDirectoryAndIsServed(t *testing.T) {
	dir := t.TempDir()
	a := letsencrypt.New(dir, servesOriginCA{})
	expires := time.Date(2041, 12, 11, 5, 20, 0, 0, time.UTC)

	csr, err := a.Request(t.Context(), "shop.example.com", originCA)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Install(t.Context(), "shop.example.com", originCA, sign(t, csr, 1234, expires))
	if err != nil || !got.Equal(expires) {
		t.Fatalf("install = %v, %v, want expires %v", got, err, expires)
	}
	if held, ok, _ := a.Held(t.Context(), "shop.example.com", originCA); !ok || !held.Equal(expires) {
		t.Errorf("held = %v, %t, want %v", held, ok, expires)
	}
	if _, err := os.Stat(filepath.Join(dir, "certs", "cloudflare-origin-ca", "shop.example.com")); err != nil {
		t.Errorf("no file in the authority's own directory: %v", err)
	}
	cert, err := a.GetCertificate(&tls.ClientHelloInfo{ServerName: "shop.example.com"})
	if err != nil || cert.Leaf == nil || cert.Leaf.SerialNumber.Int64() != 1234 {
		t.Fatalf("served = %v, %v, want the Certificate with serial 1234", cert, err)
	}

	serial, err := a.Discard(t.Context(), "shop.example.com", originCA)
	if err != nil || serial != "1234" {
		t.Errorf("discard = %q, %v, want serial 1234", serial, err)
	}
	if _, ok, _ := a.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("a discarded Certificate is still held")
	}
	if _, err := a.GetCertificate(&tls.ClientHelloInfo{ServerName: "shop.example.com"}); err == nil {
		t.Error("a discarded Certificate is still served")
	}
	if serial, err := a.Discard(t.Context(), "shop.example.com", originCA); serial != "" || err != nil {
		t.Errorf("discard of none = %q, %v, want nothing", serial, err)
	}
}

func TestACertificateSignedForAnotherKeyIsRefused(t *testing.T) {
	a := letsencrypt.New(t.TempDir(), servesOriginCA{})
	old, err := a.Request(t.Context(), "shop.example.com", originCA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Request(t.Context(), "shop.example.com", originCA); err != nil {
		t.Fatal(err)
	}

	if _, err := a.Install(t.Context(), "shop.example.com", originCA, sign(t, old, 1, time.Now().AddDate(15, 0, 0))); err == nil {
		t.Error("installed a Certificate for the key of an older request")
	}
	if _, ok, _ := a.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("a refused Certificate is held")
	}
}

func TestOriginCertificateCannotBeDiscardedDuringInstallationCapture(t *testing.T) {
	const host = "shop.example.com"
	dir := t.TempDir()
	a := letsencrypt.New(dir, servesOriginCA{})
	csr, err := a.Request(t.Context(), host, originCA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Install(t.Context(), host, originCA, sign(t, csr, 1, time.Now().AddDate(15, 0, 0))); err != nil {
		t.Fatal(err)
	}

	release, err := installationstate.Lock(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	_, err = a.Discard(ctx, host, originCA)
	release()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("discard during capture = %v; want deadline exceeded", err)
	}
	if _, held, err := a.Held(t.Context(), host, originCA); err != nil || !held {
		t.Fatalf("certificate after refused discard = held %v, error %v", held, err)
	}
}

func TestForgetDeletesTheOriginCACertificateToo(t *testing.T) {
	a := letsencrypt.New(t.TempDir(), servesOriginCA{})
	csr, err := a.Request(t.Context(), "shop.example.com", originCA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Install(t.Context(), "shop.example.com", originCA, sign(t, csr, 1, time.Now().AddDate(15, 0, 0))); err != nil {
		t.Fatal(err)
	}

	if err := a.Forget(t.Context(), "shop.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("a forgotten Certificate is held")
	}
	if _, err := a.GetCertificate(&tls.ClientHelloInfo{ServerName: "shop.example.com"}); err == nil {
		t.Error("a forgotten Certificate is still served")
	}
}
