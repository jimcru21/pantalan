package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Added App Nodes: watched as the Build Node is, each with its own Public
// IP, which the Admin can correct.

// setPublicIP sets Node id's Public IP to ip; "" goes back to the one its
// Node agent reports.
func (s *seam) setPublicIP(id, ip string, opts ...option) response {
	s.t.Helper()
	if len(opts) == 0 {
		opts = []option{withToken(adminToken)}
	}
	body, _ := json.Marshal(map[string]string{"public_ip": ip})
	return s.do(http.MethodPut, "/api/v1/nodes/"+id+"/public-ip", string(body), opts...)
}

func TestTheAdminCanSetAnAppNodesPublicIPInPlaceOfTheOneItsNodeAgentReports(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addAppNode()
	agent := s.startNodeAgent(secret, "app-1")
	agent.publicIP.set("203.0.113.20")
	s.nodeInList(id, `{"id":"`+id+`","role":"app","public_ip":"203.0.113.20"}`)

	got := s.setPublicIP(id, " 198.51.100.4 ", withSession(s.signedIn()))

	if got.status != http.StatusOK || field(t, got, "public_ip") != "198.51.100.4" || field(t, got, "public_ip_override") != "198.51.100.4" {
		t.Fatalf("PUT the App Node's Public IP = %d %q, want 200 with the Node and its Public IP set", got.status, got.body)
	}
	s.nodeInList(id, `{"id":"`+id+`","public_ip":"198.51.100.4"}`)
	agent.cut()
	s.nodeInList(id, `{"id":"`+id+`","public_ip":"198.51.100.4","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	agent.reconnect()

	if got := s.setPublicIP(id, ""); got.status != http.StatusOK || field(t, got, "public_ip_override") != nil {
		t.Errorf("PUT an empty Public IP = %d %q, want 200 with no Public IP set", got.status, got.body)
	}
	s.nodeInList(id, `{"id":"`+id+`","public_ip":"203.0.113.20"}`)

	for name, ip := range map[string]string{"a hostname": "app-1.example.com", "an IPv6 address": "2001:db8::1"} {
		if got := s.setPublicIP(id, ip); got.status != http.StatusBadRequest || field(t, got, "field") != "public_ip" {
			t.Errorf("PUT %s as the Public IP = %d %q, want 400 about public_ip", name, got.status, got.body)
		}
	}
	build, _ := s.addBuildNode()
	for name, other := range map[string]string{"the Build Node": build, "the Node Pantalan is installed on": "node"} {
		if got := s.setPublicIP(other, "198.51.100.4"); got.status != http.StatusConflict {
			t.Errorf("PUT the Public IP of %s = %d %q, want 409", name, got.status, got.body)
		}
	}
	if got := s.setPublicIP("nope", "198.51.100.4"); got.status != http.StatusNotFound {
		t.Errorf("PUT the Public IP of no Node = %d %q, want 404", got.status, got.body)
	}
	if got := s.setPublicIP(id, "198.51.100.4", withHeader("X-None", "")); got.status != http.StatusUnauthorized {
		t.Errorf("PUT the Public IP with no credentials = %d, want 401", got.status)
	}
}

func TestAnAppNodesStatusUsageAndCantBeReachedNotificationsWorkAsTheBuildNodes(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addAppNode()
	agent := s.startNodeAgent(secret, "app-1")
	s.nodeInList(id, `{"id":"`+id+`","role":"app","hostname":"app-1","status":{"level":"ok","reasons":["Healthy"]}}`)
	s.clock.advance(55 * time.Second)

	s.sampledMinuteOn(agent.host, nodeSample(25, 6, 1, 50))
	recorded := false
	for _, b := range s.addedNodeUsage(id, "1h").Buckets {
		recorded = recorded || (b.CPU != nil && val(b.CPU) == 0.25)
	}
	if !recorded {
		t.Errorf("the App Node's Usage has no minute of CPU 0.25")
	}

	tick(s.nodeTicks)
	agent.cut()
	s.nodeInList(id, `{"id":"`+id+`","role":"app","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	n := s.onlyNotification("once the App Node can't be reached")
	if n.Subject.ID != id || !strings.HasPrefix(n.Message, "app-1 can't be reached") {
		t.Errorf("Notification = %+v, want that app-1 can't be reached", n)
	}
}
