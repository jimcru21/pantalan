package httpapi_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Each Domain can be turned off and on. A Domain that's off is absent
// from the route table, so the proxy answers it 404 like an unknown host,
// but it stays the App's: no other App can add its hostname.

func (s *seam) setEnabled(appID, hostname string, on bool) response {
	s.t.Helper()
	return s.do(http.MethodPatch, "/api/v1/apps/"+appID+"/domains/"+hostname, fmt.Sprintf(`{"enabled":%t}`, on), withToken(adminToken))
}

// enabledIn is, by hostname, whether each Domain of the App in got is on.
func enabledIn(t *testing.T, got response) map[string]bool {
	t.Helper()
	var app struct {
		Domains []struct {
			Hostname string `json:"hostname"`
			Enabled  *bool  `json:"enabled"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(got.body), &app); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	out := map[string]bool{}
	for _, d := range app.Domains {
		if d.Enabled == nil {
			t.Fatalf("Domain %s in %s has no enabled", d.Hostname, got.body)
		}
		out[d.Hostname] = *d.Enabled
	}
	return out
}

func TestTurningADomainOffStopsServingItAtOnceAndOnServesItAgain(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	got := s.addDomain(app, "www.shop.test")
	if on := enabledIn(t, got); !on["www.shop.test"] || !on["shop.example.test"] {
		t.Errorf("Domains = %v, want new Domains on", on)
	}
	live := s.deploy(app, "")
	s.runQueued()
	up := s.upstreamOf(app, live)

	got = s.setEnabled(app, "WWW.shop.test", false)
	if got.status != http.StatusOK || enabledIn(t, got)["www.shop.test"] {
		t.Fatalf("turn off = %d %q, want 200 with www.shop.test off", got.status, got.body)
	}
	s.wantRoutes("after turning a Domain off", map[string]string{"shop.example.test": up})

	got = s.setEnabled(app, "www.shop.test", true)
	if got.status != http.StatusOK || !enabledIn(t, got)["www.shop.test"] {
		t.Fatalf("turn on = %d %q, want 200 with www.shop.test on", got.status, got.body)
	}
	s.wantRoutes("after turning it on", map[string]string{"shop.example.test": up, "www.shop.test": up})

	s.setEnabled(app, "www.shop.test", false)
	s.setEnabled(app, "shop.example.test", false)
	s.wantRoutes("after turning every Domain off", map[string]string{})
}

func TestAHostnameThatIsOffStaysReservedToItsApp(t *testing.T) {
	s := newSeam(t)
	shop := s.createApp("shop")
	web := s.createApp("web")
	if got := s.setEnabled(shop, "shop.example.test", false); got.status != http.StatusOK {
		t.Fatalf("turn off = %d %q, want 200", got.status, got.body)
	}

	got := s.addDomain(web, "Shop.Example.test")
	if got.status != http.StatusConflict || fieldOf(t, got) != "hostname" || !strings.Contains(got.body, "used by app shop") {
		t.Errorf("add another App's hostname that's off = %d %q, want a 409 on hostname naming shop", got.status, got.body)
	}
}

func TestTurningOffARedirectsTargetIsRefusedButTheRedirectItselfCanBeTurnedOff(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := s.deploy(app, "")
	s.runQueued()
	up := s.upstreamOf(app, live)
	s.addRedirect(app, "shop.test", "shop.example.test")

	got := s.setEnabled(app, "shop.example.test", false)
	if got.status != http.StatusConflict || fieldOf(t, got) != "enabled" || !strings.Contains(got.body, "shop.test redirects") {
		t.Errorf("turn off a redirect's target = %d %q, want a 409 on enabled naming the redirect", got.status, got.body)
	}
	s.wantRoutes("after the refusal", map[string]string{"shop.example.test": up, "shop.test": "redirect:shop.example.test"})

	if got := s.setEnabled(app, "shop.test", false); got.status != http.StatusOK {
		t.Fatalf("turn off the redirect = %d %q, want 200", got.status, got.body)
	}
	s.wantRoutes("after turning the redirect off", map[string]string{"shop.example.test": up})

	// A redirect that's off doesn't hold its target on.
	if got := s.setEnabled(app, "shop.example.test", false); got.status != http.StatusOK {
		t.Fatalf("turn off a target only an off redirect points to = %d %q, want 200", got.status, got.body)
	}
	got = s.setEnabled(app, "shop.test", true)
	if got.status != http.StatusBadRequest || fieldOf(t, got) != "redirect_to" {
		t.Errorf("turn on a redirect whose target is off = %d %q, want a 400 on redirect_to", got.status, got.body)
	}
	if got := s.addRedirect(app, "www.shop.test", "shop.example.test"); got.status != http.StatusBadRequest || fieldOf(t, got) != "redirect_to" {
		t.Errorf("add a redirect to a Domain that's off = %d %q, want a 400 on redirect_to", got.status, got.body)
	}
	s.wantRoutes("after the refusals", map[string]string{})
}

func TestDomainsThatAreOffStayOffThroughGoLiveAndARestart(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	s.addRedirect(app, "shop.test", "shop.example.test")
	s.setEnabled(app, "www.shop.test", false)
	s.setEnabled(app, "shop.test", false)
	s.deploy(app, "")
	s.runQueued()
	next := s.deploy(app, "")
	s.runQueued()

	want := map[string]string{"shop.example.test": s.upstreamOf(app, next)}
	s.wantRoutes("after go-live", want)

	router := newFakeRouter()
	restarted := service.NewDeployer(service.DeployerDeps{
		Apps: s.store, Deployments: s.store, Runtime: s.runtime, Health: fakeHealth{},
		Router: router, Scheduler: &fakeScheduler{}, DataDir: s.dataDir, Log: slog.New(slog.DiscardHandler),
		Builders: map[domain.BuildType]service.Builder{},
	})
	if err := restarted.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := router.table(); !maps.Equal(got, want) {
		t.Errorf("routes after a restart = %v, want %v", got, want)
	}
}
