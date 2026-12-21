package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

// An App Node can be connected and still not answer when asked about its
// Certificates. The first Node looks up a Certificate at each HTTPS
// handshake and each plain HTTP request, so that must never wait on one:
// only the stuck App Node's own Domains wait for it.

// withAppNodeToStick has here.example.test, of an App on the first Node,
// and the Dashboard Domain dash.test served over HTTPS there, and
// shop.example.test, of an App live on node-b, issued on node-b; it
// returns that App and node-b's agent.
func withAppNodeToStick(t *testing.T) (s *seam, app string, agent *fakeNodeAgent) {
	t.Helper()
	s = newSeam(t)
	if got := s.setDashboardDomain("dash.test"); got.status != http.StatusOK {
		t.Fatalf("set the Dashboard Domain = %d %q", got.status, got.body)
	}
	s.certs.issue(t, "dash.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForDashboardCertificate("issued")
	here := s.createApp("here")
	s.certs.issue(t, "here.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(here, "here.example.test", "issued")
	app, node, agent := s.liveOnAppNode("shop")
	agent.certs.issue(t, "shop.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "shop.example.test", "issued")
	s.watchingOn(node)
	return s, app, agent
}

// inBackground runs call, which may wait on a stuck Node, in the
// background; what it answers arrives on the channel returned.
func inBackground(call func() response) <-chan response {
	got := make(chan response, 1)
	go func() { got <- call() }()
	return got
}

// waitFor waits up to 5s for what a call in the background answers.
func waitFor(t *testing.T, got <-chan response) response {
	t.Helper()
	select {
	case r := <-got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("a call still waits 5s after the Node answered")
		return response{}
	}
}

// lookUpAtOnce is servedOverHTTPS, failing the test unless the first
// Node answers it within a second.
func (s *seam) lookUpAtOnce(hostname string) string {
	s.t.Helper()
	served := make(chan string, 1)
	go func() {
		authority, issued := s.certificates.Lookup(hostname)
		if !issued {
			authority = ""
		}
		served <- string(authority)
	}()
	select {
	case authority := <-served:
		return authority
	case <-time.After(time.Second):
		s.t.Fatalf("looking up %s's Certificate waits on a Node that doesn't answer", hostname)
		return ""
	}
}

// wantLookedUpAtOnce checks that the first Node serves here.example.test
// and the Dashboard Domain over HTTPS, and answers at once.
func (s *seam) wantLookedUpAtOnce() {
	s.t.Helper()
	if got := s.lookUpAtOnce("here.example.test"); got != "letsencrypt" {
		s.t.Errorf("HTTPS serves here.example.test with %q, want letsencrypt", got)
	}
	served := make(chan bool, 1)
	go func() { served <- s.certificates.DashboardServed("dash.test") }()
	select {
	case ok := <-served:
		if !ok {
			s.t.Error("HTTPS doesn't serve the Dashboard Domain")
		}
	case <-time.After(time.Second):
		s.t.Fatal("looking up the Dashboard Domain's Certificate waits on a Node that doesn't answer")
	}
}

// wantNoLongerServed waits up to a second for the first Node to stop
// serving hostname over HTTPS.
func (s *seam) wantNoLongerServed(hostname string) {
	s.t.Helper()
	for deadline := time.Now().Add(time.Second); s.lookUpAtOnce(hostname) != ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("HTTPS still serves %s while its Node doesn't answer", hostname)
		}
	}
}

func (s *seam) checkExpiryInBackground() <-chan response {
	return inBackground(func() response {
		s.certificates.CheckExpiry(s.t.Context())
		return response{}
	})
}

func TestCertificateLookupsOnTheFirstNodeDontWaitOnAnAppNodeThatDoesntAnswer(t *testing.T) {
	in90Days := func(s *seam) time.Time { return s.clock.Now().Add(90 * 24 * time.Hour) }

	t.Run("adding a Domain", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		release := agent.certs.stick()
		got := inBackground(func() response { return s.addDomain(app, "www.shop.example.test") })
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()

		release()
		if r := waitFor(t, got); r.status != http.StatusCreated {
			t.Fatalf("add a Domain = %d %q, want 201", r.status, r.body)
		}
		agent.certs.issue(t, "www.shop.example.test", "letsencrypt", in90Days(s))
		s.waitForCertificate(app, "www.shop.example.test", "issued")
	})

	t.Run("changing a Domain", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		release := agent.certs.stick()
		got := inBackground(func() response { return s.setAuthority(app, "shop.example.test", "letsencrypt-staging") })
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()

		release()
		if r := waitFor(t, got); r.status != http.StatusOK {
			t.Fatalf("switch authority = %d %q, want 200", r.status, r.body)
		}
		agent.certs.issue(t, "shop.example.test", "letsencrypt-staging", in90Days(s))
		s.waitForCertificate(app, "shop.example.test", "issued")
	})

	t.Run("removing a Domain", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		release := agent.certs.stick()
		got := inBackground(func() response { return s.removeDomain(app, "shop.example.test") })
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()

		release()
		if r := waitFor(t, got); r.status != http.StatusOK {
			t.Fatalf("remove the Domain = %d %q, want 200", r.status, r.body)
		}
		if _, held, _ := agent.certs.Held(t.Context(), "shop.example.test", "letsencrypt"); held {
			t.Error("node-b still holds the removed Domain's Certificate")
		}
	})

	t.Run("its Node agent connecting", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		s.restart() // node-b's Node agent waits to reconnect
		release := agent.certs.stick()
		agent.reconnect()
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()

		release()
		s.waitForCertificate(app, "shop.example.test", "issued")
	})

	t.Run("the daily expiry check", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		release := agent.certs.stick()
		checked := s.checkExpiryInBackground()
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()

		release()
		waitFor(t, checked)
		s.waitForCertificate(app, "shop.example.test", "issued")
	})

	t.Run("finishing a move off it", func(t *testing.T) {
		s, app, agent := withAppNodeToStick(t)
		here := s.createProject("Here")
		if got := s.editApp(app, "shop", here, "shop"); got.status != http.StatusOK {
			t.Fatalf("PUT a move to the first Node = %d %q", got.status, got.body)
		}
		s.runQueued()
		release := agent.certs.stick()
		// Issued on the first Node, the move finishes: node-b is asked to
		// delete its Origin CA Certificate, if any.
		s.certs.issue(t, "shop.example.test", "letsencrypt", in90Days(s))
		agent.certs.waitAsked(t)

		s.wantLookedUpAtOnce()
		if got := s.lookUpAtOnce("shop.example.test"); got != "letsencrypt" {
			t.Errorf("HTTPS serves the moved shop.example.test with %q, want letsencrypt", got)
		}

		release()
	})
}

func TestRemovingTurningOffOrLeavingAnAuthorityStopsHTTPSBeforeItsNodeAnswers(t *testing.T) {
	// The daily check is asking the first Node about the Certificate when
	// the Admin changes the Domain.
	for _, c := range []struct {
		name   string
		change func(s *seam, app, hostname string) response
		want   int
	}{
		{"removing it", func(s *seam, app, hostname string) response { return s.removeDomain(app, hostname) }, http.StatusOK},
		{"turning it off", func(s *seam, app, hostname string) response { return s.setEnabled(app, hostname, false) }, http.StatusOK},
		{"leaving Cloudflare Origin CA", func(s *seam, app, hostname string) response {
			return s.setAuthority(app, hostname, "letsencrypt")
		}, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := withCloudflare(t)
			app := s.originDomain("shop.example.com")
			release := s.certs.stick()
			checked := s.checkExpiryInBackground()
			s.certs.waitAsked(t)

			got := inBackground(func() response { return c.change(s, app, "shop.example.com") })

			s.wantNoLongerServed("shop.example.com")
			release()
			waitFor(t, checked)
			if r := waitFor(t, got); r.status != c.want {
				t.Fatalf("%s = %d %q, want %d", c.name, r.status, r.body, c.want)
			}
		})
	}
}

func TestAHostnameRemovedWhileItsAppNodeIsStuckThenAddedToAnotherAppGetsItsNewCertificate(t *testing.T) {
	s, app, agent := withAppNodeToStick(t)
	other := s.createPrivateApp("other") // on node-b too
	release := agent.certs.stick()
	removed := inBackground(func() response { return s.removeDomain(app, "shop.example.test") })
	agent.certs.waitAsked(t)
	added := inBackground(func() response { return s.addDomain(other, "shop.example.test") })

	release()

	if r := waitFor(t, removed); r.status != http.StatusOK {
		t.Fatalf("remove shop.example.test = %d %q, want 200", r.status, r.body)
	}
	if r := waitFor(t, added); r.status != http.StatusCreated {
		t.Fatalf("add shop.example.test to another App = %d %q, want 201", r.status, r.body)
	}
	agent.certs.issue(t, "shop.example.test", "letsencrypt", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(other, "shop.example.test", "issued")
	if _, held, _ := agent.certs.Held(t.Context(), "shop.example.test", "letsencrypt"); !held {
		t.Error("node-b holds no Certificate for shop.example.test: the removal deleted the new one")
	}
}

func TestAnAnswerFromAnAppNodeAfterItsDomainChangedAgainIsIgnored(t *testing.T) {
	s, app, agent := withAppNodeToStick(t)
	// The Certificate on node-b's disk is near expiry, but the answer
	// saying so comes after the Domain switched authority.
	agent.certs.renew("shop.example.test", "letsencrypt", s.clock.Now().Add(3*24*time.Hour))
	release := agent.certs.stick()
	checked := s.checkExpiryInBackground()
	agent.certs.waitAsked(t)
	switched := inBackground(func() response { return s.setAuthority(app, "shop.example.test", "letsencrypt-staging") })
	s.waitForCertificate(app, "shop.example.test", "pending")

	release()

	waitFor(t, checked)
	if r := waitFor(t, switched); r.status != http.StatusOK {
		t.Fatalf("switch authority = %d %q, want 200", r.status, r.body)
	}
	agent.certs.issue(t, "shop.example.test", "letsencrypt-staging", s.clock.Now().Add(90*24*time.Hour))
	s.waitForCertificate(app, "shop.example.test", "issued")
	s.wantNoNotification("after an answer about the Certificate the Domain no longer has")
}
