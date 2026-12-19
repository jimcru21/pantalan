package httpapi_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// editRule asks for the rule with ID rule of Node id to become body's.
func (s *seam) editRule(id, rule, body string) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/nodes/"+id+"/firewall/rules/"+rule, body, withToken(adminToken))
}

// ruleID is the identifier of the rule ufw prints as text on Node id.
func (s *seam) ruleID(id, text string) string {
	s.t.Helper()
	for _, r := range s.firewallOf(id).Rules {
		if r.Text == text {
			return r.ID
		}
	}
	s.t.Fatalf("Node %s has no rule %q", id, text)
	return ""
}

// edit edits the rule old, as ufw prints it, with ufw's rules being rules.
func (s *seam) edit(id string, ufw *fakeUFW, rules []string, old, body string) response {
	s.t.Helper()
	ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
	return s.editRule(id, s.ruleID(id, old), body)
}

// watchChanges has ufw keep its rules as they are when each change begins.
func (u *fakeUFW) watchChanges() *[][]string {
	seen := &[][]string{}
	u.change(func(u *fakeUFW) {
		u.fail = func(string) error {
			*seen = append(*seen, u.printed())
			return nil
		}
	})
	return seen
}

func TestARuleIsEditedInItsPlaceOnAnyNode(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		const before, after = "ufw allow 25/tcp comment 'mail'", "ufw deny 22"
		for _, c := range []struct {
			name, old, body string
			want            []string
		}{
			{"the port", "ufw allow 9000/tcp comment 'mine'", `{"port": "9001", "protocol": "tcp", "note": "mine"}`, []string{"ufw allow 9001/tcp comment 'mine'"}},
			{"the protocol", "ufw allow 9000", `{"port": "9000", "protocol": "udp"}`, []string{"ufw allow 9000/udp"}},
			{"the source", "ufw allow 22/tcp comment 'pantalan-ssh'", `{"port": "22", "protocol": "tcp", "source": "203.0.113.7", "note": "office"}`, []string{"ufw allow from 203.0.113.7 to any port 22 proto tcp comment 'office'"}},
			{"one source to another", "ufw allow from 203.0.113.7 to any port 22 proto tcp", `{"port": "22", "protocol": "tcp", "source": "203.0.113.8/32"}`, []string{"ufw allow from 203.0.113.8 to any port 22 proto tcp"}},
			{"everything", "ufw allow from 10.0.0.0/8 to any port 6000:6010 proto udp comment 'range'", `{"port": " 7000 ", "protocol": "both", "source": "192.168.1.5/16", "note": " lan "}`, []string{"ufw allow from 192.168.0.0/16 to any port 7000 comment 'lan'"}},
			{"the note", "ufw allow 9000/tcp comment 'mine'", `{"port": "9000", "protocol": "tcp", "note": "ours"}`, []string{"ufw allow 9000/tcp comment 'ours'"}},
			{"the note away", "ufw allow 9000/tcp comment 'mine'", `{"port": "9000", "protocol": "tcp"}`, []string{"ufw allow 9000/tcp"}},
			{"nothing", "ufw allow 9000/tcp comment 'mine'", `{"port": "9000", "protocol": "tcp", "note": "mine"}`, []string{"ufw allow 9000/tcp comment 'mine'"}},
		} {
			oldText, _, _ := strings.Cut(strings.TrimPrefix(c.old, "ufw "), " comment '")
			if got := s.edit(id, ufw, []string{before, c.old, after}, oldText, c.body); got.status != http.StatusNoContent {
				t.Errorf("%s: edit %s to %s = %d %s, want 204", c.name, c.old, c.body, got.status, got.body)
			}
			if got, want := ufw.printed(), slices.Concat([]string{before}, c.want, []string{after}); !slices.Equal(got, want) {
				t.Errorf("%s: the rules are %q, want %q", c.name, got, want)
			}
		}

		// A range of both protocols is two of ufw's rules, and the one
		// edited may be either.
		for _, c := range []struct{ old, body string }{
			{"allow 9000/tcp", `{"port": "6000:6010", "protocol": "both", "note": "r"}`},
			{"allow 6000:6010/tcp", `{"port": "6000:6010", "protocol": "both", "note": "r"}`},
			{"allow 6000:6010/udp", `{"port": "6000:6010", "protocol": "both", "note": "r"}`},
		} {
			if got := s.edit(id, ufw, []string{"ufw " + c.old, after}, c.old, c.body); got.status != http.StatusNoContent {
				t.Errorf("edit %s to a range of both = %d %s, want 204", c.old, got.status, got.body)
			}
			got := ufw.printed()
			slices.Sort(got[:2])
			if !slices.Equal(got, []string{"ufw allow 6000:6010/tcp comment 'r'", "ufw allow 6000:6010/udp comment 'r'", after}) {
				t.Errorf("editing %s to a range of both left %q, want a rule for each protocol in its place", c.old, got)
			}
		}
	})
}

func TestAnEditOpensTheNewRuleBeforeTheOldOneGoes(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		seen := ufw.watchChanges()
		const old, limited = "ufw allow 22/tcp", "ufw allow from 203.0.113.7 to any port 22 proto tcp"
		got := s.edit(id, ufw, []string{old}, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "source": "203.0.113.7"}`)
		if got.status != http.StatusNoContent {
			t.Fatalf("limit SSH = %d %s, want 204", got.status, got.body)
		}
		if len(*seen) != 2 || !slices.Contains((*seen)[1], old) || !slices.Contains((*seen)[1], limited) {
			t.Errorf("ufw's rules as each change began were %q, want both there as the old one goes", *seen)
		}
		ufw.wantRules(t, limited)
	})
}

// ufw gives a rule it is given again the new note where it is, so the port
// is never without it.
func TestEditingOnlyTheNoteKeepsThePortOpenThroughout(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		seen := ufw.watchChanges()
		got := s.edit(id, ufw, []string{"ufw allow 22/tcp comment 'a'"}, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "note": "b"}`)
		if got.status != http.StatusNoContent || len(*seen) != 1 {
			t.Errorf("edit the note = %d %s in %d changes to ufw, want 204 in the one that gives it the note", got.status, got.body, len(*seen))
		}
		ufw.wantRules(t, "ufw allow 22/tcp comment 'b'")
	})
}

func TestAnEditWhoseOldRuleCantBeRemovedSaysBothStay(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		ufw.change(func(u *fakeUFW) {
			u.fail = func(rule string) error {
				if rule == "allow 22/tcp" {
					return errors.New("ufw delete allow 22/tcp: exit status 1: ERROR: problem running")
				}
				return nil
			}
		})
		got := s.edit(id, ufw, []string{"ufw allow 22/tcp"}, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "source": "203.0.113.7"}`)
		if got.status != http.StatusConflict || !strings.Contains(got.body, "both") || !strings.Contains(got.body, "problem running") {
			t.Errorf("an edit ufw can't finish = %d %s, want 409 saying both rules are there, and why", got.status, got.body)
		}
		ufw.wantRules(t, "ufw allow from 203.0.113.7 to any port 22 proto tcp", "ufw allow 22/tcp")
	})
}

func TestAnEditUfwCantAddLeavesTheRuleAlone(t *testing.T) {
	s := newSeam(t)
	for _, old := range []string{"allow 9000/tcp", "allow 6000:6010/tcp"} {
		s.ufw.change(func(u *fakeUFW) {
			u.fail = func(rule string) error {
				if rule == "allow 6000:6010/udp" {
					return errors.New("ufw: exit status 1: ERROR: problem running")
				}
				return nil
			}
		})
		rules := []string{"ufw " + old + " comment 'mine'"}
		if got := s.edit("node", s.ufw, rules, old, `{"port": "6000:6010", "protocol": "both"}`); got.status != http.StatusInternalServerError {
			t.Errorf("an edit ufw fails on = %d %s, want 500", got.status, got.body)
		}
		s.ufw.wantRules(t, rules...)
	}
}

func TestABadEditIsRefusedNamingItsField(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		rules := []string{"ufw allow 9000/tcp comment 'mine'"}
		ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
		rule := s.ruleID(id, "allow 9000/tcp")
		for _, c := range badPorts {
			got := s.editRule(id, rule, c.body)
			if got.status != http.StatusBadRequest || field(t, got, "field") != c.field {
				t.Errorf("edit to %s = %d %s, want 400 about %s", c.body, got.status, got.body, c.field)
			}
		}
		ufw.wantRules(t, rules...)
	})
}

func TestARequiredPortsRuleIsOnlyEditedToStayOpenToAnyone(t *testing.T) {
	s := newSeam(t)
	app, _, appAgent := s.readyAppNode("node-b")
	build, _, buildAgent := s.readyBuildNode("build-1")
	for _, c := range []struct {
		old, body string
		// refused are the Nodes it is a 409 on: the first Node, the added
		// App Node and the Build Node.
		refused [3]bool
	}{
		{"allow 443/tcp", `{"port": "444", "protocol": "tcp"}`, [3]bool{true, true, false}},
		{"allow 443/tcp", `{"port": "443", "protocol": "udp"}`, [3]bool{true, true, false}},
		{"allow 443/tcp", `{"port": "443", "protocol": "tcp", "source": "10.0.0.0/8"}`, [3]bool{true, true, false}},
		{"allow from 10.0.0.0/8 to any port 443 proto tcp", `{"port": "443", "protocol": "tcp", "source": "10.0.0.0/16"}`, [3]bool{true, true, false}},
		{"allow 8443/tcp", `{"port": "8443", "protocol": "tcp", "source": "10.0.0.0/8"}`, [3]bool{true, false, false}},
		{"allow 8400:8444/tcp", `{"port": "8400:8443", "protocol": "tcp"}`, [3]bool{true, false, false}},
		{"allow 443/tcp", `{"port": "443", "protocol": "both"}`, [3]bool{}},
		{"allow 443/tcp", `{"port": "443", "protocol": "tcp", "note": "web"}`, [3]bool{}},
		{"allow 443", `{"port": "440:450", "protocol": "both"}`, [3]bool{}},
	} {
		for i, n := range []struct {
			id  string
			ufw *fakeUFW
		}{{"node", s.ufw}, {app, appAgent.ufw}, {build, buildAgent.ufw}} {
			rules := []string{"ufw " + c.old}
			got := s.edit(n.id, n.ufw, rules, c.old, c.body)
			if !c.refused[i] {
				if got.status != http.StatusNoContent {
					t.Errorf("on %s, edit %s to %s = %d %s, want 204", n.id, c.old, c.body, got.status, got.body)
				}
				continue
			}
			if got.status != http.StatusConflict || !strings.Contains(got.body, "Required port") {
				t.Errorf("on %s, edit %s to %s = %d %s, want 409 saying it is a Required port's", n.id, c.old, c.body, got.status, got.body)
			}
			n.ufw.wantRules(t, rules...)
		}
	}
}

func TestOnlyASimpleRuleThatIsStillThereIsEdited(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		const body = `{"port": "9001", "protocol": "tcp"}`
		for _, unusual := range []string{"ufw deny 3306/tcp", "ufw limit 22/tcp", "ufw allow OpenSSH", "ufw allow in on eth0 to any port 7000 proto tcp", "ufw route allow in on eth0 out on docker0"} {
			rules := []string{unusual}
			if got := s.edit(id, ufw, rules, strings.TrimPrefix(unusual, "ufw "), body); got.status != http.StatusConflict || !strings.Contains(got.body, "can't be edited") {
				t.Errorf("edit %s = %d %s, want 409 saying it can't be edited", unusual, got.status, got.body)
			}
			ufw.wantRules(t, rules...)
		}

		ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 9000/tcp"} })
		gone := s.ruleID(id, "allow 9000/tcp")
		ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 9002/tcp"} }) // over SSH
		if got := s.editRule(id, gone, body); got.status != http.StatusNotFound || !strings.Contains(got.body, "no longer") {
			t.Errorf("edit a rule that is gone = %d %s, want 404 saying so", got.status, got.body)
		}
		ufw.wantRules(t, "ufw allow 9002/tcp")
	})
}

// ufw would put the new rule in the place of one about the same, or leave
// it out, and the edit would then take the old one away.
func TestAnEditToWhatAnotherRuleIsAboutIsRefused(t *testing.T) {
	s := newSeam(t)
	for _, c := range []struct{ other, body, why string }{
		{"ufw allow 9001/tcp comment 'other'", `{"port": "9001", "protocol": "tcp"}`, "already"},
		{"ufw limit 9001/tcp", `{"port": "9001", "protocol": "tcp"}`, "already"},
		{"ufw allow 6000:6010/udp", `{"port": "6000:6010", "protocol": "both"}`, "already"},
		{"ufw deny 9001/tcp", `{"port": "9001", "protocol": "tcp"}`, "deny 9001/tcp"},
	} {
		for _, rules := range [][]string{{"ufw allow 9000/tcp", c.other}, {c.other, "ufw allow 9000/tcp"}} {
			if got := s.edit("node", s.ufw, rules, "allow 9000/tcp", c.body); got.status != http.StatusConflict || !strings.Contains(got.body, c.why) {
				t.Errorf("edit to %s with %s there = %d %s, want 409 saying %q", c.body, c.other, got.status, got.body, c.why)
			}
			s.ufw.wantRules(t, rules...)
		}
	}
}

func TestEditingIntoARequiredPortRefusesAScopedDeny(t *testing.T) {
	s := newSeam(t)
	rules := []string{"ufw deny from 192.0.2.1 to any port 443 proto tcp", "ufw allow 9000/tcp"}
	got := s.edit("node", s.ufw, rules, "allow 9000/tcp", `{"port":"443","protocol":"tcp"}`)
	if got.status != http.StatusConflict || !strings.Contains(got.body, "remove that rule") {
		t.Errorf("edit into a Required port = %d %s, want 409 with repair guidance", got.status, got.body)
	}
	if got := s.ufw.printed(); !slices.Equal(got, rules) {
		t.Errorf("the refused edit left %q, want %q", got, rules)
	}
}

// ufw goes by the first rule about a port. An edited rule keeps its place,
// and where ufw can't put it there, or a rule before it denies what it is
// to open, the edit is refused rather than leave the port closed.
func TestAnEditNeverLeavesThePortClosedByAnotherRule(t *testing.T) {
	s := newSeam(t)
	const toOffice = `{"port": "22", "protocol": "tcp", "source": "203.0.113.7"}`
	const toIPv6 = `{"port": "22", "protocol": "tcp", "source": "2001:db8::7"}`
	for _, c := range []struct {
		name      string
		rules     []string
		old, body string
		// by is the rule that would keep it closed, "" for none.
		by string
	}{
		{"a deny after it", []string{"ufw allow 22/tcp", "ufw deny 22"}, "allow 22/tcp", toOffice, ""},
		{"a deny before it", []string{"ufw deny 22", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, "deny 22"},
		{"a reject before it of a network it is in", []string{"ufw reject from 203.0.113.0/24", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, "reject from 203.0.113.0/24"},
		{"a deny of one port of its range", []string{"ufw deny 22/tcp", "ufw allow 9000/tcp"}, "allow 9000/tcp", `{"port": "20:30", "protocol": "tcp"}`, "deny 22/tcp"},
		{"a deny on one interface", []string{"ufw deny in on eth0 to any port 22", "ufw allow 9000/tcp"}, "allow 9000/tcp", toOffice, "deny in on eth0 to any port 22"},
		{"a deny on one interface that old had before it too", []string{"ufw deny in on eth1 to any port 22", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, ""},
		{"a deny on one interface after it, then for IPv6", []string{"ufw allow 22/tcp", "ufw deny in on eth0 to any port 22"}, "allow 22/tcp", toIPv6, "deny in on eth0 to any port 22"},
		{"a deny of an app profile", []string{"ufw deny OpenSSH", "ufw allow 9000/tcp"}, "allow 9000/tcp", toOffice, "deny OpenSSH"},
		{"a deny of someone else", []string{"ufw deny from 198.51.100.4", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, ""},
		{"a deny of part of its source", []string{"ufw deny from 198.51.100.4", "ufw allow 9000/tcp"}, "allow 9000/tcp", `{"port": "9001", "protocol": "tcp"}`, ""},
		{"a deny of another port", []string{"ufw deny 3306/tcp", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, ""},
		{"a deny of the other protocol", []string{"ufw deny 22/udp", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, ""},
		{"a deny of what goes out", []string{"ufw deny out 22", "ufw allow 22/tcp"}, "allow 22/tcp", toOffice, ""},

		// ufw has the rules for IPv6 apart, and shows no order between
		// the two, so a rule that becomes one, or gains one, goes last.
		{"a deny after it, then for IPv6", []string{"ufw allow 22/tcp", "ufw deny 22"}, "allow 22/tcp", toIPv6, "deny 22"},
		{"no deny, then for IPv6", []string{"ufw allow 22/tcp", "ufw deny 25"}, "allow 22/tcp", toIPv6, ""},
		{"a deny after it, then for anyone", []string{"ufw allow from 203.0.113.7 to any port 22 proto tcp", "ufw deny 22"}, "allow from 203.0.113.7 to any port 22 proto tcp", `{"port": "22", "protocol": "tcp"}`, "deny 22"},
		{"a deny after it, the note alone", []string{"ufw deny 22", "ufw allow 22/tcp"}, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "note": "ssh"}`, ""},
	} {
		got := s.edit("node", s.ufw, c.rules, c.old, c.body)
		if c.by == "" {
			if got.status != http.StatusNoContent {
				t.Errorf("%s: the edit = %d %s, want 204", c.name, got.status, got.body)
			}
			continue
		}
		if got.status != http.StatusConflict || !strings.Contains(got.body, "\\\""+c.by+"\\\"") {
			t.Errorf("%s: the edit = %d %s, want 409 naming %s", c.name, got.status, got.body, c.by)
		}
		s.ufw.wantRules(t, c.rules...)
	}
}

func TestAnEditThatCantBeMadeSaysWhy(t *testing.T) {
	s := newSeam(t)
	build, _, agent := s.readyBuildNode("build-1")
	const body = `{"port": "9001", "protocol": "tcp"}`
	for _, ufw := range []*fakeUFW{s.ufw, agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.rules = []string{"ufw allow 9000/tcp"} })
	}
	rule := s.ruleID("node", "allow 9000/tcp")
	refused := func(what string, got response, status int, why string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.body, why) {
			t.Errorf("%s = %d %s, want %d saying %q", what, got.status, got.body, status, why)
		}
	}
	refused("edit a rule with no credential", s.do(http.MethodPut, "/api/v1/nodes/node/firewall/rules/"+rule, body), http.StatusUnauthorized, "")
	refused("edit a rule of no Node", s.editRule("nope", rule, body), http.StatusNotFound, "")
	for id, ufw := range map[string]*fakeUFW{"node": s.ufw, build: agent.ufw} {
		ufw.change(func(u *fakeUFW) { u.manager = "firewalld" })
		refused("edit a rule with firewalld", s.editRule(id, rule, body), http.StatusConflict, "firewalld manages this Node's firewall")
		ufw.wantRules(t, "ufw allow 9000/tcp")
	}
	agent.cut()
	refused("edit a rule on a Node that isn't connected", s.editRule(build, rule, body), http.StatusServiceUnavailable, "its Node agent isn't connected")
	s = newSeam(t, withoutFirewallHelper())
	refused("edit a rule without the root helper", s.editRule("node", rule, body), http.StatusConflict, "isn't available here")
}
