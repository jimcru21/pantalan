//go:build installtest

package installtest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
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
	SSHPorts            []int `json:"ssh_ports"`
	DefaultAllows       bool  `json:"default_allows"`
	PublishedContainers []struct {
		Name  string
		Ports []struct {
			Port     int
			Protocol string
		}
	} `json:"published_containers"`
	ContainersError string `json:"containers_error"`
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
		if got := fmt.Sprint(readFirewall(t, n).PublishedContainers); got != "[{dns [{5353 tcp} {5353 udp}]} {only4 [{8082 tcp}]} {only6 [{8083 tcp}]} {published-web [{8081 tcp}]}]" {
			t.Errorf("the API lists the containers %s, want dns, only4, only6 and published-web with their ports\n%s", got, sh(t, n, "docker ps"))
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
