package httpapi_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// openPort asks for a port to be opened on Node id, with body.
func (s *seam) openPort(id, body string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/nodes/"+id+"/firewall/rules", body, withToken(adminToken))
}

// closeRule asks for the rule with ID rule of Node id to be closed.
func (s *seam) closeRule(id, rule string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/nodes/"+id+"/firewall/rules/"+rule, "", withToken(adminToken))
}

// everyNode runs test on the first Node, an added App Node and the Build
// Node, each with its ufw.
func everyNode(t *testing.T, test func(t *testing.T, s *seam, id string, ufw *fakeUFW)) {
	t.Run("the first Node", func(t *testing.T) {
		s := newSeam(t)
		test(t, s, "node", s.ufw)
	})
	t.Run("an added App Node", func(t *testing.T) {
		s := newSeam(t)
		id, _, agent := s.readyAppNode("node-b")
		test(t, s, id, agent.ufw)
	})
	t.Run("the Build Node", func(t *testing.T) {
		s := newSeam(t)
		id, _, agent := s.readyBuildNode("build-1")
		test(t, s, id, agent.ufw)
	})
}

// Each rule is the one ufw 0.36.2 prints once it is asked for that port.
func TestAPortIsOpenedOnAnyNode(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		for _, c := range []struct {
			body string
			want []string
		}{
			{`{"port": "9000", "protocol": "tcp"}`, []string{"ufw allow 9000/tcp"}},
			{`{"port": "9000", "protocol": "udp", "note": " café "}`, []string{"ufw allow 9000/udp comment 'café'"}},
			{`{"port": "9000", "protocol": "both", "source": "", "note": ""}`, []string{"ufw allow 9000"}},
			{`{"port": "6000:6010", "protocol": "tcp"}`, []string{"ufw allow 6000:6010/tcp"}},
			// ufw takes no range without a protocol, so it is two rules.
			{`{"port": "6000:6010", "protocol": "both", "note": "range"}`, []string{"ufw allow 6000:6010/tcp comment 'range'", "ufw allow 6000:6010/udp comment 'range'"}},
			{`{"port": "9000", "protocol": "tcp", "source": "203.0.113.7/32", "note": "office"}`, []string{"ufw allow from 203.0.113.7 to any port 9000 proto tcp comment 'office'"}},
			{`{"port": "9000", "protocol": "both", "source": "10.1.2.3/8"}`, []string{"ufw allow from 10.0.0.0/8 to any port 9000"}},
			{`{"port": "6000:6010", "protocol": "udp", "source": " 2001:DB8::/32 "}`, []string{"ufw allow from 2001:db8::/32 to any port 6000:6010 proto udp"}},
		} {
			ufw.change(func(u *fakeUFW) { u.rules = nil })
			if got := s.openPort(id, c.body); got.status != http.StatusNoContent {
				t.Errorf("open %s = %d %s, want 204", c.body, got.status, got.body)
			}
			if got := ufw.printed(); !slices.Equal(got, c.want) {
				t.Errorf("open %s left the rules %q, want %q", c.body, got, c.want)
			}
		}
	})
}

// badPorts are bodies no port is opened with, and the field each is wrong in.
var badPorts = []struct{ body, field string }{
	{`{"protocol": "tcp"}`, "port"},
	{`{"port": "0", "protocol": "tcp"}`, "port"},
	{`{"port": "65536", "protocol": "tcp"}`, "port"},
	{`{"port": "ssh", "protocol": "tcp"}`, "port"},
	{`{"port": "80,443", "protocol": "tcp"}`, "port"},
	{`{"port": "80/tcp", "protocol": "tcp"}`, "port"},
	{`{"port": "9000; reboot", "protocol": "tcp"}`, "port"},
	{`{"port": "6010:6000", "protocol": "tcp"}`, "port"},
	{`{"port": "6000:6000", "protocol": "tcp"}`, "port"},
	{`{"port": "6000:70000", "protocol": "tcp"}`, "port"},
	{`{"port": 9000, "protocol": "tcp"}`, "port"},
	{`{"port": "9000"}`, "protocol"},
	{`{"port": "9000", "protocol": "esp"}`, "protocol"},
	{`{"port": "9000", "protocol": "tcp", "source": "office"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "source": "10.0.0.0/33"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "source": "0.0.0.0/0"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "source": "::/0"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "source": "fe80::1%eth0"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "source": "any port 22"}`, "source"},
	{`{"port": "9000", "protocol": "tcp", "note": "pantalan"}`, "note"},
	{`{"port": "9000", "protocol": "tcp", "note": " pantalan-ssh "}`, "note"},
	{`{"port": "9000", "protocol": "tcp", "note": "the office's"}`, "note"},
	{`{"port": "9000", "protocol": "tcp", "note": "two\nlines"}`, "note"},
	{`{"port": "9000", "protocol": "tcp", "note": "` + strings.Repeat("é", 201) + `"}`, "note"},
}

func TestABadPortIsRefusedNamingItsField(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		for _, c := range badPorts {
			got := s.openPort(id, c.body)
			if got.status != http.StatusBadRequest || field(t, got, "field") != c.field {
				t.Errorf("open %s = %d %s, want 400 about %s", c.body, got.status, got.body, c.field)
			}
		}
		if got := ufw.printed(); len(got) != 0 {
			t.Errorf("the refused ports left the rules %q, want none", got)
		}
	})
}

// Any rule that isn't a Required port's can be closed, whoever made it,
// and only that one goes.
func TestARuleIsClosedOnAnyNode(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		rules := []string{
			"ufw allow 22/tcp comment 'pantalan-ssh'",
			"ufw allow 9000/tcp comment 'mine'",
			"ufw allow 9000/udp",
			"ufw allow 6000:6010/tcp",
			"ufw allow from 10.0.0.0/8 to any port 9002 proto tcp",
			"ufw allow 443/udp",
			"ufw deny 3306/tcp",
			"ufw allow OpenSSH",
			"ufw allow in on eth0 to any port 7000 proto tcp comment 'lan'",
			"ufw route allow in on eth0 out on docker0",
		}
		ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
		for _, r := range s.firewallOf(id).Rules {
			if got := s.closeRule(id, r.ID); got.status != http.StatusNoContent {
				t.Errorf("close %s = %d %s, want 204", r.Text, got.status, got.body)
			}
			rules = rules[1:]
			if got := ufw.printed(); !slices.Equal(got, rules) {
				t.Fatalf("closing %s left the rules %q, want %q", r.Text, got, rules)
			}
		}
	})
}

func TestClosingARuleThatIsGoneIsA404AndChangesNothing(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 9000/tcp", "ufw allow 9001/tcp"} })
		gone := s.firewallOf(id).Rules[0].ID
		ufw.change(func(u *fakeUFW) { u.rules = u.rules[1:] }) // over SSH
		for _, rule := range []string{gone, "1", "nope"} {
			if got := s.closeRule(id, rule); got.status != http.StatusNotFound || !strings.Contains(got.body, "no longer") {
				t.Errorf("close the rule %s = %d %s, want 404 saying it is gone", rule, got.status, got.body)
			}
		}
		if got := ufw.printed(); !slices.Equal(got, []string{"ufw allow 9001/tcp"}) {
			t.Errorf("the rules are %q, want allow 9001/tcp left alone", got)
		}
	})
}

func TestARequiredPortsRuleCantBeClosed(t *testing.T) {
	s := newSeam(t)
	app, _, appAgent := s.readyAppNode("node-b")
	build, _, buildAgent := s.readyBuildNode("build-1")
	for _, n := range []struct {
		name, id string
		ufw      *fakeUFW
		// closed are the rules, by index, that can be closed there.
		closed []int
	}{
		{"the first Node", "node", s.ufw, []int{5}},
		{"an added App Node", app, appAgent.ufw, []int{2, 3, 5}},
		{"the Build Node", build, buildAgent.ufw, []int{0, 1, 2, 3, 4, 5, 6, 7, 8}},
	} {
		rules := []string{
			"ufw allow 80/tcp comment 'pantalan'",
			"ufw allow 443 comment 'mine'",
			"ufw allow 8443/tcp",
			"ufw allow 8400:8444/tcp",
			"ufw limit 80/tcp",
			"ufw deny 80/udp",
			"ufw allow from 10.0.0.0/8 to any port 443 proto tcp",
			"ufw allow in on eth0 to any port 443 proto tcp",
			"ufw allow to 192.0.2.1 port 80 proto tcp",
		}
		n.ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
		var closed []int
		for i, r := range s.firewallOf(n.id).Rules {
			switch got := s.closeRule(n.id, r.ID); got.status {
			case http.StatusNoContent:
				closed = append(closed, i)
			case http.StatusConflict:
				if !strings.Contains(got.body, "Required port") {
					t.Errorf("%s: closing %s = %s, want it to say it is a Required port's", n.name, r.Text, got.body)
				}
			default:
				t.Errorf("%s: closing %s = %d %s, want 204 or 409", n.name, r.Text, got.status, got.body)
			}
		}
		if !slices.Equal(closed, n.closed) {
			t.Errorf("%s: the rules %v were closed, want %v", n.name, closed, n.closed)
		}
		if got := len(n.ufw.printed()); got != len(rules)-len(n.closed) {
			t.Errorf("%s: %d rules are left, want %d", n.name, got, len(rules)-len(n.closed))
		}
	}
}

// A Required port that isn't open can be opened again. Its rule is then
// Pantalan's, which the installer keeps matched to the settings.
func TestARequiredPortThatIsntOpenIsOpenedAsPantalansOwn(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.readyAppNode("node-b")
	for id, ufw := range map[string]*fakeUFW{"node": s.ufw, app: agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 80/tcp comment 'pantalan'"} })
		if got := s.openPort(id, `{"port": "443", "protocol": "tcp"}`); got.status != http.StatusNoContent {
			t.Fatalf("open 443 on %s = %d %s, want 204", id, got.status, got.body)
		}
		if got := ufw.printed(); !slices.Equal(got, []string{"ufw allow 80/tcp comment 'pantalan'", "ufw allow 443/tcp comment 'pantalan'"}) {
			t.Errorf("the rules on %s are %q, want an added Pantalan rule for 443", id, got)
		}
		if open := s.firewallOf(id).openPorts(); !slices.Equal(open, []int{80, 443}) {
			t.Errorf("the open Required ports of %s are %v, want 80 and 443", id, open)
		}
	}

	// One with a source, or a note, is the Admin's.
	s.ufw.change(func(u *fakeUFW) { u.rules = nil })
	s.openPort("node", `{"port": "443", "protocol": "tcp", "source": "10.0.0.0/8"}`)
	s.openPort("node", `{"port": "443", "protocol": "tcp", "note": "web"}`)
	if got := s.ufw.printed(); !slices.Equal(got, []string{"ufw allow from 10.0.0.0/8 to any port 443 proto tcp", "ufw allow 443/tcp comment 'web'"}) {
		t.Errorf("the rules are %q, want the Admin's, without Pantalan's note", got)
	}
}

// Before ufw's default is changed to block what no rule is about, each
// Required port that only the default lets in needs a rule of its own.
func TestARequiredPortOnlyUfwsDefaultOpensCanBeGivenItsRule(t *testing.T) {
	s := newSeam(t)
	app, _, agent := s.readyAppNode("node-b")
	for id, ufw := range map[string]*fakeUFW{"node": s.ufw, app: agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.policy, u.rules = "ACCEPT", []string{"ufw allow 80/tcp comment 'pantalan'"} })
		for _, p := range s.firewallOf(id).RequiredPorts {
			if !p.Open || p.ByRule != (p.Port == 80) {
				t.Errorf("on %s the Required port %d is open %v, by a rule %v; want it open, and only 80 by a rule", id, p.Port, p.Open, p.ByRule)
			}
			if p.ByRule {
				continue
			}
			if got := s.openPort(id, fmt.Sprintf(`{"port": "%d", "protocol": "tcp"}`, p.Port)); got.status != http.StatusNoContent {
				t.Errorf("open the Required port %d on %s = %d %s, want 204", p.Port, id, got.status, got.body)
			}
		}
		ufw.change(func(u *fakeUFW) { u.policy = "DROP" }) // sudo ufw default deny incoming
		for _, p := range s.firewallOf(id).RequiredPorts {
			if !p.Open || !p.ByRule {
				t.Errorf("on %s, with the default changed, the Required port %d is open %v, by a rule %v; want both", id, p.Port, p.Open, p.ByRule)
			}
		}
	}
}

// ufw goes by the first rule about a port, so a rule after a deny would
// leave the Required port closed.
func TestOpeningARequiredPortRefusesToOverrideAnExistingDeny(t *testing.T) {
	s := newSeam(t)
	for _, deny := range []string{"deny 443", "deny 443/tcp", "deny 'WWW Full'",
		"deny in on eth0 to any port 443 proto tcp", "deny to 192.0.2.1 port 443 proto tcp",
		"deny from 198.51.100.4 to any port 443 proto tcp"} {
		rules := []string{"ufw " + deny}
		s.ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
		got := s.openPort("node", `{"port": "443", "protocol": "tcp"}`)
		if got.status != http.StatusConflict || !strings.Contains(got.body, "remove that rule") {
			t.Errorf("open 443 behind %s = %d %s, want 409 with repair guidance", deny, got.status, got.body)
		}
		if got := s.ufw.printed(); !slices.Equal(got, rules) {
			t.Fatalf("opening 443 changed the rules from %q to %q", rules, got)
		}
		if got := s.closeRule("node", s.firewallOf("node").Rules[0].ID); got.status != http.StatusNoContent {
			t.Fatalf("admin removal of %s = %d %s, want 204", deny, got.status, got.body)
		}
		if got := s.openPort("node", `{"port": "443", "protocol": "tcp"}`); got.status != http.StatusNoContent {
			t.Fatalf("open 443 after removing %s = %d %s, want 204", deny, got.status, got.body)
		}
	}
}

// ufw would give a rule it has already the new note, or allow what it
// limits, so Pantalan refuses it instead.
func TestAPortThatIsOpenThatWayAlreadyIsRefused(t *testing.T) {
	s := newSeam(t)
	rules := []string{"ufw allow 443/tcp comment 'pantalan'", "ufw limit 22/tcp", "ufw allow 6000:6010/tcp comment 'mine'"}
	s.ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
	for _, body := range []string{`{"port": "443", "protocol": "tcp", "note": "web"}`, `{"port": "22", "protocol": "tcp"}`, `{"port": "6000:6010", "protocol": "tcp"}`} {
		if got := s.openPort("node", body); got.status != http.StatusConflict || field(t, got, "field") != "port" {
			t.Errorf("open %s = %d %s, want 409 about port", body, got.status, got.body)
		}
	}
	// A range of both protocols gets the half it lacks.
	if got := s.openPort("node", `{"port": "6000:6010", "protocol": "both"}`); got.status != http.StatusNoContent {
		t.Errorf("open the range for both protocols = %d %s, want 204", got.status, got.body)
	}
	if got, want := s.ufw.printed(), append(rules, "ufw allow 6000:6010/udp"); !slices.Equal(got, want) {
		t.Errorf("the rules are %q, want %q", got, want)
	}
}

func TestARangeUfwTakesHalfOfIsTakenBack(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) {
		u.fail = func(rule string) error {
			if strings.HasSuffix(rule, "/udp") {
				return errors.New("ufw allow 6000:6010/udp: exit status 1: ERROR: problem running")
			}
			return nil
		}
	})
	if got := s.openPort("node", `{"port": "6000:6010", "protocol": "both"}`); got.status != http.StatusInternalServerError {
		t.Errorf("open a range ufw fails on = %d %s, want 500", got.status, got.body)
	}
	if got := s.ufw.printed(); len(got) != 0 {
		t.Errorf("the rules are %q, want none", got)
	}
}

func TestAFirewallThatCantBeChangedSaysWhy(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 9000/tcp"} })
	rule := s.firewallOf("node").Rules[0].ID
	build, _, agent := s.readyBuildNode("build-1")
	const aPort = `{"port": "9001", "protocol": "tcp"}`
	refused := func(what string, got response, status int, why string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.body, why) {
			t.Errorf("%s = %d %s, want %d saying %q", what, got.status, got.body, status, why)
		}
	}

	if got := s.do(http.MethodPost, "/api/v1/nodes/node/firewall/rules", aPort); got.status != http.StatusUnauthorized {
		t.Errorf("open a port with no credential = %d, want 401", got.status)
	}
	if got := s.do(http.MethodDelete, "/api/v1/nodes/node/firewall/rules/"+rule, ""); got.status != http.StatusUnauthorized {
		t.Errorf("close a rule with no credential = %d, want 401", got.status)
	}
	refused("open a port of no Node", s.openPort("nope", aPort), http.StatusNotFound, "")

	for _, ufw := range []*fakeUFW{s.ufw, agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.manager = "firewalld" })
	}
	for _, id := range []string{"node", build} {
		refused("open a port with firewalld", s.openPort(id, aPort), http.StatusConflict, "firewalld manages this Node's firewall")
		refused("close a rule with firewalld", s.closeRule(id, rule), http.StatusConflict, "firewalld manages this Node's firewall")
	}
	for _, ufw := range []*fakeUFW{s.ufw, agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.manager, u.installed, u.on = "", false, false })
	}
	for _, id := range []string{"node", build} {
		refused("open a port without ufw", s.openPort(id, aPort), http.StatusConflict, "ufw isn't installed")
	}
	if got := append(s.ufw.printed(), agent.ufw.printed()...); !slices.Equal(got, []string{"ufw allow 9000/tcp"}) {
		t.Errorf("the rules are %q, want them left alone", got)
	}

	agent.cut()
	refused("open a port on a Node that isn't connected", s.openPort(build, aPort), http.StatusServiceUnavailable, "its Node agent isn't connected")
	refused("close a rule on a Node that isn't connected", s.closeRule(build, rule), http.StatusServiceUnavailable, "its Node agent isn't connected")

	s = newSeam(t, withoutFirewallHelper())
	refused("open a port without the root helper", s.openPort("node", aPort), http.StatusConflict, "isn't available here")
	refused("close a rule without the root helper", s.closeRule("node", rule), http.StatusConflict, "isn't available here")
}

// The root helper is a process for each request, so this holds between
// Firewalls that share nothing but their Node.
func TestChangesToOneNodesFirewallRunOneAtATime(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		var changing, most atomic.Int32
		ufw.change(func(u *fakeUFW) {
			u.rules = []string{"ufw allow 9000/tcp"}
			u.hold = func() {
				most.Store(max(most.Load(), changing.Add(1)))
				time.Sleep(20 * time.Millisecond)
				changing.Add(-1)
			}
		})
		rule := s.firewallOf(id).Rules[0].ID
		closed, opened := make([]int, 4), make([]int, 4)
		var wg sync.WaitGroup
		for i := range 4 {
			wg.Go(func() { closed[i] = s.closeRule(id, rule).status })
			wg.Go(func() { opened[i] = s.openPort(id, `{"port": "9001", "protocol": "tcp"}`).status })
		}
		wg.Wait()
		slices.Sort(closed)
		slices.Sort(opened)
		if !slices.Equal(closed, []int{204, 404, 404, 404}) {
			t.Errorf("closing one rule four times at once = %v, want it closed once and gone for the rest", closed)
		}
		if !slices.Equal(opened, []int{204, 409, 409, 409}) {
			t.Errorf("opening one port four times at once = %v, want it opened once and open for the rest", opened)
		}
		if n := most.Load(); n != 1 {
			t.Errorf("%d changes ran at once, want one at a time", n)
		}
	})
}

// A range of both protocols is two changes to ufw: each test has the first
// under way when something drops.
const aRangeOfBoth = `{"port": "6000:6010", "protocol": "both"}`

var theRangeOfBoth = []string{"ufw allow 6000:6010/tcp", "ufw allow 6000:6010/udp"}

func TestAChangeGoesOnWhenItsRequestDrops(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		began, release := ufw.holdChanges(t)
		path := "/api/v1/nodes/" + id + "/firewall/rules"
		dropped := make(chan struct{})
		handler := *s.handler.Load()
		var observe http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == path {
				context.AfterFunc(r.Context(), func() { close(dropped) })
			}
			handler.ServeHTTP(w, r)
		})
		s.handler.Store(&observe)

		conn := make(chan net.Conn, 1)
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) { conn <- info.Conn.(*tls.Conn).NetConn() },
		})
		done := make(chan error, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.srv.URL+path, strings.NewReader(aRangeOfBoth))
			withToken(adminToken)(req)
			res, err := s.client.Do(req)
			if err == nil {
				res.Body.Close()
			}
			done <- err
		}()
		select {
		case <-began:
		case err := <-done:
			t.Fatalf("request returned before the firewall change began: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("firewall change did not begin")
		}
		// TLS Close sends close_notify first, giving the server a chance to reply before the socket closes.
		if err := (<-conn).Close(); err != nil {
			t.Fatalf("drop the request: %v", err)
		}
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Fatalf("the dropped request returned %v, want a closed connection error", err)
		}
		select {
		case <-dropped:
		case <-time.After(5 * time.Second):
			t.Fatal("server did not observe the dropped request")
		}
		release()
		ufw.wantRules(t, theRangeOfBoth...)
	})
}

func TestAChangeGoesOnWhenTheNodeAgentsLinkDrops(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyAppNode("node-b")
	began, release := agent.ufw.holdChanges(t)
	answer := make(chan response)
	go func() { answer <- s.openPort(id, aRangeOfBoth) }()
	<-began
	agent.cut()
	if got := <-answer; got.status != http.StatusServiceUnavailable {
		t.Errorf("the change whose link dropped = %d %s, want 503", got.status, got.body)
	}
	agent.reconnect()
	release()
	agent.ufw.wantRules(t, theRangeOfBoth...)
}

func TestARemovedNodesNodeAgentGoesOnceItsFirewallsChangeHasEnded(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	began, release := agent.ufw.holdChanges(t)
	answered := make(chan response, 1)
	go func() { answered <- s.openPort(id, aRangeOfBoth) }()
	<-began
	if got := s.do(http.MethodDelete, "/api/v1/nodes/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("remove the Node = %d %s, want 204", got.status, got.body)
	}
	select {
	case <-agent.removed:
		t.Error("the Node agent took itself off while it was changing the Firewall")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	<-answered
	agent.wantRemoved()
	agent.ufw.wantRules(t, theRangeOfBoth...)
}

func TestANodeAgentRestartsIntoItsNewBinaryOnceItsFirewallsChangeHasEnded(t *testing.T) {
	s := newSeam(t)
	s.ownBinary.mu.Lock() // holds the replacement until the change has begun
	send := sync.OnceFunc(s.ownBinary.mu.Unlock)
	t.Cleanup(send)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1", running("v1.1.0"))
	began, release := agent.ufw.holdChanges(t)
	agent.waitConnectedAs("v1.1.0")
	answered := make(chan response, 1)
	go func() { answered <- s.openPort(id, aRangeOfBoth) }()
	<-began
	send()
	agent.waitBinary(fakeBinary)
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(agent.log.String(), "restarting into") {
		t.Error("the Node agent restarted while it was changing the Firewall")
	}
	release()
	<-answered
	agent.waitConnectedAs(pantalanVersion)
	agent.ufw.wantRules(t, theRangeOfBoth...)
}
