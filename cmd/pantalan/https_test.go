package main

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// The proxy also listens for HTTPS, serving each Domain that has a
// Certificate. HTTPS is optional: if its address can't be bound,
// Pantalan still starts and serves Apps over plain HTTP.

func TestServeStillServesHTTPWhenTheHTTPSAddressCantBeBound(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	env := append(serveEnv(t), "PANTALAN_PROXY_TLS_ADDR="+taken.Addr().String())
	s := startServe(t, env)
	proxy := s.addr(t, "proxy")

	resp, err := http.Get("http://" + proxy + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "no app is configured") {
		t.Errorf("GET on the proxy = %d %q, want the proxy's 404 for an unknown host", resp.StatusCode, body)
	}
	if out := s.stdout.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, taken.Addr().String()) {
		t.Errorf("output does not report the HTTPS address it couldn't bind:\n%s", out)
	}
}

func TestHTTPSForAHostnameThatIsNoDomainFailsTheHandshake(t *testing.T) {
	s := startServe(t, serveEnv(t))
	addr := s.addr(t, "proxy-https")

	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: "nobody.example.test", InsecureSkipVerify: true})
	if err == nil {
		conn.Close()
		t.Fatal("TLS handshake for a hostname that is no Domain succeeded, want it to fail")
	}
}
