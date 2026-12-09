package httpapi_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// An App has a list of Domains, oldest first, and the proxy serves its
// live Deployment at every one of them. Adding or removing a Domain
// changes what the proxy serves at once, with no redeploy. An App with no
// Domain is private: the proxy routes nothing to it.

// createPrivateApp creates an App named name with no Domain in the seam's
// Project through the API, and returns its ID.
func (s *seam) createPrivateApp(name string) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/%s.git","branch":"main","port":8080}`,
		s.project(), name, name)
	got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create App %s = %d %q, want 201", name, got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

func (s *seam) addDomain(appID, hostname string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/domains", fmt.Sprintf(`{"hostname":%q}`, hostname), withToken(adminToken))
}

func (s *seam) removeDomain(appID, hostname string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/apps/"+appID+"/domains/"+hostname, "", withToken(adminToken))
}

// mustAddDomain adds hostname to the App, failing unless it's a 201.
func (s *seam) mustAddDomain(appID, hostname string) {
	s.t.Helper()
	if got := s.addDomain(appID, hostname); got.status != http.StatusCreated {
		s.t.Fatalf("add Domain %s = %d %q, want 201", hostname, got.status, got.body)
	}
}

// hostnamesIn is the hostnames of the App in got, in the order listed.
func hostnamesIn(t *testing.T, got response) []string {
	t.Helper()
	var app struct {
		Domains []struct {
			Hostname  string `json:"hostname"`
			CreatedAt string `json:"created_at"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(got.body), &app); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	if app.Domains == nil {
		t.Fatalf("body %s has no domains list", got.body)
	}
	hosts := []string{}
	for _, d := range app.Domains {
		if d.CreatedAt == "" {
			t.Errorf("Domain %s has no created_at", d.Hostname)
		}
		hosts = append(hosts, d.Hostname)
	}
	return hosts
}

// upstreamOf is where the proxy reaches a Deployment's container.
func (s *seam) upstreamOf(appID, depID string) string {
	s.t.Helper()
	got := s.get("/api/v1/apps/"+appID+"/deployments/"+depID, withToken(adminToken))
	upstream, _ := field(s.t, got, "upstream").(string)
	if upstream == "" {
		s.t.Fatalf("Deployment %s has no upstream: %s", depID, got.body)
	}
	return upstream
}

func (s *seam) wantRoutes(when string, want map[string]string) {
	s.t.Helper()
	if got := s.router.table(); !maps.Equal(got, want) {
		s.t.Errorf("routes %s = %v, want %v", when, got, want)
	}
}

func TestAnAppCreatedWithNoDomainIsPrivate(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("worker")

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if hosts := hostnamesIn(t, got); len(hosts) != 0 {
		t.Errorf("Domains of a new App = %v, want none", hosts)
	}
	s.deploy(app, "")
	s.runQueued()
	s.wantRoutes("after a private App went live", map[string]string{})
}

func TestCreatingOrUpdatingAnAppNoLongerTakesADomain(t *testing.T) {
	s := newSeam(t)
	body := fmt.Sprintf(`{"project_id":%q,"name":"web","repo_url":"https://example.test/web.git","domain":"web.example.test"}`, s.project())
	if got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("POST an App with a domain = %d %q, want 400", got.status, got.body)
	}
	app := s.createApp("web")
	if got := s.do(http.MethodPut, "/api/v1/apps/"+app, body, withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("PUT an App with a domain = %d %q, want 400", got.status, got.body)
	}
}

func TestAddingADomainServesTheLiveDeploymentThereAtOnce(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	live := s.deploy(app, "")
	s.runQueued()

	got := s.addDomain(app, "WWW.Shop.TEST")
	if got.status != http.StatusCreated {
		t.Fatalf("add a Domain = %d %q, want 201", got.status, got.body)
	}
	if hosts := hostnamesIn(t, got); !slices.Equal(hosts, []string{"shop.example.test", "www.shop.test"}) {
		t.Errorf("Domains after adding one = %v, want the old one first, the new one lowercased", hosts)
	}
	up := s.upstreamOf(app, live)
	s.wantRoutes("after adding a Domain", map[string]string{"shop.example.test": up, "www.shop.test": up})
}

func TestRemovingADomainStopsServingItAtOnce(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	live := s.deploy(app, "")
	s.runQueued()

	got := s.removeDomain(app, "SHOP.example.test")
	if got.status != http.StatusOK {
		t.Fatalf("remove a Domain = %d %q, want 200", got.status, got.body)
	}
	if hosts := hostnamesIn(t, got); !slices.Equal(hosts, []string{"www.shop.test"}) {
		t.Errorf("Domains after removing one = %v, want [www.shop.test]", hosts)
	}
	s.wantRoutes("after removing a Domain", map[string]string{"www.shop.test": s.upstreamOf(app, live)})

	if got := s.removeDomain(app, "shop.example.test"); got.status != http.StatusNotFound {
		t.Errorf("remove it again = %d %q, want 404", got.status, got.body)
	}
}

func TestChangingTheDomainsOfAnAppWithNothingLiveRoutesNothing(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	s.removeDomain(app, "shop.example.test")

	s.wantRoutes("with nothing live", map[string]string{})
}

func TestTheFirstGoLiveServesEveryDomainTheAppHasThen(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.mustAddDomain(app, "www.shop.test")

	dep := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, dep)
	s.wantRoutes("after the first go-live", map[string]string{"shop.test": up, "www.shop.test": up})
}

func TestTheNextGoLiveMovesEveryDomainToTheNewDeployment(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	s.deploy(app, "")
	s.runQueued()

	next := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, next)
	s.wantRoutes("after the next go-live", map[string]string{"shop.example.test": up, "www.shop.test": up})
}

// A Deployment that was building while the Domains changed goes live on
// the Domains the App has at go-live.
func TestADeploymentRunningThroughADomainChangeGoesLiveOnTheDomainsOfThatMoment(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.deploy(app, "")
	s.runQueued()
	builds := s.builder.hold()
	next := s.deploy(app, "")
	ran := s.runQueuedInBackground()
	builds.started(t)

	s.mustAddDomain(app, "store.example.test")
	s.removeDomain(app, "shop.example.test")
	builds.finish()
	<-ran

	s.wantRoutes("after go-live", map[string]string{"store.example.test": s.upstreamOf(app, next)})
}

func TestARestartServesEveryDomainOfEachLiveApp(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	s.mustAddDomain(app, "www.shop.test")
	live := s.deploy(app, "")
	s.runQueued()
	s.createApp("idle")

	// A restart: a new Deployer with an empty route table on the same store.
	router := newFakeRouter()
	restarted := service.NewDeployer(service.DeployerDeps{
		Apps: s.store, Deployments: s.store, Runtime: s.runtime, Health: fakeHealth{},
		Router: router, Scheduler: &fakeScheduler{}, DataDir: s.dataDir, Log: slog.New(slog.DiscardHandler),
		Builders: map[domain.BuildType]service.Builder{},
	})
	if err := restarted.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}

	up := s.upstreamOf(app, live)
	want := map[string]string{"shop.example.test": up, "www.shop.test": up}
	if got := router.table(); !maps.Equal(got, want) {
		t.Errorf("routes after a restart = %v, want %v", got, want)
	}
}

func TestAHostnameAnotherAppHasIsRefusedNamingThatApp(t *testing.T) {
	s := newSeam(t)
	s.createApp("web")
	shop := s.createApp("shop")

	for _, host := range []string{"web.example.test", "Web.Example.Test"} {
		got := s.addDomain(shop, host)
		if got.status != http.StatusConflict || fieldOf(t, got) != "hostname" || !strings.Contains(got.body, "web") {
			t.Errorf("add %s, which App web has = %d %q, want a 409 on hostname naming web", host, got.status, got.body)
		}
	}
	if got := s.removeDomain(shop, "web.example.test"); got.status != http.StatusNotFound {
		t.Errorf("remove App web's Domain from App shop = %d %q, want 404", got.status, got.body)
	}
}

func TestAHostnameThatIsNotBareIsRefused(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")

	for _, host := range []string{"", "http://web.test", "web.test/path", "web.test:8080", "web test"} {
		if got := s.addDomain(app, host); got.status != http.StatusBadRequest || fieldOf(t, got) != "hostname" {
			t.Errorf("add Domain %q = %d %q, want a 400 on hostname", host, got.status, got.body)
		}
	}
}

func TestAddingADomainToAnUnknownAppIsNotFound(t *testing.T) {
	s := newSeam(t)
	if got := s.addDomain("nope", "web.test"); got.status != http.StatusNotFound {
		t.Errorf("add a Domain to an unknown App = %d %q, want 404", got.status, got.body)
	}
}

func TestDeletingAnAppFreesItsHostnames(t *testing.T) {
	s := newSeam(t)
	web := s.createApp("web")
	s.mustAddDomain(web, "www.web.test")
	s.deploy(web, "")
	s.runQueued()

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+web, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete the App = %d %q, want 204", got.status, got.body)
	}
	s.wantRoutes("after deleting the App", map[string]string{})

	other := s.createPrivateApp("other")
	s.mustAddDomain(other, "web.example.test")
	s.mustAddDomain(other, "www.web.test")
}

func TestMovingAnAppToAnotherProjectKeepsItsDomains(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddDomain(app, "www.web.test")
	live := s.deploy(app, "")
	s.runQueued()

	got := s.editApp(app, "web", s.createProject("Elsewhere"), "web")
	if got.status != http.StatusOK {
		t.Fatalf("move the App = %d %q, want 200", got.status, got.body)
	}
	if hosts := hostnamesIn(t, got); !slices.Equal(hosts, []string{"web.example.test", "www.web.test"}) {
		t.Errorf("Domains after the move = %v, want both kept", hosts)
	}
	up := s.upstreamOf(app, live)
	s.wantRoutes("after the move", map[string]string{"web.example.test": up, "www.web.test": up})
}
