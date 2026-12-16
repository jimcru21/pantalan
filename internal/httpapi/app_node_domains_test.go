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

// midMove has an App web, live on the first Node with its Certificate
// issued there, moved to a Project on a new App Node node-b, where its
// Deployment is queued; it returns the App, node-b, its agent, and the
// Project the App was in.
func (s *seam) midMove() (app, node string, agent *fakeNodeAgent, home string) {
	s.t.Helper()
	node, _, agent = s.readyAppNode("node-b")
	s.backendOn(node)
	app = s.createApp("web")
	s.deployed(app)
	s.certs.issue(s.t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	home = s.project()
	if got := s.editApp(app, "web", s.createProjectOn("Elsewhere", node), "web"); got.status != http.StatusOK {
		s.t.Fatalf("PUT a move to node-b = %d %q", got.status, got.body)
	}
	return app, node, agent, home
}

// wantServedOnFirstNode waits until the first Node routes hostname and
// serves it over HTTPS with authority's Certificate.
func (s *seam) wantServedOnFirstNode(hostname, authority string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		_, routed := s.router.table()[hostname]
		got := s.servedOverHTTPS(hostname)
		if routed && got == authority {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the first Node routes %s: %t, serves it over HTTPS with %q; want routed, with %s", hostname, routed, got, authority)
		}
	}
}

// reconnected lets agent, App Node node's, connect again after a
// restart, and waits until it has.
func (s *seam) reconnected(node string, agent *fakeNodeAgent) {
	s.t.Helper()
	agent.reconnect()
	s.nodeInList(node, `{"id":"`+node+`","status":{"level":"ok","reasons":["Healthy"]}}`)
}

// liveOnNodeB has the Deployment queued on node-b go live, and checks
// that the App's Certificate is then requested and served there, and its
// HTTPS leaves the first Node.
func (s *seam) liveOnNodeB(app string, agent *fakeNodeAgent) {
	s.t.Helper()
	s.runQueued()
	agent.certs.issue(s.t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	agent.waitServes("web.example.test", http.StatusPermanentRedirect)
	if _, routed := s.router.table()["web.example.test"]; routed || s.servedOverHTTPS("web.example.test") != "" {
		s.t.Errorf("the first Node still routes or serves web.example.test over HTTPS once the App is live on node-b")
	}
}

// A moved App's Domains are served, over HTTPS too, on the App Node it is
// live on until it is live on the new one, whatever the Admin does
// meanwhile and however often Pantalan restarts.
func TestAnAppMovedToAnAddedAppNodeStaysServedOnTheFirstNodeUntilLiveThere(t *testing.T) {
	const host = "web.example.test"
	t.Run("as it is", func(t *testing.T) {
		s := newSeam(t)
		app, _, agent, _ := s.midMove()
		s.wantServedOnFirstNode(host, "letsencrypt")
		s.liveOnNodeB(app, agent)
	})
	t.Run("a Domain saved unchanged", func(t *testing.T) {
		s := newSeam(t)
		app, _, agent, _ := s.midMove()
		if got := s.setAuthority(app, host, "letsencrypt"); got.status != http.StatusOK {
			t.Fatalf("save the Domain = %d %q", got.status, got.body)
		}
		s.wantServedOnFirstNode(host, "letsencrypt")
		if agent.certs.requested(host) {
			t.Error("node-b was asked for the Certificate before the App is live there")
		}
		s.liveOnNodeB(app, agent)
	})
	t.Run("a Domain turned off and on", func(t *testing.T) {
		s := newSeam(t)
		app, _, agent, _ := s.midMove()
		s.setEnabled(app, host, false)
		if got := s.setEnabled(app, host, true); got.status != http.StatusOK {
			t.Fatalf("turn the Domain on = %d %q", got.status, got.body)
		}
		s.wantServedOnFirstNode(host, "letsencrypt")
		s.liveOnNodeB(app, agent)
	})
	t.Run("a Domain added", func(t *testing.T) {
		s := newSeam(t)
		app, _, agent, _ := s.midMove()
		s.mustAddDomain(app, "www.web.example.test")
		s.certs.issue(t, "www.web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
		s.wantServedOnFirstNode("www.web.example.test", "letsencrypt")
		if agent.certs.requested("www.web.example.test") {
			t.Error("node-b was asked for the added Domain's Certificate before the App is live there")
		}
	})
	t.Run("a switch of Certificate authority", func(t *testing.T) {
		s := newSeam(t)
		app, _, _, _ := s.midMove()
		if got := s.setAuthority(app, host, "letsencrypt-staging"); got.status != http.StatusOK {
			t.Fatalf("switch to staging = %d %q", got.status, got.body)
		}
		s.wantServedOnFirstNode(host, "letsencrypt") // until staging's is issued
		s.certs.issue(t, host, "letsencrypt-staging", s.clock.Now().Add(90*24*time.Hour))
		s.wantServedOnFirstNode(host, "letsencrypt-staging")
	})
	t.Run("a retry", func(t *testing.T) {
		s := newSeam(t)
		app, _, _, _ := s.midMove()
		s.mustAddDomain(app, "www.web.example.test")
		s.failAndWait(app, "www.web.example.test", "letsencrypt")
		if got := s.retryCertificate(app, "www.web.example.test"); got.status != http.StatusOK {
			t.Fatalf("retry = %d %q", got.status, got.body)
		}
		s.certs.issue(t, "www.web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
		s.wantServedOnFirstNode("www.web.example.test", "letsencrypt")
	})
	t.Run("a Domain removed", func(t *testing.T) {
		s := newSeam(t)
		app, _, _, _ := s.midMove()
		if got := s.removeDomain(app, host); got.status != http.StatusOK {
			t.Fatalf("remove the Domain = %d %q", got.status, got.body)
		}
		if _, routed := s.router.table()[host]; routed || s.servedOverHTTPS(host) != "" {
			t.Error("the first Node still routes or serves the removed Domain over HTTPS")
		}
		if s.heldBy(host, "letsencrypt") {
			t.Error("the first Node still holds the removed Domain's Certificate")
		}
	})
	t.Run("a restart", func(t *testing.T) {
		s := newSeam(t)
		app, node, agent, _ := s.midMove()
		s.restart()
		s.reconnected(node, agent)
		s.wantServedOnFirstNode(host, "letsencrypt")
		s.liveOnNodeB(app, agent)
	})
	t.Run("a failed Deployment then a restart", func(t *testing.T) {
		s := newSeam(t)
		app, node, agent, _ := s.midMove()
		s.builder.fail("the build broke")
		s.runQueued()
		s.restart()
		s.reconnected(node, agent)
		s.wantServedOnFirstNode(host, "letsencrypt")
		s.builder.fail("")
		s.deploy(app, "")
		s.liveOnNodeB(app, agent)
	})
	t.Run("a move back after a failed move", func(t *testing.T) {
		s := newSeam(t)
		app, node, agent, home := s.midMove()
		s.builder.fail("the build broke")
		s.runQueued()
		s.restart()
		s.reconnected(node, agent)
		if got := s.editApp(app, "web", home, "web"); got.status != http.StatusOK {
			t.Fatalf("PUT a move back = %d %q", got.status, got.body)
		}
		s.runQueued()
		s.wantServedOnFirstNode(host, "letsencrypt")
	})
	t.Run("the App deleted", func(t *testing.T) {
		s := newSeam(t)
		app, node, agent, _ := s.midMove()
		s.builder.fail("the build broke")
		s.runQueued()
		s.restart()
		s.reconnected(node, agent)
		if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Fatalf("DELETE the App = %d %q, want 204", got.status, got.body)
		}
		if s.heldBy(host, "letsencrypt") {
			t.Error("the first Node still holds the deleted App's Certificate")
		}
	})
}

func TestAnAppMovedBetweenTwoAddedAppNodesStaysServedOnTheFirstUntilLiveOnTheOther(t *testing.T) {
	const host = "shop.example.test"
	s := newSeam(t)
	app, nodeB, b := s.liveOnAppNode("shop")
	b.certs.issue(t, host, "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, host, "issued")
	nodeC, _, c := s.readyAppNode("node-c")
	s.backendOn(nodeC)
	if got := s.editApp(app, "shop", s.createProjectOn("Elsewhere", nodeC), "shop"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-c = %d %q", got.status, got.body)
	}

	s.setAuthority(app, host, "letsencrypt") // saved unchanged
	s.restart()
	s.reconnected(nodeB, b)
	s.reconnected(nodeC, c)

	b.waitServes(host, http.StatusPermanentRedirect)
	if c.certs.requested(host) {
		t.Error("node-c was asked for the Certificate before the App is live there")
	}
	s.runQueued()
	c.certs.issue(t, host, "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, host, "issued")
	c.waitServes(host, http.StatusPermanentRedirect)
	b.waitServes(host, http.StatusNotFound)
}

func TestAnAppMovedWithNothingLiveGetsItsCertificatesOnItsNewAppNodeAtOnce(t *testing.T) {
	s := newSeam(t)
	node, _, agent := s.readyAppNode("node-b")
	app := s.createApp("web")
	if got := s.editApp(app, "web", s.createProjectOn("Elsewhere", node), "web"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-b = %d %q", got.status, got.body)
	}

	agent.certs.issue(t, "web.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "web.example.test", "issued")
	if s.servedOverHTTPS("web.example.test") != "" {
		t.Error("the first Node serves web.example.test over HTTPS, want it on node-b")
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
