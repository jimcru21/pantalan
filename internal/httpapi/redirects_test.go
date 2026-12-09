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

// A Domain can redirect instead of serve: it names a serving Domain of
// the same App, and the proxy answers it with a 308 to that hostname. The
// fake router's table writes a redirect as "redirect:<target>".

func (s *seam) addRedirect(appID, hostname, target string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"hostname":%q,"redirect_to":%q}`, hostname, target)
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/domains", body, withToken(adminToken))
}

func (s *seam) setRedirect(appID, hostname, target string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"redirect_to":%q}`, target)
	return s.do(http.MethodPatch, "/api/v1/apps/"+appID+"/domains/"+hostname, body, withToken(adminToken))
}

// redirectsIn is, by hostname, where each Domain of the App in got
// redirects: "" for one that serves.
func redirectsIn(t *testing.T, got response) map[string]string {
	t.Helper()
	var app struct {
		Domains []struct {
			Hostname   string `json:"hostname"`
			RedirectTo string `json:"redirect_to"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(got.body), &app); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	out := map[string]string{}
	for _, d := range app.Domains {
		out[d.Hostname] = d.RedirectTo
	}
	return out
}

func TestARedirectDomainRedirectsToItsTargetAtOnce(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := s.deploy(app, "")
	s.runQueued()

	got := s.addRedirect(app, "Shop.test", "SHOP.example.test")
	if got.status != http.StatusCreated {
		t.Fatalf("add a redirect = %d %q, want 201", got.status, got.body)
	}
	if r := redirectsIn(t, got); r["shop.test"] != "shop.example.test" || r["shop.example.test"] != "" {
		t.Errorf("Domains = %v, want shop.test redirecting to shop.example.test, which serves", r)
	}
	s.wantRoutes("after adding a redirect", map[string]string{
		"shop.example.test": s.upstreamOf(app, live),
		"shop.test":         "redirect:shop.example.test",
	})
}

func TestARedirectToAnythingButAServingDomainOfTheSameAppIsRefused(t *testing.T) {
	s := newSeam(t)
	s.createApp("web")
	app := s.createApp("shop")
	if got := s.addRedirect(app, "shop.test", "shop.example.test"); got.status != http.StatusCreated {
		t.Fatalf("add a redirect = %d %q, want 201", got.status, got.body)
	}

	for target, why := range map[string]string{
		"web.example.test":     "another App's Domain",
		"shop.test":            "a redirect",
		"www.shop.test":        "itself",
		"nowhere.example.test": "an unknown hostname",
	} {
		if got := s.addRedirect(app, "www.shop.test", target); got.status != http.StatusBadRequest || fieldOf(t, got) != "redirect_to" {
			t.Errorf("add a redirect to %s = %d %q, want a 400 on redirect_to", why, got.status, got.body)
		}
		if why == "itself" {
			target = "shop.example.test" // PATCH the serving Domain to itself
			if got := s.setRedirect(app, target, target); got.status != http.StatusBadRequest || fieldOf(t, got) != "redirect_to" {
				t.Errorf("redirect a Domain to itself = %d %q, want a 400 on redirect_to", got.status, got.body)
			}
			continue
		}
		if got := s.setRedirect(app, "shop.test", target); got.status != http.StatusBadRequest || fieldOf(t, got) != "redirect_to" {
			t.Errorf("re-point a redirect to %s = %d %q, want a 400 on redirect_to", why, got.status, got.body)
		}
	}
}

func TestARedirectsTargetCantBeRemovedOrMadeARedirectUntilItsRedirectsChange(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	s.addRedirect(app, "shop.test", "shop.example.test")

	got := s.removeDomain(app, "shop.example.test")
	if got.status != http.StatusConflict || !strings.Contains(got.body, "shop.test redirects") {
		t.Errorf("remove a redirect's target = %d %q, want a 409 naming the redirect", got.status, got.body)
	}
	got = s.setRedirect(app, "shop.example.test", "www.shop.test")
	if got.status != http.StatusConflict || fieldOf(t, got) != "redirect_to" || !strings.Contains(got.body, "shop.test redirects") {
		t.Errorf("make a redirect's target a redirect = %d %q, want a 409 on redirect_to naming the redirect", got.status, got.body)
	}

	if got := s.setRedirect(app, "shop.test", "www.shop.test"); got.status != http.StatusOK {
		t.Fatalf("re-point the redirect = %d %q, want 200", got.status, got.body)
	}
	if got := s.removeDomain(app, "shop.example.test"); got.status != http.StatusOK {
		t.Errorf("remove the old target once nothing redirects to it = %d %q, want 200", got.status, got.body)
	}
}

func TestSwitchingOrRePointingADomainChangesTheRoutesAtOnce(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	s.mustAddDomain(app, "shop.test")
	live := s.deploy(app, "")
	s.runQueued()
	up := s.upstreamOf(app, live)

	got := s.setRedirect(app, "Shop.TEST", "WWW.shop.test")
	if got.status != http.StatusOK || redirectsIn(t, got)["shop.test"] != "www.shop.test" {
		t.Fatalf("switch to redirect = %d %q, want 200 with shop.test redirecting to www.shop.test", got.status, got.body)
	}
	s.wantRoutes("after switching to redirect", map[string]string{
		"shop.example.test": up, "www.shop.test": up, "shop.test": "redirect:www.shop.test",
	})

	s.setRedirect(app, "shop.test", "shop.example.test")
	s.wantRoutes("after re-pointing", map[string]string{
		"shop.example.test": up, "www.shop.test": up, "shop.test": "redirect:shop.example.test",
	})

	got = s.setRedirect(app, "shop.test", "")
	if got.status != http.StatusOK || redirectsIn(t, got)["shop.test"] != "" {
		t.Fatalf("switch to serve = %d %q, want 200 with shop.test serving", got.status, got.body)
	}
	s.wantRoutes("after switching to serve", map[string]string{
		"shop.example.test": up, "www.shop.test": up, "shop.test": up,
	})

	s.addRedirect(app, "old.shop.test", "shop.test")
	s.removeDomain(app, "old.shop.test")
	s.wantRoutes("after removing a redirect", map[string]string{
		"shop.example.test": up, "www.shop.test": up, "shop.test": up,
	})
}

func TestChangingAnUnknownDomainIsNotFound(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	if got := s.setRedirect(app, "nope.test", ""); got.status != http.StatusNotFound {
		t.Errorf("change an unknown Domain = %d %q, want 404", got.status, got.body)
	}
	if got := s.setRedirect("nope", "shop.example.test", ""); got.status != http.StatusNotFound {
		t.Errorf("change a Domain of an unknown App = %d %q, want 404", got.status, got.body)
	}
}

func TestRedirectsSurviveGoLiveAndARestart(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.addRedirect(app, "shop.test", "shop.example.test")
	s.deploy(app, "")
	s.runQueued()
	next := s.deploy(app, "")
	s.runQueued()

	want := map[string]string{"shop.example.test": s.upstreamOf(app, next), "shop.test": "redirect:shop.example.test"}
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
