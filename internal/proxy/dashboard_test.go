package proxy_test

import (
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pantalan/pantalan/internal/proxy"
)

// The Dashboard Domain is served the Dashboard over HTTPS, and plain
// HTTP only ever gets a 308 to HTTPS, Certificate or not.

func dashboardProxy() *proxy.Proxy {
	p := proxy.New(slog.New(slog.DiscardHandler), noCertificates)
	p.Dashboard = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "the Dashboard at "+r.URL.RequestURI())
	})
	p.ServeDashboard("dash.example.test")
	return p
}

func TestPlainHTTPOnTheDashboardDomainAlwaysGets308ToHTTPS(t *testing.T) {
	front := httptest.NewServer(dashboardProxy())
	defer front.Close()

	resp := get(t, front.Client(), front.URL+"/any?q=1", "Dash.Example.Test")
	if got, want := resp.Header.Get("Location"), "https://dash.example.test/any?q=1"; resp.StatusCode != http.StatusPermanentRedirect || got != want {
		t.Errorf("plain HTTP on the Dashboard Domain = %d to %q, want 308 to %q", resp.StatusCode, got, want)
	}
}

func TestHTTPSOnTheDashboardDomainServesTheDashboardAndCountsNoTraffic(t *testing.T) {
	p := dashboardProxy()
	front := httptest.NewUnstartedServer(p)
	front.TLS = &tls.Config{}
	front.StartTLS()
	defer front.Close()

	req, _ := http.NewRequest(http.MethodGet, front.URL+"/apps?x=2", nil)
	req.Host = "dash.example.test"
	resp, err := front.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "the Dashboard at /apps?x=2" {
		t.Errorf("HTTPS on the Dashboard Domain = %d %q, want the Dashboard", resp.StatusCode, body)
	}
	if traffic := p.TakeTraffic(); len(traffic) != 0 {
		t.Errorf("traffic = %v, want none: the Dashboard is no App", traffic)
	}

	p.RemoveRoute("dash.example.test")
	if resp := get(t, front.Client(), front.URL+"/", "dash.example.test"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("HTTPS on a removed Dashboard Domain = %d, want 404", resp.StatusCode)
	}
}
