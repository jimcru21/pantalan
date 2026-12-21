//go:build installtest

package installtest

import (
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// The Firewall through the API (ADR 0021): the service asks the root helper
// the installer sets up, which reads the real ufw.

const firewallSocket = "/run/pantalan-firewall.sock"

// apiFirewall is what the API answers about the Firewall.
type apiFirewall struct {
	State, Manager string
	Rules          []apiRule
	RequiredPorts  []struct {
		Port int
		Open bool
	} `json:"required_ports"`
	SSHPorts            []int                        `json:"ssh_ports"`
	DefaultAllows       bool                         `json:"default_allows"`
	PublishedContainers []domain.PublishedContainer  `json:"published_containers"`
	DockerProtection    *domain.DockerPortProtection `json:"docker_protection"`
	ContainersError     string                       `json:"containers_error"`
	CantTurnOn          string                       `json:"cant_turn_on"`
	TurningOn           bool                         `json:"turning_on"`
	TurnOnError         string                       `json:"turn_on_error"`
}

type apiRule struct {
	ID, Text, Port, Protocol, Source, Note string
	Required, SSH                          bool
}

func readFirewall(t *testing.T, n Node) apiFirewall {
	t.Helper()
	return readFirewallOf(t, n, "node")
}

// readFirewallOf is readFirewall for the Node with ID id, asked of the
// Pantalan on n.
func readFirewallOf(t *testing.T, n Node, id string) apiFirewall {
	t.Helper()
	var fw apiFirewall
	if err := json.Unmarshal([]byte(apiGet(t, n, "/api/v1/nodes/"+id+"/firewall")), &fw); err != nil {
		t.Fatal(err)
	}
	return fw
}

func TestConfiguredProxyPortsAreRequired(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		sh(t, n, "printf 'PANTALAN_PROXY_ADDR=:8080\\nPANTALAN_PROXY_TLS_ADDR=:4443\\n' >> /etc/pantalan/pantalan.env")
		if r := (installer{}).run(t, n); r.Code != 0 {
			t.Fatalf("re-run with configured proxies exited %d", r.Code)
		}
		assertFirewall(t, n, firewall{Pantalan: []int{8080, 4443, 8443, 8444}}, 8443)
		fw := readFirewall(t, n)
		var ports []int
		for _, p := range fw.RequiredPorts {
			if p.Open {
				ports = append(ports, p.Port)
			}
		}
		if want := []int{4443, 8080, 8443, 8444}; !slices.Equal(sorted(ports), want) {
			t.Errorf("open Required ports = %v, want %v", ports, want)
		}
		for _, port := range []string{"8080", "4443"} {
			id := ruleID(t, n, "allow "+port+"/tcp")
			if status, body := changeFirewall(t, n, "DELETE", "/rules/"+id, ""); status != 409 || !strings.Contains(body, "Required port") {
				t.Errorf("closing configured proxy port %s = %d %s, want 409", port, status, body)
			}
		}
	})
}

func TestTheAPIReadsTheFirewallFromUfw(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")

		fw := readFirewall(t, n)
		if fw.State != "on" || !slices.Equal(fw.SSHPorts, []int{22}) || len(fw.Rules) != 5 || len(fw.RequiredPorts) != 4 {
			t.Errorf("after the install the Firewall is %+v, want on, SSH on 22, the installer's five rules and four Required ports", fw)
		}
		for _, p := range fw.RequiredPorts {
			if !p.Open {
				t.Errorf("after the install the Required port %d is closed", p.Port)
			}
		}

		// The Admin's own rules, made over SSH.
		sh(t, n, `ufw delete allow 443/tcp
			ufw allow OpenSSH
			ufw deny 3306/tcp
			ufw allow from 10.0.0.0/8 to any port 9000 proto tcp comment 'office only'
			ufw allow from 2001:db8::/32 to any port 9001
			ufw allow 6000:6010/udp comment 'café "x"'`)
		on := readFirewall(t, n)
		for i := range on.Rules {
			if on.Rules[i].ID == "" {
				t.Errorf("%s has no identifier", on.Rules[i].Text)
			}
			on.Rules[i].ID = ""
		}
		want := []apiRule{
			{Text: "allow 80/tcp", Port: "80", Protocol: "tcp", Note: "pantalan", Required: true},
			{Text: "allow 8443/tcp", Port: "8443", Protocol: "tcp", Note: "pantalan", Required: true},
			{Text: "allow 8444/tcp", Port: "8444", Protocol: "tcp", Note: "pantalan", Required: true},
			{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", Note: "pantalan-ssh", SSH: true},
			{Text: "allow OpenSSH", SSH: true},
			{Text: "deny 3306/tcp"},
			{Text: "allow from 10.0.0.0/8 to any port 9000 proto tcp", Port: "9000", Protocol: "tcp", Source: "10.0.0.0/8", Note: "office only"},
			{Text: "allow 6000:6010/udp", Port: "6000:6010", Protocol: "udp", Note: `café "x"`},
			{Text: "allow from 2001:db8::/32 to any port 9001", Port: "9001", Protocol: "both", Source: "2001:db8::/32"},
		}
		if !slices.Equal(on.Rules, want) {
			t.Errorf("the API's rules are\n%+v\nwant\n%+v\nufw show added:\n%s", on.Rules, want, sh(t, n, "ufw show added"))
		}
		for _, p := range on.RequiredPorts {
			if p.Open != (p.Port != 443) {
				t.Errorf("with 443's rule gone, the Required port %d is open: %v", p.Port, p.Open)
			}
		}

		// A default that lets ports in: 443, with no rule, is open after all,
		// and ufw itself agrees on the policy.
		for policy, allows := range map[string]bool{"reject": false, "allow": true} {
			sh(t, n, "ufw default "+policy+" incoming")
			if got := ufwPolicy(t, n); !strings.Contains(got, policy+" (incoming)") {
				t.Fatalf("after ufw default %s incoming, ufw's policy is %q", policy, got)
			}
			fw := readFirewall(t, n)
			if fw.DefaultAllows != allows {
				t.Errorf("with the default incoming policy %s, default_allows is %v, want %v", policy, fw.DefaultAllows, allows)
			}
			for _, p := range fw.RequiredPorts {
				if p.Port == 443 && p.Open != allows {
					t.Errorf("with no rule for 443 and the default incoming policy %s, 443 is open: %v", policy, p.Open)
				}
			}
			sh(t, n, "ufw disable")
			if off := readFirewall(t, n); off.DefaultAllows != allows {
				t.Errorf("with ufw off and the default incoming policy %s, default_allows is %v, want %v", policy, off.DefaultAllows, allows)
			}
			sh(t, n, "ufw --force enable")
		}
		sh(t, n, "ufw default deny incoming")

		// What Docker publishes on every address, whichever way; not what it
		// publishes on loopback, as Pantalan does its Apps.
		if on.PublishedContainers == nil || len(on.PublishedContainers) != 0 || on.ContainersError != "" {
			t.Errorf("with no containers the API lists %+v (error %q), want an empty list", on.PublishedContainers, on.ContainersError)
		}
		runPublishedContainer(t, n)
		sh(t, n, `run() { name=$1; shift; docker run --detach --name "$name" "$@" published:local /usr/bin/sleep infinity >/dev/null; }
			run dns --publish 5353:53/udp --publish 5353:53
			run only4 --publish 0.0.0.0:8082:80
			run only6 --publish '[::]:8083:80'
			run loopback --publish 127.0.0.1:8084:80`)
		got := readFirewall(t, n).PublishedContainers
		if len(got) != 4 || got[0].Name != "dns" || got[1].Name != "only4" || got[2].Name != "only6" || got[3].Name != "published-web" ||
			!slices.Contains(got[0].Ports, domain.PublishedPort{Address: "0.0.0.0", Port: 5353, Protocol: "udp", ContainerPort: 53}) ||
			!slices.Contains(got[0].Ports, domain.PublishedPort{Address: "0.0.0.0", Port: 5353, Protocol: "tcp", ContainerPort: 53}) ||
			!slices.Equal(got[1].Ports, []domain.PublishedPort{{Address: "0.0.0.0", Port: 8082, Protocol: "tcp", ContainerPort: 80}}) ||
			!slices.Equal(got[2].Ports, []domain.PublishedPort{{Address: "::", Port: 8083, Protocol: "tcp", ContainerPort: 80}}) {
			t.Errorf("the API lists %+v, want the DNS, IPv4, IPv6 and web bindings\n%s", got, sh(t, n, "docker ps"))
		}

		sh(t, n, "ufw disable")
		off := readFirewall(t, n)
		for i := range off.Rules {
			off.Rules[i].ID = ""
		}
		if off.State != "off" || !slices.Equal(off.Rules, want) {
			t.Errorf("with ufw disabled the Firewall is %+v, want off with the same rules", off)
		}

		// Another user of the Node can't ask the helper; the service's can.
		ask := func(user string) Result {
			return n.Run(t, Cmd{Script: "runuser -u " + user + ` -- python3 -c '
import socket
s = socket.socket(socket.AF_UNIX)
s.connect("` + firewallSocket + `")
s.sendall(b"{\"do\": \"read\"}\n")
print(s.makefile().read())'`})
		}
		if r := ask("nobody"); r.Code == 0 || !strings.Contains(r.Output(), "Permission denied") {
			t.Errorf("nobody asked the root helper and got exit %d: %s", r.Code, r.Output())
		}
		if r := ask("pantalan"); r.Code != 0 || !strings.Contains(r.Stdout, `"state":"off"`) {
			t.Errorf("the service's user asked the root helper and got exit %d: %s", r.Code, r.Output())
		}
	})
}

// changeFirewall calls path under the first Node's Firewall with the Admin
// Token, on the Node itself, and returns the status and body.
func changeFirewall(t *testing.T, n Node, method, path, body string) (int, string) {
	t.Helper()
	out := shEnv(t, n, `tok=$(sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env)
		curl -ksS -X "$METHOD" -H "Authorization: Bearer $tok" ${BODY:+--data-binary "$BODY"} -w '\n%{http_code}' "https://127.0.0.1:8443/api/v1/nodes/node/firewall$URL_PATH"`,
		"METHOD="+method, "URL_PATH="+path, "BODY="+body)
	i := strings.LastIndex(out, "\n")
	status, _ := strconv.Atoi(out[i+1:])
	return status, out[:max(i, 0)]
}

// openPort opens the port body asks for.
func openPort(t *testing.T, n Node, body string) {
	t.Helper()
	if status, answer := changeFirewall(t, n, "POST", "/rules", body); status != 204 {
		t.Fatalf("open %s = %d %s, want 204\n%s", body, status, answer, sh(t, n, "ufw show added; journalctl -u pantalan -n 5 --no-pager"))
	}
}

// ruleID is the identifier of the rule ufw prints as text.
func ruleID(t *testing.T, n Node, text string) string {
	t.Helper()
	for _, r := range readFirewall(t, n).Rules {
		if r.Text == text {
			return r.ID
		}
	}
	t.Fatalf("the Firewall has no rule %q:\n%s", text, sh(t, n, "ufw show added"))
	return ""
}

// reachable is whether something outside n can connect to its port.
func reachable(n Node, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(n.Addr(), strconv.Itoa(port)), 3*time.Second)
	if err == nil {
		conn.Close()
	}
	return err == nil
}

func TestAPortOpenedThroughTheAPIIsReachableUntilItIsClosed(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		sh(t, n, `for port in 9000 9001; do systemd-run --quiet --unit "listen-$port" python3 -m http.server "$port"; done
			for i in $(seq 50); do [ "$(ss -Hltn 'sport = :9000 or sport = :9001' | wc -l)" = 2 ] && exit 0; sleep 0.1; done; exit 1`)
		if reachable(n, 9000) {
			t.Fatal("port 9000 is reachable before it is opened")
		}

		openPort(t, n, `{"port": "9000", "protocol": "tcp", "note": "café \"q\""}`)
		if !reachable(n, 9000) || reachable(n, 9001) {
			t.Errorf("with 9000 opened, 9000 is reachable: %v, and 9001: %v; want only 9000", reachable(n, 9000), reachable(n, 9001))
		}
		id := ruleID(t, n, "allow 9000/tcp")
		if status, body := changeFirewall(t, n, "DELETE", "/rules/"+id, ""); status != 204 {
			t.Fatalf("close 9000 = %d %s, want 204", status, body)
		}
		if reachable(n, 9000) {
			t.Error("port 9000 is still reachable once closed")
		}
		if status, body := changeFirewall(t, n, "DELETE", "/rules/"+id, ""); status != 404 {
			t.Errorf("close 9000 again = %d %s, want 404", status, body)
		}

		// A source limits who reaches it.
		openPort(t, n, `{"port": "9000", "protocol": "tcp", "source": "192.0.2.1"}`)
		openPort(t, n, `{"port": "9000:9001", "protocol": "both", "source": "`+substrate.HostAddr()+`/32"}`)
		if !reachable(n, 9000) || !reachable(n, 9001) {
			t.Error("a range opened to this machine's address isn't reachable from it")
		}
		for _, protocol := range []string{"tcp", "udp"} {
			changeFirewall(t, n, "DELETE", "/rules/"+ruleID(t, n, "allow from "+substrate.HostAddr()+" to any port 9000:9001 proto "+protocol), "")
		}
		if reachable(n, 9000) {
			t.Error("port 9000, opened to 192.0.2.1 only, is reachable from elsewhere")
		}

		// The Admin's port outlives Pantalan.
		openPort(t, n, `{"port": "9001", "protocol": "tcp"}`)
		r := installer{}.run(t, n, "--uninstall")
		if r.Code != 0 {
			t.Fatalf("--uninstall exited %d", r.Code)
		}
		assertFirewallAfterRemoval(t, n, r, []int{22})
		if !reachable(n, 9001) {
			t.Errorf("the port the Admin opened is closed after --uninstall:\n%s", sh(t, n, "ufw show added"))
		}
	})
}

// What ufw prints of each rule Pantalan adds is what Pantalan expects, and
// every rule can be deleted as ufw prints it.
func TestUfwTakesEveryRuleTheAPIOpensAndCloses(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		before := sh(t, n, "ufw show added")
		for _, state := range []string{"--force enable", "disable"} {
			sh(t, n, "ufw "+state)
			want := map[string]string{
				`{"port": "9000", "protocol": "both"}`:                                                  "ufw allow 9000",
				`{"port": "9000", "protocol": "udp", "note": "-x"}`:                                     "ufw allow 9000/udp comment '-x'",
				`{"port": "6000:6010", "protocol": "both", "note": "comment"}`:                          "ufw allow 6000:6010/tcp comment 'comment'\nufw allow 6000:6010/udp comment 'comment'",
				`{"port": "9000", "protocol": "both", "source": "10.1.2.3/8"}`:                          "ufw allow from 10.0.0.0/8 to any port 9000",
				`{"port": "6000:6010", "protocol": "udp", "source": "203.0.113.7/32", "note": "é"}`:     "ufw allow from 203.0.113.7 to any port 6000:6010 proto udp comment 'é'",
				`{"port": "9000", "protocol": "tcp", "source": "2001:DB8:0:0::/32", "note": "a $(id)"}`: "ufw allow from 2001:db8::/32 to any port 9000 proto tcp comment 'a $(id)'",
			}
			for body, rules := range want {
				openPort(t, n, body)
				added := sh(t, n, "ufw show added")
				for rule := range strings.SplitSeq(rules, "\n") {
					if !slices.Contains(strings.Split(added, "\n"), rule) {
						t.Errorf("after ufw %s, opening %s didn't add %q:\n%s", state, body, rule, added)
					}
				}
			}
			sh(t, n, `printf '[Two Words]\ntitle=t\ndescription=d\nports=81,82/tcp\n' >/etc/ufw/applications.d/two-words
				ufw allow 'Two Words' comment 'a profile'
				ufw allow OpenSSH
				ufw deny 3306/tcp
				ufw limit 2222/tcp
				ufw allow log 4003/tcp
				ufw deny out 25
				ufw allow in on eth0 to any port 7000 proto tcp
				ufw allow from any port 99 to any port 4002 proto tcp
				ufw route allow in on eth0 out on docker0
				ufw route deny proto tcp from 198.51.100.4 to 10.0.0.2 port 80`)
			pantalans := map[string]bool{}
			for _, r := range readFirewall(t, n).Rules {
				if r.Note == "pantalan" || r.Note == "pantalan-ssh" {
					pantalans[r.Text] = true
					continue
				}
				if status, body := changeFirewall(t, n, "DELETE", "/rules/"+r.ID, ""); status != 204 {
					t.Errorf("after ufw %s, closing %q = %d %s, want 204", state, r.Text, status, body)
				}
			}
			if after := sh(t, n, "ufw show added"); len(pantalans) != 5 || after != before {
				t.Errorf("after ufw %s, with every other rule closed ufw has\n%s\nwant the installer's\n%s", state, after, before)
			}
		}

		// An IPv6 source on a Node whose ufw has IPv6 off is said beside its field.
		sh(t, n, "sed -i 's/^IPV6=.*/IPV6=no/' /etc/default/ufw")
		if status, body := changeFirewall(t, n, "POST", "/rules", `{"port": "9000", "protocol": "tcp", "source": "2001:db8::1"}`); status != 400 || !strings.Contains(body, `"field":"source"`) {
			t.Errorf("open to an IPv6 address with IPV6=no = %d %s, want 400 about source", status, body)
		}
	})
}

// editRule makes the rule ufw prints as text into body's.
func editRule(t *testing.T, n Node, text, body string) {
	t.Helper()
	if status, answer := changeFirewall(t, n, "PUT", "/rules/"+ruleID(t, n, text), body); status != 204 {
		t.Fatalf("edit %q to %s = %d %s, want 204\n%s", text, body, status, answer, sh(t, n, "ufw status numbered; ufw show added"))
	}
}

// alwaysReachable connects to n's port over and over until the function it
// returns is called, which fails t if one of them couldn't.
func alwaysReachable(t *testing.T, n Node, port int) (stop func()) {
	done, failed := make(chan struct{}), make(chan int)
	go func() {
		tries, count := 0, 0
		for {
			select {
			case <-done:
				if tries == 0 {
					count = -1
				}
				failed <- count
				return
			default:
			}
			tries++
			if !reachable(n, port) {
				count++
			}
		}
	}()
	return func() {
		t.Helper()
		close(done)
		if count := <-failed; count != 0 {
			t.Errorf("port %d couldn't be reached %d times while its rule was edited, want always (-1 is never tried)", port, count)
		}
	}
}

// SSH is limited by editing its rule, and is never closed on the way.
func TestEditingSSHsRuleLimitsItToOneSource(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		if !reachable(n, 22) {
			t.Fatal("SSH isn't reachable after the install")
		}
		office := substrate.HostAddr()
		from := func(source string) string { return "allow from " + source + " to any port 22 proto tcp" }
		sshRules := func() string {
			return sh(t, n, "ufw show added | grep -w -e 22 -e 22/tcp || true")
		}

		stop := alwaysReachable(t, n, 22)
		editRule(t, n, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "note": "café"}`)
		if got := sshRules(); got != "ufw allow 22/tcp comment 'café'" {
			t.Errorf("with its note edited, SSH's rules are\n%s", got)
		}
		editRule(t, n, "allow 22/tcp", `{"port": "22", "protocol": "tcp"}`)
		if got := sshRules(); got != "ufw allow 22/tcp" {
			t.Errorf("with its note taken away, SSH's rules are\n%s", got)
		}
		editRule(t, n, "allow 22/tcp", `{"port": "22", "protocol": "tcp", "source": "`+office+`", "note": "office"}`)
		stop()
		if got := sshRules(); got != "ufw "+from(office)+" comment 'office'" {
			t.Errorf("limited to %s, SSH's rules are\n%s", office, got)
		}
		if !reachable(n, 22) {
			t.Error("SSH limited to this machine's address isn't reachable from it")
		}

		// ufw goes by the first rule about a port: one edited keeps its place.
		sh(t, n, "ufw deny 22")
		editRule(t, n, from(office), `{"port": "22", "protocol": "tcp", "source": "192.0.2.1"}`)
		if reachable(n, 22) {
			t.Error("SSH limited to 192.0.2.1 is reachable from elsewhere")
		}
		editRule(t, n, from("192.0.2.1"), `{"port": "22", "protocol": "tcp", "source": "`+office+`"}`)
		if !reachable(n, 22) {
			t.Errorf("SSH, limited to this machine's address ahead of a deny, isn't reachable from it:\n%s", sh(t, n, "ufw status numbered"))
		}
		// One for IPv6 can't: it would come after the deny.
		before := sh(t, n, "ufw show added")
		status, body := changeFirewall(t, n, "PUT", "/rules/"+ruleID(t, n, from(office)), `{"port": "22", "protocol": "tcp", "source": "2001:db8::7"}`)
		if status != 409 || !strings.Contains(body, "deny 22") {
			t.Errorf("limit SSH to an IPv6 address behind deny 22 = %d %s, want 409 naming it", status, body)
		}
		if after := sh(t, n, "ufw show added"); after != before {
			t.Errorf("the refused edit changed ufw's rules from\n%s\nto\n%s", before, after)
		}
	})
}

// What ufw does with each kind of edit, on and off.
func TestUfwTakesEveryEditTheAPIMakes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		for _, state := range []string{"--force enable", "disable"} {
			sh(t, n, "ufw "+state)
			for _, c := range []struct{ rules, old, body, want string }{
				// The two overlap.
				{"allow 9000 comment 'a'", "allow 9000", `{"port": "9000", "protocol": "tcp", "note": "a"}`, "ufw allow 9000/tcp comment 'a'"},
				{"allow 9000/tcp", "allow 9000/tcp", `{"port": "8999:9001", "protocol": "tcp"}`, "ufw allow 8999:9001/tcp"},
				// A range of both protocols is two rules.
				{"allow 9000:9001/tcp", "allow 9000:9001/tcp", `{"port": "9000:9001", "protocol": "both", "note": "r"}`, "ufw allow 9000:9001/udp comment 'r'\nufw allow 9000:9001/tcp comment 'r'"},
				{"allow 9000/udp", "allow 9000/udp", `{"port": "9000:9001", "protocol": "both"}`, "ufw allow 9000:9001/udp\nufw allow 9000:9001/tcp"},
				// To and from IPv6.
				{"allow 9000/tcp", "allow 9000/tcp", `{"port": "9000", "protocol": "tcp", "source": "2001:db8::/32"}`, "ufw allow from 2001:db8::/32 to any port 9000 proto tcp"},
				{"allow from 2001:db8::/32 to any port 9000 proto tcp", "allow from 2001:db8::/32 to any port 9000 proto tcp", `{"port": "9000", "protocol": "udp"}`, "ufw allow 9000/udp"},
				{"allow from 10.0.0.0/8 to any port 9000", "allow from 10.0.0.0/8 to any port 9000", `{"port": "9000", "protocol": "both"}`, "ufw allow 9000"},
			} {
				sh(t, n, "ufw "+c.rules)
				editRule(t, n, c.old, c.body)
				if got := sh(t, n, "ufw show added | grep -e 9000 -e 9001"); got != c.want {
					t.Errorf("after ufw %s, editing %q to %s left\n%s\nwant\n%s", state, c.old, c.body, got, c.want)
				}
				for _, r := range readFirewall(t, n).Rules {
					if strings.Contains(r.Text, "900") {
						changeFirewall(t, n, "DELETE", "/rules/"+r.ID, "")
					}
				}
			}
		}

		// A rule for both IPv4 and IPv6 keeps its place in each.
		sh(t, n, "ufw --force enable; ufw allow 9000/tcp; ufw deny 9001; ufw allow from 2001:db8::1 to any port 9002")
		editRule(t, n, "allow 9000/tcp", `{"port": "9001", "protocol": "tcp"}`)
		if got := sh(t, n, "ufw status numbered | sed -n 's/^\\[ *[0-9]*\\] \\(900[0-9].*[^ ]\\) *$/\\1/p' | tr -s ' '"); got != "9001/tcp ALLOW IN Anywhere\n9001 DENY IN Anywhere\n9001/tcp (v6) ALLOW IN Anywhere (v6)\n9001 (v6) DENY IN Anywhere (v6)\n9002 ALLOW IN 2001:db8::1" {
			t.Errorf("with 9000/tcp edited to 9001/tcp ahead of deny 9001 ufw has\n%s\nwant it ahead for IPv4 and IPv6", got)
		}
	})
}

// The root helper is what runs as root, so it doesn't count on the service
// having checked anything, and its processes change the Firewall in turn.
func TestTheRootHelperRefusesWhatTheServiceMustAndChangesInTurn(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		before := sh(t, n, "ufw show added")
		required := ruleID(t, n, "allow 443/tcp")
		for request, why := range map[string]string{
			`{"do": "close", "close": "` + required + `"}`:                                                                   "Required port",
			`{"do": "close", "close": "443"}`:                                                                                "no longer",
			`{"do": "open", "open": {"port": "9000; id", "protocol": "tcp"}}`:                                                "port must be",
			`{"do": "open", "open": {"port": "9000", "protocol": "tcp", "source": "any port 22"}}`:                           "source must be",
			`{"do": "open", "open": {"port": "9000", "protocol": "tcp", "note": "pantalan"}}`:                                "Pantalan's own",
			`{"do": "edit", "edit": "` + required + `", "open": {"port": "443", "protocol": "tcp", "source": "10.0.0.0/8"}}`: "Required port",
			`{"do": "edit", "edit": "443", "open": {"port": "9000", "protocol": "tcp"}}`:                                     "no longer",
			`{"do": "edit", "edit": "` + required + `", "open": {"port": "443", "protocol": "tcp", "note": "a'b"}}`:          "note",
			`{"do": "edit", "edit": "` + required + `"}`:                                                                     "can't do",
			`{"do": "open"}`:  "can't do",
			`{"do": "reset"}`: "can't do",
		} {
			out := shEnv(t, n, `runuser -u pantalan -- python3 -c '
import os, socket
s = socket.socket(socket.AF_UNIX)
s.connect("`+firewallSocket+`")
s.sendall(os.environ["REQUEST"].encode())
print(s.makefile().read())'`, "REQUEST="+request)
			var answer struct{ Error string }
			if err := json.Unmarshal([]byte(out), &answer); err != nil || !strings.Contains(answer.Error, why) {
				t.Errorf("the root helper answered %s with %s, want an error saying %q", request, out, why)
			}
		}
		if status, body := changeFirewall(t, n, "DELETE", "/rules/"+required, ""); status != 409 {
			t.Errorf("close 443 through the API = %d %s, want 409", status, body)
		}
		if after := sh(t, n, "ufw show added"); after != before {
			t.Errorf("the refused requests changed ufw's rules from\n%s\nto\n%s", before, after)
		}

		// Each request is a process of its own.
		openPort(t, n, `{"port": "9000", "protocol": "tcp"}`)
		out := shEnv(t, n, `tok=$(sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env)
			for i in 1 2 3 4; do
				curl -ksS -o /dev/null -w '%{http_code}\n' -X DELETE -H "Authorization: Bearer $tok" "https://127.0.0.1:8443/api/v1/nodes/node/firewall/rules/$ID" &
			done | sort; wait`, "ID="+ruleID(t, n, "allow 9000/tcp"))
		if out != "204\n404\n404\n404" {
			t.Errorf("closing one rule four times at once = %q, want it closed once and gone for the rest", out)
		}

		// While anything else holds the lock, the installer included.
		out = shEnv(t, n, `tok=$(sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env)
			flock /run/pantalan-firewall.lock sh -c 'touch /run/held; sleep 3; ufw show added | grep -c 9005' >/run/seen &
			until [ -e /run/held ]; do sleep 0.1; done
			curl -ksS -o /dev/null -w '%{http_code} ' --data-binary '{"port": "9005", "protocol": "tcp"}' -H "Authorization: Bearer $tok" https://127.0.0.1:8443/api/v1/nodes/node/firewall/rules
			wait; cat /run/seen; ufw show added | grep -c 9005`)
		if out != "204 0\n1" {
			t.Errorf("opening a port while the lock was held = %q, want it opened (204), but only once the lock was let go", out)
		}

		// The installer waits for it in turn.
		sh(t, n, `systemd-run --quiet flock /run/pantalan-firewall.lock sh -c '
			touch /run/held-again
			for i in $(seq 1200); do
				for p in /proc/[0-9]*/cmdline; do
					case "$(tr "\0" " " <"$p" 2>/dev/null)" in "flock -w "*) touch /run/installer-waited; exit ;; esac
				done
				sleep 0.1
			done'
			for i in $(seq 50); do [ -e /run/held-again ] && exit 0; sleep 0.1; done; exit 1`)
		if r := (installer{}).run(t, n); r.Code != 0 {
			t.Fatalf("running the installer again exited %d", r.Code)
		}
		sh(t, n, "test -e /run/installer-waited")
	})
}
