package httpapi_test

import (
	"maps"
	"net/http"
	"testing"
	"time"
)

// A managed DNS record points at the Public IP of the App Node serving
// its Domain: a moving App's records stay at its old App Node until it is
// live on the new one, whatever the Admin does meanwhile and however
// often Pantalan restarts.

// dnsMidMove has an App shop, with shop.example.com's record managed,
// live on the first Node and moved to a Project on a new App Node node-b,
// whose Public IP is nodeBIP, where its Deployment is queued; it returns
// the App, node-b and its agent. With other, an App other is live on
// node-b first (otherLiveOn).
func (s *seam) dnsMidMove(other bool) (app, node string, agent *fakeNodeAgent) {
	s.t.Helper()
	app = s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	if _, status, failure := s.deployed(app); status != "live" {
		s.t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	node, _, agent = s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)
	s.backendOn(node)
	if other {
		s.otherLiveOn(node)
	}
	if got := s.editApp(app, "shop", s.createProjectOn("Elsewhere", node), "shop"); got.status != http.StatusOK {
		s.t.Fatalf("PUT a move to node-b = %d %q", got.status, got.body)
	}
	return app, node, agent
}

// otherLiveOn has an App other, with other.example.com's record managed,
// live on App Node node: once node's Node agent connects with a new
// Public IP, its record moving there shows the connection was handled.
func (s *seam) otherLiveOn(node string) {
	s.t.Helper()
	s.onNode(node)
	other := s.createPrivateApp("other")
	s.mustAddDomain(other, "other.example.com")
	if _, status, failure := s.deployed(other); status != "live" {
		s.t.Fatalf("other's Deployment = %s %q, want live", status, failure)
	}
}

// pointing is, by hostname, what the A records Pantalan marked point at.
func (s *seam) pointing() map[string]string {
	got := map[string]string{}
	for _, r := range s.cloudflare.recordsNow() {
		if r.Type == "A" && r.Managed {
			got[r.Name] = r.Content
		}
	}
	return got
}

// waitPointing waits until the A records Pantalan marked point as want
// says, by hostname.
func (s *seam) waitPointing(want map[string]string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !maps.Equal(s.pointing(), want); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("marked records point at %v, want %v", s.pointing(), want)
		}
	}
}

func TestAMovingAppsRecordsStayAtItsOldAppNodeUntilItIsLiveOnTheNewOne(t *testing.T) {
	const shop, blog = "shop.example.com", "blog.example.com"
	t.Run("as it is", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		s.waitPointing(map[string]string{shop: publicIP})
		if ip := field(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "public_ip"); ip != nodeBIP {
			t.Errorf("public_ip = %v, want node-b's, %s, as before", ip, nodeBIP)
		}
		s.runQueued()
		s.waitPointing(map[string]string{shop: nodeBIP})
	})
	t.Run("a restart, and the new App Node's Node agent connecting", func(t *testing.T) {
		s := withCloudflare(t)
		_, node, agent := s.dnsMidMove(true)
		s.restart()
		agent.publicIP.set("198.51.100.21")
		s.reconnected(node, agent)
		s.waitPointing(map[string]string{shop: publicIP, "other.example.com": "198.51.100.21"})
		s.runQueued()
		s.waitPointing(map[string]string{shop: "198.51.100.21", "other.example.com": "198.51.100.21"})
	})
	t.Run("a failed Deployment then a restart", func(t *testing.T) {
		s := withCloudflare(t)
		app, node, agent := s.dnsMidMove(true)
		s.builder.fail("the build broke")
		s.runQueued()
		s.restart()
		agent.publicIP.set("198.51.100.21")
		s.reconnected(node, agent)
		s.waitPointing(map[string]string{shop: publicIP, "other.example.com": "198.51.100.21"})
		s.builder.fail("")
		s.deploy(app, "")
		s.runQueued()
		s.waitPointing(map[string]string{shop: "198.51.100.21", "other.example.com": "198.51.100.21"})
	})
	t.Run("a Domain added, its conflicts judged at the old App Node", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		s.cloudflare.record(fakeRecord{Zone: "z1", ID: "mine", Type: "A", Name: blog, Content: publicIP})
		if got := s.addDomain(app, blog); got.status != http.StatusCreated {
			t.Fatalf("add %s, whose record points at the old App Node = %d %s, want 201", blog, got.status, got.body)
		}
		s.waitPointing(map[string]string{shop: publicIP, blog: publicIP})
		s.runQueued()
		s.waitPointing(map[string]string{shop: nodeBIP, blog: nodeBIP})
	})
	t.Run("conflicting records replaced", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		s.cloudflare.record(fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: blog, Content: "blogs.example.net"})
		if got := s.addDomainAnswering(app, blog, "true"); got.status != http.StatusCreated {
			t.Fatalf("add %s, replacing its records = %d %s, want 201", blog, got.status, got.body)
		}
		s.waitPointing(map[string]string{shop: publicIP, blog: publicIP})
		s.runQueued()
		s.waitPointing(map[string]string{shop: nodeBIP, blog: nodeBIP})
	})
	t.Run("the Cloudflare Connection set up", func(t *testing.T) {
		s := withCloudflare(t)
		s.dnsMidMove(false)
		if got := s.do(http.MethodDelete, "/api/v1/cloudflare-connection", "", withToken(adminToken)); got.status != http.StatusOK {
			t.Fatalf("remove the Connection: %d %s", got.status, got.body)
		}
		if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
			t.Fatalf("set up the Connection: %d %s", got.status, got.body)
		}
		s.waitPointing(map[string]string{shop: publicIP})
	})
	t.Run("the Cloudflare token replaced", func(t *testing.T) {
		s := withCloudflare(t)
		s.dnsMidMove(false)
		s.cloudflareToken("cf-token-2")
		if got := s.saveCloudflareToken("cf-token-2"); got.status != http.StatusOK {
			t.Fatalf("replace the token: %d %s", got.status, got.body)
		}
		s.waitPointing(map[string]string{shop: publicIP})
	})
	t.Run("a failed write retried", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		s.cloudflare.fail("503 Service Unavailable")
		s.mustAddDomain(app, blog)
		s.cloudflare.fail("")
		s.clock.waitForTimer(t)
		s.clock.advance(5 * time.Minute)
		s.waitPointing(map[string]string{shop: publicIP, blog: publicIP})
		s.runQueued()
		s.waitPointing(map[string]string{shop: nodeBIP, blog: nodeBIP})
	})
	t.Run("a Domain removed", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		if got := s.removeDomain(app, shop); got.status != http.StatusOK {
			t.Fatalf("remove the Domain = %d %q", got.status, got.body)
		}
		s.wantRecords()
	})
	t.Run("the App deleted", func(t *testing.T) {
		s := withCloudflare(t)
		app, _, _ := s.dnsMidMove(false)
		s.builder.fail("the build broke")
		s.runQueued()
		if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
			t.Fatalf("DELETE the App = %d %q, want 204", got.status, got.body)
		}
		s.wantRecords()
	})
}

func TestAnAppGoingLiveOnAnotherAppNodeDoesntHoldUpDomainChangesWhileCloudflareAnswers(t *testing.T) {
	s := withCloudflare(t)
	here := s.createPrivateApp("here")
	s.mustAddDomain(here, "here.example.com")
	s.dnsMidMove(false)
	release := s.cloudflare.stick("Records")
	defer release()
	live := s.runQueuedInBackground() // its record switches to node-b
	s.cloudflare.waitAsked(t)

	turnedOff := inBackground(func() response { return s.setEnabled(here, "here.example.com", false) })

	if r := waitFor(t, turnedOff); r.status != http.StatusOK {
		t.Fatalf("turn here.example.com off = %d %q, want 200", r.status, r.body)
	}
	release()
	<-live
	s.waitPointing(map[string]string{"shop.example.com": nodeBIP, "here.example.com": publicIP})
}

func TestAnAppMovedBetweenTwoAddedAppNodesKeepsItsRecordAtTheFirstUntilLiveOnTheOther(t *testing.T) {
	const shop, nodeCIP = "shop.example.com", "198.51.100.30"
	s := withCloudflare(t)
	nodeB, _, b := s.readyAppNode("node-b")
	b.publicIP.set(nodeBIP)
	s.onNode(nodeB)
	s.backendOn(nodeB)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, shop)
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	nodeC, _, c := s.readyAppNode("node-c")
	c.publicIP.set(nodeCIP)
	s.backendOn(nodeC)
	if got := s.editApp(app, "shop", s.createProjectOn("Elsewhere", nodeC), "shop"); got.status != http.StatusOK {
		t.Fatalf("PUT a move to node-c = %d %q", got.status, got.body)
	}

	s.restart()
	s.reconnected(nodeB, b)
	s.reconnected(nodeC, c)
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save the Connection again: %d %s", got.status, got.body)
	}

	s.waitPointing(map[string]string{shop: nodeBIP})
	s.runQueued()
	s.waitPointing(map[string]string{shop: nodeCIP})
}
