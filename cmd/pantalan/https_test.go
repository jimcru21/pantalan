package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// The proxy also listens for HTTPS, serving each Domain that has a
// Certificate. HTTPS is optional: if its address can't be bound,
// Pantalan still starts and serves Apps over plain HTTP, and a Let's
// Encrypt Domain shows failed: it can get no Certificate.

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

	app := createApp(t, s, "shop")
	code, got := apiCall(t, s, http.MethodPost, "/api/v1/apps/"+app+"/domains", `{"hostname":"shop.test"}`)
	var added struct {
		Domains []struct {
			Certificate struct{ Status, Error string }
		}
	}
	if err := json.Unmarshal(got, &added); err != nil || code != http.StatusCreated || len(added.Domains) != 1 {
		t.Fatalf("add a Domain = %d %s", code, got)
	}
	if cert := added.Domains[0].Certificate; cert.Status != "failed" || !strings.Contains(cert.Error, taken.Addr().String()) {
		t.Errorf("certificate of a Let's Encrypt Domain without HTTPS = %+v, want failed, naming the address", cert)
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
