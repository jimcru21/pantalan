package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/firewall"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// fakeUFW is a Node's ufw: whether it is installed and on, and its rules
// as `ufw show added` prints them.
type fakeUFW struct {
	mu sync.Mutex
	// manager is what manages the Node's firewall instead of ufw.
	manager       string
	installed, on bool
	// policy is its default for what comes in, as /etc/default/ufw has it.
	policy string
	rules  []string
	// conf is what else /etc/default/ufw sets, by name.
	conf map[string]string
	// globalIPv6 is whether the Node has a global IPv6 address, and
	// dockerNftables whether its Docker is set up for nftables.
	globalIPv6, dockerNftables bool
	// onWith are the rules it had as it was last turned on.
	onWith []string
	// envFile is the first Node's pantalan.env, "" on an added one.
	envFile string
	// profiles are the ports of ufw's app profiles, by name.
	profiles     map[string][]string
	profileError map[string]error
	sshPorts     []int
	// hold, when set, is called as each change starts, and holds it until
	// it returns.
	hold func()
	// fail is why a change fails, nil when it doesn't: to the rule it is
	// given, or "install", "enable" or "disable".
	fail func(rule string) error
}

func newFakeUFW() *fakeUFW {
	return &fakeUFW{installed: true, on: true, policy: "DROP", sshPorts: []int{22},
		profiles: map[string][]string{"OpenSSH": {"22/tcp"}, "WWW Full": {"80,443/tcp"}}}
}

func (u *fakeUFW) change(f func(*fakeUFW)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(u)
}

func (u *fakeUFW) Manager(context.Context) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.manager, nil
}

func (u *fakeUFW) Status(context.Context) (installed, on bool, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.installed, u.on, nil
}

func (u *fakeUFW) Default(_ context.Context, name string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if name == "DEFAULT_INPUT_POLICY" {
		return u.policy, nil
	}
	return u.conf[name], nil
}

func (u *fakeUFW) GlobalIPv6() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.globalIPv6
}

func (u *fakeUFW) DockerNftables() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.dockerNftables
}

func (u *fakeUFW) Install(ctx context.Context) error {
	return u.startThen(ctx, "install", func() { u.installed = true })
}

func (u *fakeUFW) Enable(ctx context.Context) error {
	return u.startThen(ctx, "enable", func() { u.on, u.onWith = true, slices.Clone(u.rules) })
}

func (u *fakeUFW) Disable(ctx context.Context) error {
	return u.startThen(ctx, "disable", func() { u.on = false })
}

func (u *fakeUFW) startThen(ctx context.Context, what string, do func()) error {
	if err := u.start(ctx, what); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	do()
	return nil
}

func (u *fakeUFW) Rules(context.Context) ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.rules), nil
}

func (u *fakeUFW) ProfilePorts(_ context.Context, name string) ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.profiles[name], u.profileError[name]
}

func (u *fakeUFW) SSHPorts(context.Context) []int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.sshPorts
}

// Add adds a rule as ufw does: one that differs only in its action or note
// takes the place of the one there.
func (u *fakeUFW) Add(ctx context.Context, rule, note string) error {
	if err := u.start(ctx, rule); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	printed := "ufw " + rule
	if note != "" {
		printed += " comment '" + note + "'"
	}
	if i := slices.IndexFunc(u.rules, func(r string) bool { return whatItIsAbout(r) == whatItIsAbout(printed) }); i >= 0 {
		u.rules[i] = printed
	} else {
		u.rules = append(u.rules, printed)
	}
	return nil
}

// Insert adds a rule as ufw insert does: before the one place counts to, or
// after the rest for 0. ufw leaves it out, without failing, when one that
// differs only in its action or note is there.
func (u *fakeUFW) Insert(ctx context.Context, place int, rule, note string) error {
	if place == 0 {
		return u.Add(ctx, rule, note)
	}
	if err := u.start(ctx, rule); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if place > len(u.rules) {
		return fmt.Errorf("ufw insert %d %s: exit status 1: ERROR: Invalid position '%d'", place, rule, place)
	}
	printed := "ufw " + rule
	if note != "" {
		printed += " comment '" + note + "'"
	}
	if !slices.ContainsFunc(u.rules, func(r string) bool { return whatItIsAbout(r) == whatItIsAbout(printed) }) {
		u.rules = slices.Insert(u.rules, place-1, printed)
	}
	return nil
}

// Delete deletes a rule as ufw does, which says nothing of one that isn't there.
func (u *fakeUFW) Delete(ctx context.Context, rule string) error {
	if err := u.start(ctx, rule); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rules = slices.DeleteFunc(u.rules, func(r string) bool {
		text, _, _ := strings.Cut(r, " comment '")
		return text == "ufw "+rule
	})
	return nil
}

// start is a change's: it fails once ctx has ended, as ufw is then killed.
func (u *fakeUFW) start(ctx context.Context, rule string) error {
	u.mu.Lock()
	hold, fail := u.hold, u.fail
	u.mu.Unlock()
	if hold != nil {
		hold()
	}
	if fail != nil {
		return fail(rule)
	}
	return ctx.Err()
}

// holdChanges holds each change until release is called, which lets this
// and every later one go on; began is sent to as one starts.
func (u *fakeUFW) holdChanges(t *testing.T) (began <-chan struct{}, release func()) {
	started, gate := make(chan struct{}, 16), make(chan struct{})
	u.change(func(u *fakeUFW) {
		u.hold = func() {
			started <- struct{}{}
			<-gate
		}
	})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return started, release
}

// wantRules waits until ufw's rules are want.
func (u *fakeUFW) wantRules(t *testing.T, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(u.printed(), want); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the rules are %q, want %q", u.printed(), want)
		}
	}
}

// whatItIsAbout is a printed rule without its action and note.
func whatItIsAbout(printed string) string {
	text, _, _ := strings.Cut(printed, " comment '")
	_, about, _ := strings.Cut(strings.TrimPrefix(text, "ufw "), " ")
	return about
}

// printed are the rules as ufw shows them.
func (u *fakeUFW) printed() []string {
	rules, _ := u.Rules(context.Background())
	return rules
}

// withoutFirewallHelper runs Pantalan where the installer set no root
// helper up, as in the dev stack.
func withoutFirewallHelper() seamOption {
	return func(c *seamConfig) { c.noFirewallHelper = true }
}

// firstNodeFirewall is the first Node's Firewall, on ufw and docker, with the
// ports the installer gives the Dashboard and the admin tools, asked for through
// the root helper: each connection to its socket has a Firewall of its own,
// as systemd gives each a process. Without the helper, the socket isn't there.
func firstNodeFirewall(t *testing.T, ufw *fakeUFW, docker *fakeDocker, helper bool) service.Firewall {
	dir := shortDir(t)
	h := firewall.Helper{Socket: filepath.Join(dir, "helper.sock")}
	if !helper {
		return h
	}
	required, err := firewall.FirstNodePorts(":80", ":443", ":8443", ":8444")
	if err != nil {
		t.Fatal(err)
	}
	ufw.envFile = filepath.Join(dir, "pantalan.env")
	if err := os.WriteFile(ufw.envFile, []byte("PANTALAN_FIREWALL=ufw\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", h.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				fw := firewall.Firewall{UFW: ufw, Docker: docker, Required: required, Lock: filepath.Join(dir, "firewall.lock"), EnvFile: ufw.envFile}
				service.AnswerFirewall(context.Background(), &fw, conn, conn)
			}()
		}
	}()
	return h
}

// firewallBody is GET /api/v1/nodes/{id}/firewall's answer.
type firewallBody struct {
	State, Manager string
	Rules          []firewallRule
	RequiredPorts  []struct {
		Port   int
		For    string
		Open   bool
		ByRule bool `json:"by_rule"`
	} `json:"required_ports"`
	SSHPorts            []int                `json:"ssh_ports"`
	DefaultAllows       bool                 `json:"default_allows"`
	PublishedContainers []publishedContainer `json:"published_containers"`
	ContainersError     string               `json:"containers_error"`
	SSHToOpen           []int                `json:"ssh_to_open"`
	CantTurnOn          string               `json:"cant_turn_on"`
	TurningOn           bool                 `json:"turning_on"`
	TurnOnError         string               `json:"turn_on_error"`
}

type publishedContainer struct {
	Name  string
	Ports []domain.PublishedPort
}

type firewallRule struct {
	ID, Text, Port, Protocol, Source, Note string
	Required, SSH                          bool
}

// openPorts are the Required ports that are open.
func (b firewallBody) openPorts() []int {
	var open []int
	for _, p := range b.RequiredPorts {
		if p.Open {
			open = append(open, p.Port)
		}
	}
	return open
}

// firewallOf reads Node id's Firewall.
func (s *seam) firewallOf(id string) firewallBody {
	s.t.Helper()
	got := s.get("/api/v1/nodes/"+id+"/firewall", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET the Firewall of Node %s = %d %s, want 200", id, got.status, got.body)
	}
	var b firewallBody
	if err := json.Unmarshal([]byte(got.body), &b); err != nil {
		s.t.Fatal(err)
	}
	return b
}

// firewallWith is the first Node's Firewall with these ufw rules.
func (s *seam) firewallWith(rules ...string) firewallBody {
	s.t.Helper()
	s.ufw.change(func(u *fakeUFW) { u.rules = rules })
	return s.firewallOf("node")
}

func TestTheFirstNodesFirewallIsRead(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) {
		u.rules = []string{
			"ufw allow 80/tcp comment 'pantalan'",
			"ufw allow 8443/tcp comment 'pantalan'",
			"ufw allow 22/tcp comment 'pantalan-ssh'",
			"ufw deny 3306/tcp",
		}
	})

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		got := s.get("/api/v1/nodes/node/firewall", cred)
		var ids firewallBody
		json.Unmarshal([]byte(got.body), &ids)
		if len(ids.Rules) != 4 {
			t.Fatalf("with %s: %d %s, want four rules", name, got.status, got.body)
		}
		assertJSON(t, "GET the Firewall with "+name, got, http.StatusOK, `{
			"state": "on",
			"rules": [
				{"id": "`+ids.Rules[0].ID+`", "text": "allow 80/tcp", "port": "80", "protocol": "tcp", "note": "pantalan", "required": true, "ssh": false},
				{"id": "`+ids.Rules[1].ID+`", "text": "allow 8443/tcp", "port": "8443", "protocol": "tcp", "note": "pantalan", "required": true, "ssh": false},
				{"id": "`+ids.Rules[2].ID+`", "text": "allow 22/tcp", "port": "22", "protocol": "tcp", "note": "pantalan-ssh", "required": false, "ssh": true},
				{"id": "`+ids.Rules[3].ID+`", "text": "deny 3306/tcp", "required": false, "ssh": false}
			],
			"required_ports": [
				{"port": 80, "for": "domains", "open": true, "by_rule": true},
				{"port": 443, "for": "domains", "open": false, "by_rule": false},
				{"port": 8443, "for": "dashboard", "open": true, "by_rule": true},
				{"port": 8444, "for": "admin_tools", "open": false, "by_rule": false}
			],
			"ssh_ports": [22],
			"default_allows": false,
			"published_containers": [],
			"ssh_to_open": [],
			"turning_on": false
		}`)
	}

	if got := s.get("/api/v1/nodes/node/firewall"); got.status != http.StatusUnauthorized {
		t.Errorf("with no credential: %d, want 401", got.status)
	}
	if got := s.get("/api/v1/nodes/nope/firewall", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("an unknown Node's Firewall: %d %s, want 404", got.status, got.body)
	}
}

// A simple rule, an incoming allow for a port or range, is broken into its
// parts; any other shows as ufw prints it. The lines are ones ufw 0.36.2
// printed.
func TestOnlyASimpleRuleIsBrokenIntoItsParts(t *testing.T) {
	s := newSeam(t)
	simple := map[string]firewallRule{
		"ufw allow 6000:6010/udp comment 'range é \"q\"'": {Port: "6000:6010", Protocol: "udp", Note: `range é "q"`},
		"ufw allow 5000": {Port: "5000", Protocol: "both"},
		"ufw allow from 10.0.0.0/8 to any port 9000 proto tcp comment 'office only'": {Port: "9000", Protocol: "tcp", Source: "10.0.0.0/8", Note: "office only"},
		"ufw allow from 203.0.113.7 to any port 9001":                                {Port: "9001", Protocol: "both", Source: "203.0.113.7"},
		"ufw allow from 2001:db8::/32 to any port 9002 proto tcp":                    {Port: "9002", Protocol: "tcp", Source: "2001:db8::/32"},
	}
	for line, want := range simple {
		got := s.firewallWith(line).Rules[0]
		got.ID, got.Text = "", ""
		if got != want {
			t.Errorf("%s is %+v, want %+v", line, got, want)
		}
	}
	for _, line := range []string{
		"ufw allow Samba",
		"ufw allow 'Apache Full'",
		"ufw deny 25",
		"ufw reject 4444/tcp",
		"ufw limit 2222/tcp",
		"ufw allow 8080,8081/tcp",
		"ufw allow out 53",
		"ufw allow log 4003/tcp",
		"ufw allow in on eth0 to any port 7000 proto tcp",
		"ufw allow from 10.0.0.1",
		"ufw allow to 192.0.2.1 port 8080",
		"ufw allow from any port 99 to any port 4002 proto tcp",
		"ufw allow from 10.2.0.0/16 to any app Samba",
		"ufw allow to any proto esp",
		"ufw route allow in on eth0 out on docker0",
		"ufw something new from a later ufw",
	} {
		got := s.firewallWith(line + " comment 'why'").Rules[0]
		want := firewallRule{ID: got.ID, Text: strings.TrimPrefix(line, "ufw "), Note: "why"}
		if line == "ufw allow from 10.0.0.1" {
			want.SSH, want.Required = true, true // that address can reach every port
		}
		if got != want {
			t.Errorf("%s is %+v, want only its text and note: %+v", line, got, want)
		}
	}
}

// A rule's identifier is made from what the rule is: it stays the same as
// other rules come and go and its note changes, and no two rules share it.
func TestARulesIdentifierIsMadeFromTheRule(t *testing.T) {
	s := newSeam(t)
	before := s.firewallWith("ufw allow 80/tcp", "ufw allow 9000/tcp", "ufw allow 9000/udp", "ufw allow from 10.0.0.1 to any port 9000 proto tcp").Rules
	ids := map[string]bool{}
	for _, r := range before {
		ids[r.ID] = true
	}
	if len(ids) != 4 || ids[""] {
		t.Errorf("four rules have the identifiers %v, want four different ones", ids)
	}
	after := s.firewallWith("ufw deny 25", "ufw allow 9000/tcp comment 'mine'").Rules
	if after[1].ID != before[1].ID {
		t.Errorf("allow 9000/tcp is %s, then %s once another rule came first and it got a note", before[1].ID, after[1].ID)
	}
}

// ufw prints a rule for both IPv4 and IPv6 once, unless the two have
// different notes.
func TestARuleForIPv4AndIPv6IsOneRow(t *testing.T) {
	s := newSeam(t)
	if got := s.firewallWith("ufw allow 9000/tcp comment 'mine'", "ufw allow 9000/tcp").Rules; len(got) != 1 {
		t.Errorf("allow 9000/tcp, printed twice, is %d rows, want 1", len(got))
	}
}

// A Required port is open while the first of ufw's rules about it lets
// anyone in over TCP.
func TestARequiredPortIsOpenWhileARuleLetsAnyoneIn(t *testing.T) {
	s := newSeam(t)
	for _, c := range []struct {
		name  string
		rules []string
		open  []int
		// marked are the rules, by index, marked as a Required port's.
		marked []int
	}{
		{"no rule", nil, nil, nil},
		{"one port", []string{"ufw allow 443/tcp"}, []int{443}, []int{0}},
		{"both protocols", []string{"ufw allow 443"}, []int{443}, []int{0}},
		{"UDP only", []string{"ufw allow 443/udp"}, nil, nil},
		{"a range", []string{"ufw allow 8000:8443/tcp"}, []int{8443}, []int{0}},
		{"a list", []string{"ufw allow 80,443/tcp"}, []int{80, 443}, []int{0}},
		{"an app profile", []string{"ufw allow 'WWW Full'"}, []int{80, 443}, []int{0}},
		{"a rate limit", []string{"ufw limit 80/tcp"}, nil, []int{0}},
		{"everything", []string{"ufw allow to any"}, []int{80, 443, 8443, 8444}, []int{0}},
		{"one source only", []string{"ufw allow from 10.0.0.0/8 to any port 443 proto tcp"}, nil, []int{0}},
		{"one interface only", []string{"ufw allow in on eth0 to any port 443 proto tcp"}, nil, []int{0}},
		{"one destination only", []string{"ufw allow to 192.0.2.1 port 443 proto tcp"}, nil, []int{0}},
		{"outgoing", []string{"ufw allow out 443/tcp"}, nil, nil},
		{"a deny first", []string{"ufw deny 443", "ufw allow 443/tcp"}, nil, []int{1}},
		{"a deny after", []string{"ufw allow 443/tcp", "ufw deny 443"}, []int{443}, []int{0}},
		{"IPv6-specific deny with unknown precedence", []string{"ufw allow 443/tcp", "ufw deny from 2001:db8::1 to any port 443 proto tcp"}, nil, []int{0}},
		{"a deny of one source", []string{"ufw deny from 198.51.100.4", "ufw allow 443/tcp"}, nil, []int{1}},
		{"a source deny shadowed by a scoped allow", []string{"ufw allow from 198.51.100.0/24 to any port 443 proto tcp", "ufw deny from 198.51.100.4", "ufw allow 443/tcp"}, []int{443}, []int{0, 2}},
	} {
		got := s.firewallWith(c.rules...)
		if open := got.openPorts(); !slices.Equal(open, c.open) {
			t.Errorf("%s: the open Required ports are %v, want %v", c.name, open, c.open)
		}
		var marked []int
		for i, r := range got.Rules {
			if r.Required {
				marked = append(marked, i)
			}
		}
		if !slices.Equal(marked, c.marked) {
			t.Errorf("%s: the rules marked Required are %v, want %v", c.name, marked, c.marked)
		}
	}
}

func TestTheRulesThatLetSSHInAreMarked(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) { u.sshPorts = []int{22, 2222} })
	got := s.firewallWith("ufw allow OpenSSH", "ufw limit 2222/tcp", "ufw allow from 203.0.113.7 to any port 22", "ufw allow 22/udp", "ufw deny 22/tcp", "ufw allow 2200/tcp")
	if !slices.Equal(got.SSHPorts, []int{22, 2222}) {
		t.Errorf("the SSH ports are %v, want 22 and 2222", got.SSHPorts)
	}
	for i, want := range []bool{true, true, true, false, false, false} {
		if got.Rules[i].SSH != want {
			t.Errorf("%s is marked SSH: %v, want %v", got.Rules[i].Text, got.Rules[i].SSH, want)
		}
	}
}

func TestAnUnreadableProfileDoesNotBreakOtherDashboardRules(t *testing.T) {
	s := newSeam(t)
	const profile = "deny WebProfile"
	s.ufw.change(func(u *fakeUFW) {
		u.profileError = map[string]error{"WebProfile": fmt.Errorf("cannot read profile")}
	})
	got := s.firewallWith("ufw "+profile, "ufw allow 443/tcp")
	if len(got.Rules) != 2 || got.Rules[0].Text != profile || !slices.Equal(got.openPorts(), []int{443}) {
		t.Fatalf("Firewall lost its rules or known Required access: %+v", got)
	}
	if got := s.openPort("node", `{"port":"9000","protocol":"tcp"}`); got.status != http.StatusNoContent {
		t.Fatalf("opening an unrelated port returned %d %s", got.status, got.body)
	}
	if got := s.closeRule("node", got.Rules[0].ID); got.status != http.StatusNoContent {
		t.Fatalf("removing the unresolved profile rule returned %d %s", got.status, got.body)
	}
	got = s.firewallOf("node")
	if len(got.Rules) != 2 || got.Rules[1].Text != "allow 9000/tcp" {
		t.Fatalf("Firewall after the changes: %+v", got.Rules)
	}
}

func TestTheRulesShowWhileTheFirewallIsOff(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) { u.on = false })
	got := s.firewallWith("ufw allow 443/tcp comment 'pantalan'")
	if got.State != "off" || len(got.Rules) != 1 || !slices.Equal(got.openPorts(), []int{443}) {
		t.Errorf("a Firewall that is off reads as %+v, want off with its rule", got)
	}
}

func TestANodeWithNoUFWToReadSaysWhy(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) { u.installed, u.on = false, false })
	if got := s.firewallOf("node"); got.State != "not_installed" || got.Rules == nil || len(got.Rules) != 0 {
		t.Errorf("with no ufw: %+v, want not_installed and no rules", got)
	}
	// Another manager is named whether or not ufw is there too.
	s.ufw.change(func(u *fakeUFW) { u.manager, u.installed = "firewalld", true })
	if got := s.firewallWith("ufw allow 443/tcp"); got.State != "managed_elsewhere" || got.Manager != "firewalld" || len(got.Rules) != 0 {
		t.Errorf("with firewalld: %+v, want managed_elsewhere, firewalld and no rules", got)
	}

	s = newSeam(t, withoutFirewallHelper())
	if got := s.firewallOf("node"); got.State != "unavailable" || got.Rules == nil || len(got.Rules) != 0 {
		t.Errorf("with no root helper: %+v, want unavailable and no rules", got)
	}
}

func TestAnAddedNodesFirewallIsReadThroughItsNodeAgent(t *testing.T) {
	s := newSeam(t)
	app, _, appAgent := s.readyAppNode("node-b")
	build, _, buildAgent := s.readyBuildNode("build-1")
	for _, u := range []*fakeUFW{appAgent.ufw, buildAgent.ufw} {
		u.change(func(u *fakeUFW) {
			u.rules = []string{"ufw allow 443/tcp", "ufw allow from 203.0.113.7 to any port 22 proto tcp comment 'office'", "ufw deny 3306/tcp"}
		})
	}

	onApp, onBuild := s.firewallOf(app), s.firewallOf(build)

	if fmt.Sprint(onApp.RequiredPorts) != "[{80 domains false false} {443 domains true true}]" {
		t.Errorf("an App Node's Required ports are %v, want 80 closed and 443 open, for its Domains", onApp.RequiredPorts)
	}
	if onBuild.RequiredPorts == nil || len(onBuild.RequiredPorts) != 0 {
		t.Errorf("the Build Node's Required ports are %v, want an empty list", onBuild.RequiredPorts)
	}
	for role, got := range map[string]firewallBody{"App": onApp, "Build": onBuild} {
		want := []firewallRule{
			{Text: "allow 443/tcp", Port: "443", Protocol: "tcp", Required: role == "App"},
			{Text: "allow from 203.0.113.7 to any port 22 proto tcp", Port: "22", Protocol: "tcp", Source: "203.0.113.7", Note: "office", SSH: true},
			{Text: "deny 3306/tcp"},
		}
		for i := range got.Rules {
			got.Rules[i].ID = ""
		}
		if got.State != "on" || !slices.Equal(got.SSHPorts, []int{22}) || !slices.Equal(got.Rules, want) {
			t.Errorf("the %s Node's Firewall is %+v, want on, SSH on 22 and the rules %+v", role, got, want)
		}
	}
	if first := s.firewallOf("node"); len(first.Rules) != 0 {
		t.Errorf("the first Node's rules are %v, want its own, none", first.Rules)
	}

	buildAgent.ufw.change(func(u *fakeUFW) { u.installed, u.on = false, false })
	if got := s.firewallOf(build); got.State != "not_installed" {
		t.Errorf("the Firewall of a Node without ufw is %q, want not_installed", got.State)
	}
}

// With ufw's default letting in what no rule is about, a Required port with
// no rule can be reached, so it isn't closed; one a rule blocks still is.
func TestADefaultThatLetsPortsInIsSaidOnEveryNode(t *testing.T) {
	s := newSeam(t)
	app, _, appAgent := s.readyAppNode("node-b")
	build, _, buildAgent := s.readyBuildNode("build-1")
	for id, ufw := range map[string]*fakeUFW{"node": s.ufw, app: appAgent.ufw, build: buildAgent.ufw} {
		for _, on := range []bool{true, false} {
			for policy, want := range map[string]bool{"DROP": false, "REJECT": false, "ACCEPT": true} {
				ufw.change(func(u *fakeUFW) { u.on, u.policy, u.rules = on, policy, []string{"ufw deny 80/tcp"} })
				got := s.firewallOf(id)
				if got.DefaultAllows != want {
					t.Errorf("Node %s, on %v, with the default %s: default_allows is %v, want %v", id, on, policy, got.DefaultAllows, want)
				}
				for _, p := range got.RequiredPorts {
					if p.Open != (want && p.Port != 80) {
						t.Errorf("Node %s, with the default %s and only 80 denied: the Required port %d is open: %v", id, policy, p.Port, p.Open)
					}
				}
			}
		}
	}
}

// Docker can expose wildcard and specific non-loopback mappings, but not
// a loopback-only publish such as Pantalan's Apps use.
func TestNonLoopbackPublishedBindingsAreListedOnEveryNode(t *testing.T) {
	s := newSeam(t)
	app, _, appAgent := s.readyAppNode("node-b")
	build, _, buildAgent := s.readyBuildNode("build-1")
	for id, docker := range map[string]*fakeDocker{"node": s.docker, app: appAgent.docker, build: buildAgent.docker} {
		if got := s.firewallOf(id); got.PublishedContainers == nil || len(got.PublishedContainers) != 0 || got.ContainersError != "" {
			t.Errorf("with no containers Node %s lists %+v (error %q), want an empty list", id, got.PublishedContainers, got.ContainersError)
		}
		docker.change(func(d *fakeDocker) {
			d.summary.Containers = []nodeinfo.Container{
				{Names: []string{"/web"}, State: "running", Ports: []nodeinfo.Port{
					{IP: "::", PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
					{IP: "0.0.0.0", PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
					{IP: "0.0.0.0", PrivatePort: 53, PublicPort: 53, Type: "udp"},
					{IP: "127.0.0.1", PrivatePort: 81, PublicPort: 8081, Type: "tcp"},
					{IP: "192.0.2.6", PrivatePort: 82, PublicPort: 8092, Type: "tcp"},
					{PrivatePort: 9000, Type: "tcp"}, // not published
				}},
				{Names: []string{"/pantalan-app"}, State: "running", Ports: []nodeinfo.Port{{IP: "127.0.0.1", PrivatePort: 80, PublicPort: 32768, Type: "tcp"}}},
				{Names: []string{"/loopback6"}, State: "running", Ports: []nodeinfo.Port{{IP: "::1", PrivatePort: 80, PublicPort: 32769, Type: "tcp"}}},
				{Names: []string{"/stopped"}, State: "exited", Ports: []nodeinfo.Port{{IP: "0.0.0.0", PrivatePort: 80, PublicPort: 8082, Type: "tcp"}}},
				{Names: []string{"/only6"}, State: "running", Ports: []nodeinfo.Port{{IP: "::", PrivatePort: 80, PublicPort: 8083, Type: "tcp"}}},
			}
		})
		got := s.firewallOf(id).PublishedContainers
		if len(got) != 2 || got[0].Name != "only6" || got[1].Name != "web" ||
			!slices.Equal(got[0].Ports, []domain.PublishedPort{{Address: "::", Port: 8083, Protocol: "tcp", ContainerPort: 80}}) ||
			!slices.Equal(got[1].Ports, []domain.PublishedPort{
				{Address: "0.0.0.0", Port: 53, Protocol: "udp", ContainerPort: 53},
				{Address: "0.0.0.0", Port: 8080, Protocol: "tcp", ContainerPort: 80},
				{Address: "::", Port: 8080, Protocol: "tcp", ContainerPort: 80},
				{Address: "192.0.2.6", Port: 8092, Protocol: "tcp", ContainerPort: 82},
			}) {
			t.Errorf("Node %s lists %+v, want the four distinct web bindings and only6", id, got)
		}
	}
}

func TestWildcardDockerPortsStillShowUnderAnotherFirewallManager(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(func(u *fakeUFW) { u.manager = "nftables" })
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			{Names: []string{"/web"}, State: "running", Ports: []nodeinfo.Port{{IP: "0.0.0.0", PublicPort: 8080, Type: "tcp"}}},
		}
	})
	fw := s.firewallOf("node")
	if fw.State != "managed_elsewhere" || len(fw.Rules) != 0 || len(fw.PublishedContainers) != 1 ||
		fw.PublishedContainers[0].Name != "web" ||
		!slices.Equal(fw.PublishedContainers[0].Ports, []domain.PublishedPort{{Address: "0.0.0.0", Port: 8080, Protocol: "tcp"}}) {
		t.Errorf("under nftables the Firewall is %+v, want the Docker binding but no ufw rules", fw)
	}
	if got := s.openPort("node", `{"port":"9000","protocol":"tcp"}`); got.status != http.StatusConflict {
		t.Errorf("opening a port under nftables = %d %s; want 409", got.status, got.body)
	}
}

func TestTheRulesShowWhenDockerCantBeRead(t *testing.T) {
	s := newSeam(t)
	s.docker.change(func(d *fakeDocker) { d.down = errors.New("docker isn't answering") })

	got := s.firewallWith("ufw allow 443/tcp")

	if got.State != "on" || len(got.Rules) != 1 || got.PublishedContainers == nil || got.ContainersError != "docker isn't answering" {
		t.Errorf("with Docker down the Firewall is %+v, want its rule and why the containers couldn't be read", got)
	}
}

func TestTheFirewallOfANodeWhoseNodeAgentIsntConnectedCantBeRead(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.cut()

	if got := s.get("/api/v1/nodes/"+id+"/firewall", withToken(adminToken)); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "its Node agent isn't connected") {
		t.Errorf("GET its Firewall = %d %s, want 503 saying its Node agent isn't connected", got.status, got.body)
	}

	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	if got := s.firewallOf(id); got.State != "on" {
		t.Errorf("once it is connected again its Firewall is %q, want on", got.State)
	}
}
