package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// An added App Node's Node agent runs Pantalan's proxy for the Domains of
// the Apps on it, with its own Certificates: Pantalan pushes it the
// routes, and the first Node's proxy no longer answers for them.

// backendOn has every container started from now on on the App Node with
// ID node reached at a server that counts the requests it answers.
func (s *seam) backendOn(node string) (hits *atomic.Int32, upstream string) {
	s.t.Helper()
	hits = &atomic.Int32{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Write([]byte("the App"))
	}))
	s.t.Cleanup(backend.Close)
	upstream = backend.Listener.Addr().String()
	s.appNode(node).listenAt(upstream)
	return hits, upstream
}

// waitServes waits until the agent's proxy answers host with want.
func (fa *fakeNodeAgent) waitServes(host string, want int) {
	fa.t.Helper()
	var got proxied
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got = fa.request(host); got.status == want {
			return
		}
		if time.Now().After(deadline) {
			fa.t.Fatalf("the App Node's proxy answers %s with %d %q, want %d", host, got.status, got.body, want)
		}
	}
}

func TestAnAddedAppNodesProxyServesTheDomainsOfItsAppsAndTheFirstNodesDoesnt(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.onNode(node)
	hits, upstream := s.backendOn(node)
	app := s.createApp("shop")

	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	if got := agent.request("shop.example.test"); got.status != http.StatusOK || got.body != "the App" || hits.Load() == 0 {
		t.Errorf("node-b's proxy answers shop.example.test with %d %q, want the App", got.status, got.body)
	}
	if _, routed := s.router.table()["shop.example.test"]; routed {
		t.Errorf("the first Node routes shop.example.test: %v", s.router.table())
	}
	if checked := agent.health.calls(); !slices.Equal(checked, []string{upstream}) {
		t.Errorf("node-b checked %v, want the container's %s", checked, upstream)
	}
	if checked := s.health.calls(); len(checked) != 0 {
		t.Errorf("the first Node checked %v, want nothing: the upstream is on node-b's loopback", checked)
	}
	// The Dashboard stays on the first Node.
	if got := agent.request(strings.TrimPrefix(s.srv.URL, "https://")); got.status != http.StatusNotFound {
		t.Errorf("node-b's proxy answers the Dashboard's host with %d %q, want 404", got.status, got.body)
	}
}

// liveOnAppNode deploys an App named name, with the Domain
// <name>.example.test, live on a new App Node node-b, reached at a
// server of the test's; it returns the App, the Node and its agent.
func (s *seam) liveOnAppNode(name string) (app, node string, agent *fakeNodeAgent) {
	s.t.Helper()
	node, _, agent = s.readyAppNode("node-b")
	s.onNode(node)
	s.backendOn(node)
	app = s.createApp(name)
	if _, status, failure := s.deployed(app); status != "live" {
		s.t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	return app, node, agent
}

func TestRedirectAndTurnedOffDomainsWorkOnAnAddedAppNode(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.liveOnAppNode("shop")

	if got := s.addRedirect(app, "www.shop.example.test", "shop.example.test"); got.status != http.StatusCreated {
		t.Fatalf("add a redirect = %d %q", got.status, got.body)
	}
	if got := agent.request("www.shop.example.test"); got.status != http.StatusPermanentRedirect || got.location != "http://shop.example.test/" {
		t.Errorf("node-b answers the redirect with %d to %q, want 308 to http://shop.example.test/", got.status, got.location)
	}

	if got := s.setEnabled(app, "www.shop.example.test", false); got.status != http.StatusOK {
		t.Fatalf("turn the redirect off = %d %q", got.status, got.body)
	}
	if got := agent.request("www.shop.example.test"); got.status != http.StatusNotFound {
		t.Errorf("node-b answers a Domain turned off with %d, want 404", got.status)
	}
	if got := s.removeDomain(app, "www.shop.example.test"); got.status != http.StatusOK {
		t.Fatalf("remove the redirect = %d %q", got.status, got.body)
	}
	if got := s.setEnabled(app, "shop.example.test", false); got.status != http.StatusOK {
		t.Fatalf("turn the Domain off = %d %q", got.status, got.body)
	}
	if got := agent.request("shop.example.test"); got.status != http.StatusNotFound {
		t.Errorf("node-b answers a Domain turned off with %d, want 404", got.status)
	}
	if got := s.setEnabled(app, "shop.example.test", true); got.status != http.StatusOK {
		t.Fatalf("turn the Domain on = %d %q", got.status, got.body)
	}
	if got := agent.request("shop.example.test"); got.status != http.StatusOK {
		t.Errorf("node-b answers a Domain turned back on with %d, want 200", got.status)
	}
	if table := s.router.table(); len(table) != 0 {
		t.Errorf("the first Node routes %v, want nothing of node-b's", table)
	}
}

func TestAnAddedAppNodeGetsItsDomainsCertificatesFromTheAuthorityChosenAndServesThemThere(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.liveOnAppNode("shop")
	expires := s.clock.Now().Add(90 * 24 * time.Hour)

	agent.certs.issue(t, "shop.example.test", "letsencrypt", expires)

	if cert := s.waitForCertificate(app, "shop.example.test", "issued"); cert["expires_at"] != expires.UTC().Format(time.RFC3339) {
		t.Errorf("the Certificate = %v, want node-b's, expiring %s", cert, expires.UTC().Format(time.RFC3339))
	}
	if got := agent.request("shop.example.test"); got.status != http.StatusPermanentRedirect || got.location != "https://shop.example.test/" {
		t.Errorf("node-b answers plain HTTP with %d to %q, want 308 to HTTPS", got.status, got.location)
	}
	if s.certs.requested("shop.example.test") || s.servedOverHTTPS("shop.example.test") != "" {
		t.Error("the first Node requested or serves node-b's Certificate, want it on node-b only")
	}

	// The authority's choice: staging is requested on node-b, and HTTPS
	// stays on the Certificate it has until that is issued.
	if got := s.setAuthority(app, "shop.example.test", "letsencrypt-staging"); got.status != http.StatusOK {
		t.Fatalf("switch to staging = %d %q", got.status, got.body)
	}
	agent.certs.issue(t, "shop.example.test", "letsencrypt-staging", expires)
	s.waitForCertificate(app, "shop.example.test", "issued")
	if got := s.setAuthority(app, "shop.example.test", "none"); got.status != http.StatusOK {
		t.Fatalf("switch to none = %d %q", got.status, got.body)
	}
	if got := agent.request("shop.example.test"); got.status != http.StatusOK {
		t.Errorf("node-b answers plain HTTP for a Domain on none with %d, want 200: HTTPS stops at once", got.status)
	}
}

func TestACertificateFailureOnAnAddedAppNodeNotifies(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.liveOnAppNode("shop")

	agent.certs.fail(t, "shop.example.test", "letsencrypt", "DNS problem: NXDOMAIN looking up A for shop.example.test")

	if cert := s.waitForCertificate(app, "shop.example.test", "failed"); cert["error"] != "DNS problem: NXDOMAIN looking up A for shop.example.test" {
		t.Errorf("the Certificate = %v, want the authority's error", cert)
	}
	if n := s.onlyNotification("after node-b's request failed"); n.Kind != "certificate_failed" || n.Subject.AppID != app ||
		!strings.HasPrefix(n.Message, "shop.example.test of shop in on ") || !strings.HasSuffix(n.Message, "can't get its Certificate: DNS problem: NXDOMAIN looking up A for shop.example.test") {
		t.Errorf("Notification = %+v, want a certificate_failed of shop.example.test", n)
	}
}

func TestAnAddedAppNodesNodeAgentStartedAgainServesItsDomainsAndCertificatesOnceConnected(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.liveOnAppNode("shop")
	agent.certs.issue(t, "shop.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "shop.example.test", "issued")

	agent.restartProcess() // its proxy starts with no route

	agent.waitServes("shop.example.test", http.StatusPermanentRedirect)
	if agent.certs.requested("shop.example.test") {
		t.Error("node-b requested the Certificate again, want the one on its disk served")
	}
}

func TestWhileAnAddedAppNodeCantBeReachedItsCertificatesWaitForItWithoutFailing(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.liveOnAppNode("shop")

	s.restart() // node-b's Node agent waits to reconnect

	if cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.test"); cert["status"] != "pending" {
		t.Errorf("the Certificate while node-b can't be reached = %v, want pending", cert)
	}
	s.wantNoNotification("while node-b can't be reached")
	agent.reconnect()
	agent.certs.issue(t, "shop.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "shop.example.test", "issued")
	agent.waitServes("shop.example.test", http.StatusPermanentRedirect)
}

func TestAnAppAnswersThePublicIPItsDomainsARecordsMustPointAt(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set("198.51.100.7")
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set("203.0.113.20")
	here := s.createApp("here")
	s.onNode(node)
	there := s.createApp("there")

	for app, want := range map[string]string{here: "198.51.100.7", there: "203.0.113.20"} {
		if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "public_ip") != want {
			t.Errorf("GET the App = %q, want public_ip %s", got.body, want)
		}
	}
}

func TestAnAppMovedToAnAddedAppNodeIsServedThereAndGetsItsCertificateThere(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	s.backendOn(node)
	app := s.createApp("web")
	s.deployed(app)
	s.certs.issue(t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	target := s.createProjectOn("Elsewhere", node)

	if got := s.editApp(app, "web", target, "web"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-b = %d %q", got.status, got.body)
	}
	s.runQueued()

	if got := agent.request("web.example.test"); got.status != http.StatusOK {
		t.Errorf("node-b answers web.example.test with %d %q, want the App", got.status, got.body)
	}
	if _, routed := s.router.table()["web.example.test"]; routed {
		t.Errorf("the first Node still routes web.example.test: %v", s.router.table())
	}
	agent.certs.issue(t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	if s.servedOverHTTPS("web.example.test") != "" {
		t.Error("the first Node still serves web.example.test over HTTPS")
	}
}

func TestAnAppMovedToAnAddedAppNodeStaysServedOnTheFirstNodeUntilLiveThere(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.backendOn(node)
	app := s.createApp("web")
	s.deployed(app)
	s.certs.issue(t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	target := s.createProjectOn("Elsewhere", node)

	if got := s.editApp(app, "web", target, "web"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-b = %d %q", got.status, got.body)
	}

	// Its Deployment on node-b is queued: the first Node serves it still.
	if _, routed := s.router.table()["web.example.test"]; !routed {
		t.Errorf("the first Node stopped routing web.example.test before the App is live on node-b: %v", s.router.table())
	}
	if got := s.servedOverHTTPS("web.example.test"); got != "letsencrypt" {
		t.Errorf("the first Node serves web.example.test over HTTPS with %q before the App is live on node-b, want letsencrypt", got)
	}
}

func TestADeploymentInterruptedOnAnAddedAppNodeHasItsContainerRemovedOnceItsNodeAgentIsBack(t *testing.T) {
	s := newSeam(t)
	app, node, agent := s.liveOnAppNode("shop")
	b := s.appNode(node)
	live := b.containersOf(app)
	// A Deployment Pantalan was starting on node-b when it stopped.
	dep := domain.Deployment{ID: domain.NewID(), AppID: app, Ref: "main", BuildType: domain.BuildDockerfile, Status: domain.DeploymentStarting, NodeID: node, CreatedAt: s.clock.Now()}
	if err := s.store.SaveDeployment(t.Context(), dep); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Start(t.Context(), service.ContainerSpec{Name: "pantalan-" + app + "-" + dep.ID, Image: "pantalan/" + app + ":" + dep.ID, Network: "pantalan-" + s.project(),
		Labels: map[string]string{domain.AppLabel: app, domain.DeploymentLabel: dep.ID}}); err != nil {
		t.Fatal(err)
	}

	s.restart() // node-b's Node agent waits to reconnect
	agent.reconnect()

	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(b.containersOf(app), live); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("containers on node-b = %v, want only the live %v: the interrupted Deployment's removed", b.containersOf(app), live)
		}
	}
}
