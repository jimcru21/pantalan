package httpapi_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// On an added App Node, a Cloudflare Origin CA Certificate's key and CSR
// are made by its Node agent, and only the CSR and the signed
// Certificate cross its link: Pantalan's Node has Cloudflare sign it,
// with the token that never leaves it (ADR 0015).

// liveOriginOnNodeB deploys an App named shop live on a new App Node
// node-b, whose Public IP is nodeBIP, adds it shop.example.com on
// Cloudflare Origin CA and waits for its Certificate; it returns the App
// and node-b's agent.
func (s *seam) liveOriginOnNodeB() (app string, agent *fakeNodeAgent) {
	s.t.Helper()
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)
	s.onNode(node)
	s.backendOn(node)
	app = s.createApp("shop")
	if _, status, failure := s.deployed(app); status != "live" {
		s.t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if got := s.addDomainOn(app, "shop.example.com", originCA); got.status != http.StatusCreated {
		s.t.Fatalf("add shop.example.com on %s = %d %s, want 201", originCA, got.status, got.body)
	}
	s.waitForCertificate(app, "shop.example.com", "issued")
	return app, agent
}

func TestAnOriginCADomainOnAnAddedAppNodeGetsItsCertificateFromACSRMadeThere(t *testing.T) {
	s := withCloudflare(t)

	_, agent := s.liveOriginOnNodeB()

	if signed, _ := s.cloudflare.originCertificates(); !slices.Equal(signed, []string{"shop.example.com"}) {
		t.Errorf("Cloudflare signed %q, want one for shop.example.com", signed)
	}
	// node-b installed it for the key it made its CSR with.
	if _, ok, _ := agent.certs.Held(t.Context(), "shop.example.com", originCA); !ok {
		t.Error("node-b holds no Origin CA Certificate for shop.example.com")
	}
	if _, ok, _ := s.certs.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("the first Node holds node-b's Origin CA Certificate")
	}
	agent.waitServes("shop.example.com", http.StatusForbidden)
	if got := agent.requestFrom("shop.example.com", "104.16.0.1:1234"); got.status != http.StatusPermanentRedirect {
		t.Errorf("added App Node from a Cloudflare peer = %d, want 308 to HTTPS", got.status)
	}
	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Proxied: true, Managed: true})
}

func TestAnOriginCACertificateOnAnAddedAppNodeRenewsThereFrom30DaysBeforeExpiry(t *testing.T) {
	s := withCloudflare(t)
	app, agent := s.liveOriginOnNodeB()

	s.clock.advance(fifteenYears - 29*24*time.Hour)
	s.certificates.CheckExpiry(t.Context())

	renewed := s.clock.Now().Add(fifteenYears)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		cert := certificateOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com")
		if cert["status"] == "issued" && cert["expires_at"] == renewed.UTC().Format(time.RFC3339) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("certificate 29 days before expiry = %v, want renewed, expiring %s", cert, renewed)
		}
	}
	if expires, ok, _ := agent.certs.Held(t.Context(), "shop.example.com", originCA); !ok || !expires.Equal(renewed.Truncate(time.Second)) {
		t.Errorf("node-b holds a Certificate expiring %s (%t), want the renewed one, expiring %s", expires, ok, renewed)
	}
}

func TestRemovingAnOriginCADomainOnAnAddedAppNodeRevokesItsCertificateThere(t *testing.T) {
	s := withCloudflare(t)
	app, agent := s.liveOriginOnNodeB()

	if got := s.removeDomain(app, "shop.example.com"); got.status != http.StatusOK {
		t.Fatalf("remove = %d %s", got.status, got.body)
	}

	s.waitForRevoked("1")
	if _, ok, _ := agent.certs.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("node-b still holds the revoked Certificate")
	}
}

func TestMovingAnOriginCADomainSwitchesItsRecordOnceTheNewNodeHoldsItsCertificateAndRevokesTheOldOne(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	s.moveToNodeB(app)
	s.runQueued()

	s.waitForRevoked("1") // the first Node's
	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Proxied: true, Managed: true})
	if signed, _ := s.cloudflare.originCertificates(); len(signed) != 2 {
		t.Errorf("Cloudflare signed %q, want a second Certificate, node-b's", signed)
	}
	if _, ok, _ := s.certs.Held(t.Context(), "shop.example.com", originCA); ok {
		t.Error("the first Node still holds its revoked Certificate")
	}
}

func TestAnAppNodeMoveKeepsServingUntilOriginCAIsInstalledOnTheDestination(t *testing.T) {
	const host = "shop.example.com"
	s := withCloudflare(t, withProxy())
	app := s.originDomain(host)
	s.deployNow(app, "v1")
	s.waitForCertificate(app, host, "issued")
	node, _, agent := s.readyAppNode("destination")
	agent.publicIP.set(nodeBIP)
	s.backendOn(node)
	if got := s.moveNode(app, node); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %q, want 202", got.status, got.body)
	}
	release := s.cloudflare.stick("SignOriginCertificate")
	defer release()
	done := s.runQueuedInBackground()
	s.cloudflare.waitAsked(t)
	if got := s.servedOverHTTPS(host); got != originCA {
		t.Errorf("first Node serves %q before cutover, want the Origin CA Certificate", got)
	}
	if got := s.throughProxy(host); got != http.StatusForbidden {
		t.Errorf("direct request to the first Node before cutover = %d, want 403", got)
	}
	s.wantRecords(proxiedRecord("z1", "rec1", host))
	if got := agent.request(host); got.status != http.StatusNotFound {
		t.Errorf("destination before its Certificate = %d, want 404", got.status)
	}
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "pending_node_id") != node || field(t, got, "serving_public_ip") != publicIP {
		t.Errorf("App before the destination Certificate = %q, want pending and still Serving at the old IP", got.body)
	}

	release()
	<-done
	s.waitPointing(map[string]string{host: nodeBIP})
	agent.waitServes(host, http.StatusForbidden)
	if got := agent.requestFrom(host, "[2606:4700::1]:1234"); got.status != http.StatusPermanentRedirect {
		t.Errorf("destination from a Cloudflare peer = %d, want 308 to HTTPS", got.status)
	}
	s.waitForRevoked("1")
	if got := s.throughProxy(host); got != http.StatusNotFound {
		t.Errorf("first Node after cutover = %d, want 404", got)
	}
}

func TestAnOriginCADomainWhoseNewNodeCantGetItsCertificateKeepsItsRecordAtTheOldNodeAndNotifies(t *testing.T) {
	s := withCloudflare(t)
	app := s.originDomain("shop.example.com")
	s.deployNow(app, "")
	s.cloudflare.fail("Internal error")

	s.moveToNodeB(app)
	s.runQueued()

	s.waitForCertificate(app, "shop.example.com", "failed")
	s.wantRecords(proxiedRecord("z1", "rec1", "shop.example.com"))
	if st := dnsRecordOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); st != "managed" {
		t.Errorf("dns record = %q, want managed: no switch tried before node-b holds its Certificate", st)
	}
	ns := s.listNotifications()
	if !slices.ContainsFunc(ns, func(n notification) bool {
		return n.Kind == "certificate_failed" && n.Subject.AppID == app && strings.Contains(n.Message, "Internal error")
	}) {
		t.Errorf("Notifications = %+v, want a certificate_failed of shop.example.com", ns)
	}
	if _, revoked := s.cloudflare.originCertificates(); len(revoked) != 0 {
		t.Errorf("revoked %q while the move is unfinished, want nothing", revoked)
	}

	// Once node-b gets it, on its retry, the move completes.
	s.cloudflare.fail("")
	s.clock.advance(firstRetryDelay)
	s.waitForRevoked("1")
	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Proxied: true, Managed: true})
}

func TestAnOriginCADomainsRecordSwitchesOnlyOnceTheAppNodeItWentLiveOnHoldsItsCertificate(t *testing.T) {
	const shop, newIP = "shop.example.com", "198.51.100.21"
	for _, c := range []struct {
		name  string
		apart func(s *seam, agent *fakeNodeAgent)
	}{
		{"its Node agent connecting again", func(_ *seam, agent *fakeNodeAgent) { agent.cut() }},
		{"a restart, then its Node agent connecting", func(s *seam, _ *fakeNodeAgent) { s.restart() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain(shop)
			if _, status, failure := s.deployed(app); status != "live" {
				t.Fatalf("the Deployment = %s %q, want live", status, failure)
			}
			node, _, agent := s.readyAppNode("node-b")
			agent.publicIP.set(nodeBIP)
			s.backendOn(node)
			s.otherLiveOn(node)
			s.queueLegacyNodeMove(app, node)
			answer := cantBeAsked(agent)
			s.runQueued() // live on node-b, which can't say whether it holds shop's Certificate

			c.apart(s, agent)
			agent.publicIP.set(newIP)
			s.reconnected(node, agent)

			s.waitPointing(map[string]string{shop: publicIP, "other.example.com": newIP})
			got := s.get("/api/v1/apps/"+app, withToken(adminToken))
			if got.status != http.StatusOK || field(t, got, "serving_public_ip") != newIP {
				t.Errorf("GET should show the Serving App Node while Origin CA holds DNS at the old one: %d %q", got.status, got.body)
			}
			answer()
			s.clock.advance(firstRetryDelay)
			s.waitPointing(map[string]string{shop: newIP, "other.example.com": newIP})
		})
	}
}

// firstRetryDelay is when a failed Certificate request is first retried.
const firstRetryDelay = 5 * time.Minute
