package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Dashboard Domain on real listeners: the proxy serves it the
// Dashboard over HTTPS with its Let's Encrypt Certificate, and plain HTTP
// a 308; the admin tools pick that Certificate by SNI; the Dashboard
// listener keeps its own certificate. No ACME server runs here: the
// Certificate is one autocert already holds, made by the test.

// holdCertificate writes, where autocert keeps Let's Encrypt's
// Certificates under dataDir, a self-signed one for hostname, and
// returns it as a pool to trust.
func holdCertificate(t *testing.T, dataDir, hostname string) *x509.CertPool {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: hostname},
		DNSNames:     []string{hostname},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(90 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	dir := filepath.Join(dataDir, "certs", "letsencrypt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hostname), data, 0o600); err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return pool
}

// leafAt is the certificate addr serves a TLS client asking for
// serverName.
func leafAt(t *testing.T, addr, serverName string) *x509.Certificate {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: serverName, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("TLS to %s for %q: %v", addr, serverName, err)
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0]
}

func envValue(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

func TestTheProxyServesTheDashboardDomainOverHTTPSAndTheAdminToolsPickItsCertificateBySNI(t *testing.T) {
	env := serveEnv(t)
	trusted := holdCertificate(t, envValue(env, "PANTALAN_DATA_DIR"), "dash.test")
	s := startServe(t, env)
	dashboardKey := leafAt(t, s.addr(t, "dashboard"), "dash.test").PublicKey

	if code, got := apiCall(t, s, http.MethodPut, "/api/v1/dashboard-domain", `{"hostname":"dash.test"}`); code != http.StatusOK || !strings.Contains(string(got), `"status":"issued"`) {
		t.Fatalf("set the Dashboard Domain = %d %s, want 200 with its held Certificate issued", code, got)
	}

	https := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{ServerName: "dash.test", RootCAs: trusted}}}
	for _, path := range []string{"/healthz", "/api/v1/login-info"} {
		req, _ := http.NewRequest(http.MethodGet, "https://"+s.addr(t, "proxy-https")+path, nil)
		req.Host = "dash.test"
		resp, err := https.Do(req)
		if err != nil {
			t.Fatalf("GET %s on the Dashboard Domain: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s on the Dashboard Domain = %d %q, want 200", path, resp.StatusCode, body)
		}
	}

	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest(http.MethodGet, "http://"+s.addr(t, "proxy")+"/any?q=1", nil)
	req.Host = "dash.test"
	resp, err := plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusPermanentRedirect || loc != "https://dash.test/any?q=1" {
		t.Errorf("plain HTTP on the Dashboard Domain = %d to %q, want 308 to https://dash.test/any?q=1", resp.StatusCode, loc)
	}

	tools := s.addr(t, "admin-tools")
	if leaf := leafAt(t, tools, "dash.test"); !trusted.Equal(poolOf(leaf)) {
		t.Errorf("admin tools for the Dashboard Domain serve %q, want its Certificate", leaf.Subject)
	}
	if leaf := leafAt(t, tools, "203.0.113.7"); !leaf.PublicKey.(*ecdsa.PublicKey).Equal(dashboardKey) {
		t.Errorf("admin tools for another name serve %q, want the Dashboard certificate", leaf.Subject)
	}
	if leaf := leafAt(t, s.addr(t, "dashboard"), "dash.test"); !leaf.PublicKey.(*ecdsa.PublicKey).Equal(dashboardKey) {
		t.Errorf("the Dashboard listener serves %q once a Dashboard Domain is set, want the Dashboard certificate, same key", leaf.Subject)
	}
}

func poolOf(c *x509.Certificate) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c)
	return p
}
