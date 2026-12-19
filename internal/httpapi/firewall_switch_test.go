package httpapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// turnFirewall asks for Node id's Firewall to be turned on or off.
func (s *seam) turnFirewall(id string, on bool) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/nodes/"+id+"/firewall", fmt.Sprintf(`{"on": %v}`, on), withToken(adminToken))
}

// turnOnAndWait turns Node id's Firewall on and returns it once that has
// ended, on or not.
func (s *seam) turnOnAndWait(id string) firewallBody {
	s.t.Helper()
	if got := s.turnFirewall(id, true); got.status != http.StatusAccepted || strings.TrimSpace(got.body) != `{"on":true}` {
		s.t.Fatalf("turn the Firewall of %s on = %d %s, want 202 with what was asked", id, got.status, got.body)
	}
	return s.waitTurnedOn(id)
}

func (s *seam) waitTurnedOn(id string) firewallBody {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		fw := s.firewallOf(id)
		if !fw.TurningOn {
			return fw
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the Firewall of %s is still being turned on", id)
		}
	}
}

// turnedOff is a ufw that is off and has rules.
func turnedOff(rules ...string) func(*fakeUFW) {
	return func(u *fakeUFW) { u.on, u.rules = false, rules }
}

// requiredRules are the rules of Pantalan's own for the Required ports of
// the Node everyNode gives the test as id, whose ufw is ufw.
func (s *seam) requiredRules(id string) []string {
	var rules []string
	for _, p := range s.firewallOf(id).RequiredPorts {
		rules = append(rules, fmt.Sprintf("ufw allow %d/tcp comment 'pantalan'", p.Port))
	}
	return rules
}

func TestTheFirewallIsTurnedOnWithTheRequiredPortsAndSSHOpenFirst(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		for _, installed := range []bool{true, false} {
			ufw.change(turnedOff())
			ufw.change(func(u *fakeUFW) { u.installed, u.sshPorts = installed, []int{22, 2222} })
			want := append(s.requiredRules(id), "ufw allow 22/tcp comment 'pantalan-ssh'", "ufw allow 2222/tcp comment 'pantalan-ssh'")
			if got := s.firewallOf(id); !slices.Equal(got.SSHToOpen, []int{22, 2222}) {
				t.Errorf("before it is turned on the SSH ports to open are %v, want 22 and 2222", got.SSHToOpen)
			}

			got := s.turnOnAndWait(id)

			if got.State != "on" || got.TurnOnError != "" || len(got.SSHToOpen) != 0 {
				t.Errorf("with ufw installed %v, the Firewall turned on is %+v, want on with no error", installed, got)
			}
			if !slices.Equal(ufw.onWith, want) {
				t.Errorf("with ufw installed %v, ufw was turned on with the rules %q, want %q", installed, ufw.onWith, want)
			}
		}
		// On already, it stays as it is.
		before := ufw.printed()
		if got := s.turnOnAndWait(id); got.State != "on" || !slices.Equal(ufw.printed(), before) {
			t.Errorf("turned on again it is %s with the rules %q, want it left alone", got.State, ufw.printed())
		}
		s.wantNoNotification("after turning the Firewall on")
	})
}

func TestTheFirewallIsTurnedOffAndOnAgainWithTheSameRules(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		rules := append(s.requiredRules(id), "ufw allow from 203.0.113.7 to any port 22 proto tcp comment 'office'", "ufw deny 3306/tcp", "ufw allow OpenSSH")
		ufw.change(func(u *fakeUFW) { u.rules = slices.Clone(rules) })
		for range 2 { // the second finds it off already
			if got := s.turnFirewall(id, false); got.status != http.StatusNoContent {
				t.Fatalf("turn it off = %d %s, want 204", got.status, got.body)
			}
			if got := s.firewallOf(id); got.State != "off" || !slices.Equal(ufw.printed(), rules) {
				t.Errorf("turned off it is %s with the rules %q, want off with %q", got.State, ufw.printed(), rules)
			}
		}
		if got := s.turnOnAndWait(id); got.State != "on" || !slices.Equal(ufw.printed(), rules) {
			t.Errorf("turned on again it is %s with the rules %q, want on with %q", got.State, ufw.printed(), rules)
		}
		s.wantNoNotification("after turning the Firewall off and on")
	})
}

// A rule of the Admin's about SSH's port decides on SSH; one that only
// happens to let some traffic in on every port doesn't, or turning the
// Firewall on could lock the Admin out.
func TestTurningOnOpensSSHOnlyWhereNoRuleIsAboutIt(t *testing.T) {
	s := newSeam(t)
	for _, c := range []struct {
		rule  string
		opens bool
	}{
		{"ufw allow 22/tcp comment 'mine'", false},
		{"ufw allow 22", false},
		{"ufw limit 22/tcp", false},
		{"ufw allow OpenSSH", false},
		{"ufw allow 20:25/tcp", false},
		{"ufw allow from 203.0.113.7 to any port 22 proto tcp comment 'office'", false},
		{"ufw allow from 203.0.113.7 to any app OpenSSH", false},
		{"ufw allow in on tailscale0 to any port 22 proto tcp", false},
		{"ufw allow to 192.0.2.1 port 22 proto tcp", false},
		{"ufw deny 22/tcp", false},
		{"ufw allow 22/udp", true},
		{"ufw allow 2222/tcp", true},
		{"ufw allow from 10.0.0.0/8", true},
		{"ufw allow in on docker0", true},
		{"ufw allow out 22/tcp", true},
		{"ufw deny from 198.51.100.4 to any port 22", true},
	} {
		s.ufw.change(turnedOff(c.rule))
		want := append([]string{c.rule}, s.requiredRules("node")...)
		if c.opens {
			want = append(want, "ufw allow 22/tcp comment 'pantalan-ssh'")
		}
		if got := s.firewallOf("node").SSHToOpen; (len(got) == 1) != c.opens {
			t.Errorf("with %s the SSH ports to open are %v, want 22 among them: %v", c.rule, got, c.opens)
		}
		if got := s.turnOnAndWait("node"); got.State != "on" || !slices.Equal(ufwSorted(s.ufw.onWith), ufwSorted(want)) {
			t.Errorf("with %s it was turned on (%s) with %q, want %q", c.rule, got.State, s.ufw.onWith, want)
		}
	}

	// A rule for everything is about SSH, and the Required ports, too.
	s.ufw.change(turnedOff("ufw allow to any"))
	if got := s.turnOnAndWait("node"); got.State != "on" || !slices.Equal(s.ufw.onWith, []string{"ufw allow to any"}) {
		t.Errorf("with everything allowed it is %s with %q, want on with only that rule", got.State, s.ufw.onWith)
	}

	// With no SSH server there is nothing to open, nor to lock out.
	s.ufw.change(turnedOff())
	s.ufw.change(func(u *fakeUFW) { u.sshPorts = nil })
	want := s.requiredRules("node")
	if got := s.turnOnAndWait("node"); got.State != "on" || !slices.Equal(s.ufw.onWith, want) {
		t.Errorf("with no SSH server it is %s with %q, want on with only %q", got.State, s.ufw.onWith, want)
	}
}

func ufwSorted(rules []string) []string { return slices.Sorted(slices.Values(rules)) }

func TestTurningOnIsRefusedWhereItCouldBreakTheNode(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		for _, c := range []struct {
			why    string
			change func(*fakeUFW)
		}{
			{"MANAGE_BUILTINS=yes", func(u *fakeUFW) { u.conf = map[string]string{"MANAGE_BUILTINS": "yes"} }},
			{"IPV6=no", func(u *fakeUFW) { u.conf, u.globalIPv6 = map[string]string{"IPV6": "no"}, true }},
			{"nftables", func(u *fakeUFW) { u.dockerNftables = true }},
		} {
			for _, installed := range []bool{true, false} { // a ufw that was removed leaves its settings
				ufw.change(turnedOff())
				ufw.change(func(u *fakeUFW) { u.installed = installed })
				ufw.change(c.change)
				if got := s.firewallOf(id).CantTurnOn; !strings.Contains(got, c.why) {
					t.Errorf("%s: cant_turn_on is %q, want it named", c.why, got)
				}
				if got := s.turnFirewall(id, true); got.status != http.StatusConflict || !strings.Contains(got.body, c.why) {
					t.Errorf("turn it on with %s = %d %s, want 409 naming it", c.why, got.status, got.body)
				}
				if got := s.firewallOf(id); got.State == "on" || got.TurningOn || len(ufw.printed()) != 0 || ufw.installed != installed {
					t.Errorf("%s: after the refusal the Firewall is %+v, want it left alone", c.why, got)
				}
				ufw.change(func(u *fakeUFW) { u.conf, u.globalIPv6, u.dockerNftables = nil, false, false })
			}
		}
		ufw.change(func(u *fakeUFW) { u.manager = "firewalld" })
		for _, on := range []bool{true, false} {
			if got := s.turnFirewall(id, on); got.status != http.StatusConflict || !strings.Contains(got.body, "firewalld manages") {
				t.Errorf("turn it on (%v) with firewalld = %d %s, want 409 naming it", on, got.status, got.body)
			}
		}
		// No global IPv6 address to cut off.
		ufw.change(func(u *fakeUFW) { u.manager, u.installed, u.conf = "", true, map[string]string{"IPV6": "no"} })
		if got := s.turnOnAndWait(id); got.State != "on" {
			t.Errorf("with IPV6=no and no IPv6 address it is %+v, want on", got)
		}
	})
}

func TestDockerReportingItsNftablesBackendRefusesTurningOn(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(turnedOff())
	s.docker.change(func(d *fakeDocker) { d.summary.Info.FirewallBackend.Driver = "nftables" })
	if got := s.turnFirewall("node", true); got.status != http.StatusConflict || !strings.Contains(got.body, "nftables") {
		t.Errorf("turn it on = %d %s, want 409 naming nftables", got.status, got.body)
	}
	// A Docker that doesn't answer is no reason not to.
	s.docker.change(func(d *fakeDocker) { d.down = errors.New("docker isn't answering") })
	if got := s.turnOnAndWait("node"); got.State != "on" {
		t.Errorf("with Docker down it is %+v, want on", got)
	}
}

// Installing ufw takes minutes: what asked for it is answered at once, and
// whoever reads the Firewall meanwhile sees it is under way.
func TestTurningOnShowsItIsInProgressWhileUfwInstalls(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		ufw.change(turnedOff())
		ufw.change(func(u *fakeUFW) { u.installed = false })
		began, release := ufw.holdChanges(t)
		if got := s.turnFirewall(id, true); got.status != http.StatusAccepted {
			t.Fatalf("turn it on = %d %s, want 202 before ufw is installed", got.status, got.body)
		}
		<-began
		if got := s.firewallOf(id); got.State != "not_installed" || !got.TurningOn || got.TurnOnError != "" {
			t.Errorf("while ufw installs the Firewall is %+v, want not_installed and turning on", got)
		}
		started := time.Now()
		for what, got := range map[string]response{
			"turn it on again": s.turnFirewall(id, true),
			"turn it off":      s.turnFirewall(id, false),
			"open a port":      s.openPort(id, `{"port": "9000", "protocol": "tcp"}`),
		} {
			if got.status != http.StatusConflict || !strings.Contains(got.body, "being turned on") {
				t.Errorf("%s meanwhile = %d %s, want 409 saying it is being turned on", what, got.status, got.body)
			}
		}
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("the changes meanwhile were refused after %s, want at once", took)
		}
		release()
		if got := s.waitTurnedOn(id); got.State != "on" {
			t.Errorf("once ufw is installed the Firewall is %+v, want on", got)
		}
	})
}

func TestTurningOnGoesOnWhenTheNodeAgentsLinkDrops(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyAppNode("node-b")
	agent.ufw.change(turnedOff())
	agent.ufw.change(func(u *fakeUFW) { u.installed = false })
	began, release := agent.ufw.holdChanges(t)
	s.turnFirewall(id, true)
	<-began
	agent.cut()
	agent.reconnect()
	for deadline := time.Now().Add(5 * time.Second); s.get("/api/v1/nodes/"+id+"/firewall", withToken(adminToken)).status != http.StatusOK; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the Node never came back")
		}
	}
	if got := s.firewallOf(id); !got.TurningOn {
		t.Errorf("once it is connected again the Firewall is %+v, want turning on", got)
	}
	release()
	if got := s.waitTurnedOn(id); got.State != "on" {
		t.Errorf("the Firewall is %+v, want on", got)
	}
}

func TestARemovedNodesNodeAgentGoesOnceItsFirewallIsOn(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	agent.ufw.change(turnedOff())
	began, release := agent.ufw.holdChanges(t)
	s.turnFirewall(id, true)
	<-began
	if got := s.do(http.MethodDelete, "/api/v1/nodes/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("remove the Node = %d %s, want 204", got.status, got.body)
	}
	select {
	case <-agent.removed:
		t.Error("the Node agent took itself off while it was turning the Firewall on")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	agent.wantRemoved()
	if !agent.ufw.on {
		t.Error("the Firewall is off, want what was begun finished")
	}
}

func TestTurningOnThatFailsLeavesUfwOffAndSaysWhy(t *testing.T) {
	everyNode(t, func(t *testing.T, s *seam, id string, ufw *fakeUFW) {
		for _, step := range []string{"install", "allow 22/tcp", "enable"} {
			ufw.change(turnedOff())
			ufw.change(func(u *fakeUFW) {
				u.installed = false
				u.fail = func(what string) error {
					if what == step {
						return errors.New("E: " + step + " broke")
					}
					return nil
				}
			})
			got := s.turnOnAndWait(id)
			if got.State == "on" || !strings.Contains(got.TurnOnError, "E: "+step+" broke") {
				t.Errorf("with %s failing the Firewall is %+v, want it off, saying why", step, got)
			}
			// Other changes go on, and it can be turned on again.
			ufw.change(func(u *fakeUFW) { u.fail = nil })
			if got := s.turnOnAndWait(id); got.State != "on" || got.TurnOnError != "" {
				t.Errorf("turned on again after %s failed it is %+v, want on with no error", step, got)
			}
			s.wantNoNotification("after " + step + " failed")
		}
	})
}

// ufw goes by the first rule about a port, so nothing Pantalan adds would
// open this one.
func TestTurningOnStopsAtADenyBeforeARequiredPort(t *testing.T) {
	for _, rules := range [][]string{{"ufw deny 443"}, {"ufw deny 443", "ufw allow 443/tcp"}} {
		s := newSeam(t)
		s.ufw.change(turnedOff(rules...))
		if got := s.turnOnAndWait("node"); got.State != "off" || !strings.Contains(got.TurnOnError, `"deny 443" comes first`) || strings.HasPrefix(got.TurnOnError, "conflict") {
			t.Errorf("with %q the Firewall is %s, error %q; want off, naming the deny", rules, got.State, got.TurnOnError)
		}
	}
}

func TestTurningOnStopsWhenAnAppProfileDeniesARequiredPort(t *testing.T) {
	s := newSeam(t)
	s.ufw.change(turnedOff("ufw deny 'WWW Full'"))
	if got := s.turnOnAndWait("node"); got.State != "off" || !strings.Contains(got.TurnOnError, "Required port 80/tcp") {
		t.Errorf("with WWW Full denied the Firewall is %s, error %q; want off, naming blocked port 80", got.State, got.TurnOnError)
	}
}

func TestTurningOnHasTheInstallerKeepTheRules(t *testing.T) {
	s := newSeam(t)
	const before = "# Pantalan's settings\nPANTALAN_ADMIN_TOKEN=a$1b\n#PANTALAN_FIREWALL=off\nPANTALAN_FIREWALL=off\nPANTALAN_PUBLIC_IP="
	if err := os.WriteFile(s.ufw.envFile, []byte(before), 0o640); err != nil {
		t.Fatal(err)
	}
	s.ufw.change(turnedOff())
	if got := s.turnOnAndWait("node"); got.State != "on" {
		t.Fatalf("the Firewall is %+v, want on", got)
	}
	after, err := os.ReadFile(s.ufw.envFile)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(before, "\nPANTALAN_FIREWALL=off", "\nPANTALAN_FIREWALL=ufw", 1); string(after) != want {
		t.Errorf("pantalan.env is\n%s\nwant\n%s", after, want)
	}
	if fi, _ := os.Stat(s.ufw.envFile); fi.Mode().Perm() != 0o640 {
		t.Errorf("pantalan.env's mode is %v, want it kept 0640", fi.Mode().Perm())
	}

	// ufw isn't turned on when the installer wouldn't know.
	s.ufw.change(turnedOff())
	os.Remove(s.ufw.envFile)
	if got := s.turnOnAndWait("node"); got.State != "off" || !strings.Contains(got.TurnOnError, "pantalan.env") {
		t.Errorf("with no pantalan.env the Firewall is %+v, want off, saying why", got)
	}
}

func TestTheFirewallsSwitchIsRefusedLikeItsOtherChanges(t *testing.T) {
	s := newSeam(t)
	id, _, agent := s.readyBuildNode("build-1")
	for _, body := range []string{`{}`, `{"on": "yes"}`} {
		if got := s.do(http.MethodPut, "/api/v1/nodes/node/firewall", body, withToken(adminToken)); got.status != http.StatusBadRequest || field(t, got, "field") != "on" {
			t.Errorf("PUT %s = %d %s, want 400 about on", body, got.status, got.body)
		}
	}
	if got := s.do(http.MethodPut, "/api/v1/nodes/node/firewall", `{"on": false}`); got.status != http.StatusUnauthorized {
		t.Errorf("turn it off with no credential = %d, want 401", got.status)
	}
	agent.cut()
	if got := s.turnFirewall(id, true); got.status != http.StatusServiceUnavailable {
		t.Errorf("turn on a Node's that isn't connected = %d %s, want 503", got.status, got.body)
	}
	s = newSeam(t, withoutFirewallHelper())
	for _, on := range []bool{true, false} {
		if got := s.turnFirewall("node", on); got.status != http.StatusConflict || !strings.Contains(got.body, "isn't available here") {
			t.Errorf("turn it on (%v) without the root helper = %d %s, want 409", on, got.status, got.body)
		}
	}
}
