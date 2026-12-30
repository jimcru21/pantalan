//go:build installtest

package installtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/pantalan/pantalan/internal/domain"
)

// Adding a Build Node: a Node with Pantalan installed (the App Node) sets a
// second, fresh server up over SSH, as the Admin's POST /api/v1/nodes
// does, with Pantalan's own key in that server's authorized_keys.

// appNode is a Node with Pantalan installed, and its Admin Token.
type appNode struct {
	Node
	token, adminPassword, fingerprint string
}

func installAppNode(t *testing.T, d Distro) appNode {
	t.Helper()
	n := substrate.Boot(t, d, Bare)
	r := (installer{}).run(t, n, "--admin-user", "alice")
	if r.Code != 0 {
		t.Fatalf("install exited %d", r.Code)
	}
	m := adminTokenLine.FindStringSubmatch(sh(t, n, "cat /etc/pantalan/pantalan.env"))
	if m == nil {
		t.Fatal("the App Node has no Admin Token")
	}
	return appNode{
		Node: n, token: m[1],
		adminPassword: summaryField(t, r.Output(), "admin password"),
		fingerprint:   summaryField(t, r.Output(), "fingerprint"),
	}
}

// api calls the App Node's API with the Admin Token, from the App Node,
// and returns the response body. An empty body sends none: a handler that
// reads no body answers a request still sending one with RST_STREAM
// NO_ERROR after its response, which Debian 12's curl 7.88 fails as exit
// 92 ("Stream error in the HTTP/2 framing layer").
func (a appNode) api(t *testing.T, method, path, body string) string {
	t.Helper()
	data := ""
	if body != "" {
		data = "--data-binary @-"
	}
	r := a.Run(t, Cmd{
		Script: `curl -ksS -X "$METHOD" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' $DATA "https://127.0.0.1:8443$URL_PATH"`,
		Env:    []string{"METHOD=" + method, "TOKEN=" + a.token, "URL_PATH=" + path, "DATA=" + data},
		Stdin:  body,
	})
	if r.Code != 0 {
		t.Fatalf("%s %s: curl exited %d:\n%s", method, path, r.Code, r.Output())
	}
	return r.Stdout
}

// trustPantalan lets user sign in to b with Pantalan's key, creating the
// user (who may sudo without a password when sudo is set) unless it is
// root, and makes sure sshd listens.
func trustPantalan(t *testing.T, b Node, user, key string, sudo bool) {
	t.Helper()
	script := `set -e
		if [ "$U" != root ]; then useradd -m -s /bin/sh "$U"; fi
		home=$(getent passwd "$U" | cut -d: -f6)
		install -d -m 0700 -o "$U" -g "$U" "$home/.ssh"
		printf '%s\n' "$KEY" >"$home/.ssh/authorized_keys"
		chown "$U:$U" "$home/.ssh/authorized_keys"; chmod 0600 "$home/.ssh/authorized_keys"
		if [ -n "$SUDO" ]; then echo "$U ALL=(ALL) NOPASSWD:ALL" >"/etc/sudoers.d/$U"; chmod 0440 "/etc/sudoers.d/$U"; fi
		ss -ltn | grep -q ':22 ' || systemctl start ssh
	`
	sudoEnv := ""
	if sudo {
		sudoEnv = "1"
	}
	if r := b.Run(t, Cmd{Script: script, Env: []string{"U=" + user, "KEY=" + key, "SUDO=" + sudoEnv}}); r.Code != 0 {
		t.Fatalf("let %s sign in with Pantalan's key: exited %d:\n%s", user, r.Code, r.Output())
	}
}

// publicKey is Pantalan's public key, as the Add Build Node form shows it.
func (a appNode) publicKey(t *testing.T) string {
	t.Helper()
	var key struct {
		PublicKey string `json:"public_key"`
	}
	if err := json.Unmarshal([]byte(a.api(t, "GET", "/api/v1/nodes/new", "")), &key); err != nil || !strings.HasPrefix(key.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("GET /api/v1/nodes/new: %v, %q", err, key.PublicKey)
	}
	return key.PublicKey
}

// addBuildNode has a add b as a Build Node, signing in as user, and
// follows the setup's log to its end: the log's text and how it ended.
func (a appNode) addBuildNode(t *testing.T, b Node, user string) (log, done string) {
	t.Helper()
	return a.addNode(t, b, "build", user, "")
}

// addNode has a add b as a Node of role, as addBuildNode does, signing in
// with privateKey, pasted in the form; "" is Pantalan's key.
func (a appNode) addNode(t *testing.T, b Node, role, user, privateKey string) (log, done string) {
	t.Helper()
	var node struct {
		ID string `json:"id"`
	}
	if out := a.api(t, "POST", "/api/v1/nodes", a.addBody(b, role, user, privateKey)); json.Unmarshal([]byte(out), &node) != nil || node.ID == "" {
		t.Fatalf("POST /api/v1/nodes = %s", out)
	}
	r := a.Run(t, Cmd{
		Script:  `curl -ksSN --max-time 900 -H "Authorization: Bearer $TOKEN" "https://127.0.0.1:8443/api/v1/nodes/$ID/setup/stream"`,
		Env:     []string{"TOKEN=" + a.token, "ID=" + node.ID},
		Timeout: 16 * time.Minute,
	})
	var text strings.Builder
	doneNext := false
	for line := range strings.Lines(r.Stdout) {
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "event: done":
			doneNext = true
		case strings.HasPrefix(line, "data: ") && doneNext:
			done = strings.TrimPrefix(line, "data: ")
		case strings.HasPrefix(line, "data: "):
			text.WriteString(strings.TrimPrefix(line, "data: ") + "\n")
		}
	}
	t.Logf("the setup of %s as %s ended %q:\n%s", b.Addr(), user, done, text.String())
	return text.String(), done
}

func (a appNode) addQualificationNode(t *testing.T, d Distro, role string) (Node, string) {
	t.Helper()
	n := substrate.Boot(t, d, Bare)
	trustPantalan(t, n, "root", a.publicKey(t), false)
	if _, state := a.addNode(t, n, role, "root", ""); state != "ready" {
		t.Fatalf("%s Node setup = %q", role, state)
	}
	for _, row := range a.addedNodes(t) {
		if id, ok := row["id"].(string); row["address"] == n.Addr() && ok && id != "" {
			return n, id
		}
	}
	t.Fatalf("missing %s Node registration", role)
	return nil, ""
}

// addBody is POST /api/v1/nodes's body adding b as a Node of role,
// signing in as user with privateKey ("" for Pantalan's key).
func (a appNode) addBody(b Node, role, user, privateKey string) string {
	req := map[string]any{"role": role, "host": b.Addr(), "ssh_port": 22, "ssh_user": user, "agent_address": a.Addr() + ":8443"}
	if privateKey != "" {
		req["private_key"] = privateKey
	}
	body, _ := json.Marshal(req)
	return string(body)
}

// adminKey is a private key of the Admin's own, in OpenSSH form,
// protected by passphrase unless it is "", and its authorized_keys line.
func adminKey(t *testing.T, passphrase string) (private, public string) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(key, "admin@laptop")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(key, "admin@laptop", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block)), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

// addedNodes is how many Nodes besides the App Node a lists.
func (a appNode) addedNodes(t *testing.T) []map[string]any {
	t.Helper()
	var nodes []map[string]any
	out := a.api(t, "GET", "/api/v1/nodes", "")
	if err := json.Unmarshal([]byte(out), &nodes); err != nil || len(nodes) == 0 {
		t.Fatalf("GET /api/v1/nodes = %s: %v", out, err)
	}
	return nodes[1:]
}

// assertBuildNodeReady fails unless b runs the Node agent as Setup left
// it, and a lists it as ready.
func assertBuildNodeReady(t *testing.T, a appNode, b Node, log string) {
	t.Helper()
	fingerprints := sh(t, b, "for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf \"$f\" | cut -d' ' -f2; done")
	found := false
	for fp := range strings.Lines(fingerprints) {
		found = found || strings.Contains(log, "fingerprint is "+strings.TrimSpace(fp)+".")
	}
	if !found {
		t.Errorf("the setup log doesn't name one of the server's host key fingerprints:\n%s", fingerprints)
	}
	sh(t, b, `systemctl is-active pantalan-agent.service
		test "$(stat -c '%a %U' /etc/pantalan/agent.conf)" = "600 root"
		test "$(ps -o user= -p "$(systemctl show -p MainPID --value pantalan-agent.service)")" = root
		docker buildx version`)
	nodes := a.addedNodes(t)
	if len(nodes) != 1 || nodes[0]["address"] != b.Addr() || nodes[0]["host"] == nil {
		t.Errorf("the App Node lists %v, want the Build Node at %s, ready, with its host read through its Node agent", nodes, b.Addr())
	}
}

// assertNoNodeAndNothingAdded fails unless setup failed naming want, left
// no Node, and left b as it was.
func assertNoNodeAndNothingAdded(t *testing.T, a appNode, b Node, before, log, done string, want ...string) {
	t.Helper()
	if done != "failed" {
		t.Errorf("setup ended %q, want failed", done)
	}
	for _, w := range want {
		if !strings.Contains(log, w) {
			t.Errorf("the setup log doesn't say %q", w)
		}
	}
	if nodes := a.addedNodes(t); len(nodes) != 0 {
		t.Errorf("after the failed setup the App Node lists %v, want no added Node", nodes)
	}
	assertUntouched(t, b, before)
}

// serverState is what setup may not change on a server: its users and
// its firewall.
const serverState = `getent passwd; ufw status verbose 2>&1; ls -A /etc/sudoers.d`

func TestAddingABareBuildNodeOverSSHInstallsDockerAndTheNodeAgent(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		a := installAppNode(t, d)
		b := substrate.Boot(t, d, UFW)
		sh(t, b, "ufw allow 22/tcp >/dev/null && ufw --force enable >/dev/null")
		trustPantalan(t, b, "root", a.publicKey(t), false)
		before := sh(t, b, serverState)

		log, done := a.addBuildNode(t, b, "root")

		if done != "ready" {
			t.Fatalf("setup ended %q, want ready", done)
		}
		assertBuildNodeReady(t, a, b, log)
		if after := sh(t, b, serverState); after != before {
			t.Errorf("setup changed the server's users or firewall:\nbefore:\n%s\nafter:\n%s", before, after)
		}
		id := a.addedNodes(t)[0]["id"].(string)
		if got := readSSHReport(t, a, id); got.State != "available" || !slices.Equal(got.Ports, []int{22}) {
			t.Errorf("Build Node SSH status = %+v, want available with SSH on port 22", got)
		}
		runPublishedContainer(t, b)
		onBuild := readFirewallOf(t, a, id)
		wantFirewall(t, onBuild, "on", []apiRule{{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", SSH: true}}, "")
		wantPublishedWeb(t, onBuild)
		if p := onBuild.DockerProtection; p == nil || p.State != domain.DockerProtectionOff {
			t.Fatalf("new Build Node Docker protection = %+v, want Off", p)
		}
		dockerProtection := "/api/v1/nodes/" + id + "/firewall/docker-protection"
		a.api(t, "PUT", dockerProtection, `{"enabled":true}`)
		if p := readFirewallOf(t, a, id).DockerProtection; p == nil || p.State != domain.DockerProtectionActive {
			t.Fatalf("Build Node Docker protection = %+v, want Active", p)
		}
		a.api(t, "PUT", dockerProtection, `{"enabled":false}`)
		if p := readFirewallOf(t, a, id).DockerProtection; p == nil || p.State != domain.DockerProtectionOff {
			t.Fatalf("Build Node Docker protection = %+v, want Off", p)
		}

		// Its Node agent opens, edits and closes ports there.
		rules := "/api/v1/nodes/" + id + "/firewall/rules"
		if out := a.api(t, "POST", rules, `{"port": "9000", "protocol": "tcp", "source": "10.0.0.0/8", "note": "lan"}`); out != "" {
			t.Errorf("open a port on the Build Node = %s, want no body", out)
		}
		opened := readFirewallOf(t, a, id).Rules
		if len(opened) != 2 || opened[1].Text != "allow from 10.0.0.0/8 to any port 9000 proto tcp" || opened[1].Note != "lan" {
			t.Fatalf("with a port opened the Build Node's rules are %+v", opened)
		}
		a.api(t, "PUT", rules+"/"+opened[1].ID, `{"port": "9001", "protocol": "tcp", "source": "10.0.0.0/8", "note": "lan"}`)
		edited := readFirewallOf(t, a, id).Rules
		if len(edited) != 2 || edited[1].Text != "allow from 10.0.0.0/8 to any port 9001 proto tcp" || edited[1].Note != "lan" {
			t.Fatalf("with the rule edited the Build Node's rules are %+v", edited)
		}
		a.api(t, "DELETE", rules+"/"+edited[1].ID, "")
		wantFirewall(t, readFirewallOf(t, a, id), "on", []apiRule{{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", SSH: true}}, "")

		t.Run("removing it", func(t *testing.T) {
			a.api(t, "DELETE", "/api/v1/nodes/"+id, "")

			if nodes := a.addedNodes(t); len(nodes) != 0 {
				t.Errorf("after the removal the App Node lists %v, want no added Node", nodes)
			}
			assertNodeAgentGone(t, b)
			assertDockerStillRuns(t, b)
			if after := sh(t, b, serverState); after != before {
				t.Errorf("the removal changed the server's users or firewall:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})

		t.Run("adding it as an App Node reads its Required ports", func(t *testing.T) {
			if _, done := a.addNode(t, b, "app", "root", ""); done != "ready" {
				t.Fatalf("setup ended %q, want ready", done)
			}
			sh(t, b, `ufw allow 443/tcp
				ufw allow from 10.0.0.0/8 to any port 9000 proto tcp comment 'office only'
				ufw deny 3306/tcp
				ufw disable`)
			id := a.addedNodes(t)[0]["id"].(string)
			if got := readSSHReport(t, a, id); got.State != "available" || !slices.Equal(got.Ports, []int{22}) {
				t.Errorf("App Node SSH status = %+v, want available with SSH on port 22", got)
			}
			onApp := readFirewallOf(t, a, id)
			wantPublishedWeb(t, onApp)
			wantFirewall(t, onApp, "off", []apiRule{
				{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", SSH: true},
				{Text: "allow 443/tcp", Port: "443", Protocol: "tcp", Required: true},
				{Text: "allow from 10.0.0.0/8 to any port 9000 proto tcp", Port: "9000", Protocol: "tcp", Source: "10.0.0.0/8", Note: "office only"},
				{Text: "deny 3306/tcp"},
			}, "80 closed, 443 open")

			// Turned on from here, with what is missing opened.
			a.api(t, "PUT", "/api/v1/nodes/"+id+"/firewall", `{"on": true}`)
			wantFirewall(t, readFirewallOf(t, a, id), "on", []apiRule{
				{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", SSH: true},
				{Text: "allow 443/tcp", Port: "443", Protocol: "tcp", Required: true},
				{Text: "allow from 10.0.0.0/8 to any port 9000 proto tcp", Port: "9000", Protocol: "tcp", Source: "10.0.0.0/8", Note: "office only"},
				{Text: "deny 3306/tcp"},
				{Text: "allow 80/tcp", Port: "80", Protocol: "tcp", Note: "pantalan", Required: true},
			}, "80 open, 443 open")
			if got := ufwStatus(t, b); got != "active" {
				t.Errorf("turned on, the App Node's ufw is %s", got)
			}
			assertSSHFromOutside(t, b, 22)
		})
	})
}

// wantFirewall fails unless fw is in state, has rules, whatever their
// identifiers, and the Required ports spelled as "80 closed, 443 open",
// with SSH found on port 22.
func wantFirewall(t *testing.T, fw apiFirewall, state string, rules []apiRule, required string) {
	t.Helper()
	for i := range fw.Rules {
		fw.Rules[i].ID = ""
	}
	var ports []string
	for _, p := range fw.RequiredPorts {
		is := " closed"
		if p.Open {
			is = " open"
		}
		ports = append(ports, strconv.Itoa(p.Port)+is)
	}
	if got := strings.Join(ports, ", "); fw.State != state || !slices.Equal(fw.Rules, rules) || got != required || !slices.Equal(fw.SSHPorts, []int{22}) {
		t.Errorf("the Firewall is %+v, want %s, the rules %+v, the Required ports %q and SSH on 22", fw, state, rules, required)
	}
}

// wantPublishedWeb fails unless fw lists only runPublishedContainer's
// container.
func wantPublishedWeb(t *testing.T, fw apiFirewall) {
	t.Helper()
	got := fw.PublishedContainers
	if len(got) != 1 || got[0].Name != "published-web" ||
		!slices.Contains(got[0].Ports, domain.PublishedPort{Address: "0.0.0.0", Port: 8081, Protocol: "tcp", ContainerPort: 80}) || fw.ContainersError != "" {
		t.Errorf("the Firewall lists %+v (error %q), want published-web on 8081", got, fw.ContainersError)
	}
}

// assertNodeAgentGone waits until the Node agent has taken itself off b:
// its service stopped and gone, its binary and file removed.
func assertNodeAgentGone(t *testing.T, b Node) {
	t.Helper()
	const gone = `! systemctl is-active -q pantalan-agent.service
		test -z "$(systemctl list-unit-files --no-legend pantalan-agent.service)"
		test ! -e /usr/local/bin/pantalan
		test ! -e /etc/pantalan/agent.conf`
	for deadline := time.Now().Add(time.Minute); b.Run(t, Cmd{Script: gone}).Code != 0; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("a minute after the removal the Node agent is still on the server:\n%s",
				b.Run(t, Cmd{Script: "systemctl status pantalan-agent.service; ls -l /usr/local/bin/pantalan /etc/pantalan"}).Output())
		}
	}
}

func TestAddingABuildNodeKeepsItsDockerAndSignsInWithSudo(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		a := installAppNode(t, d)
		key := a.publicKey(t)
		// Refused servers first: they leave no Node, so a second can follow.
		t.Run("docker.io", func(t *testing.T) {
			b := substrate.Boot(t, d, DockerConflictDockerIO)
			trustPantalan(t, b, "root", key, false)
			before := hostState(t, b)
			log, done := a.addBuildNode(t, b, "root")
			assertNoNodeAndNothingAdded(t, a, b, before, log, done,
				"==> Setup failed while checking the server and applying the installer's Docker rules: docker.io is installed.")
		})
		t.Run("podman", func(t *testing.T) {
			b := substrate.Boot(t, d, DockerConflictPodman)
			trustPantalan(t, b, "root", key, false)
			before := hostState(t, b)
			log, done := a.addBuildNode(t, b, "root")
			assertNoNodeAndNothingAdded(t, a, b, before, log, done,
				"==> Setup failed while checking the server and applying the installer's Docker rules: podman-docker is installed.")
		})
		// No snap Docker here: snapd can't run in these containers. The
		// installer's VM path TestVMSnapDockerAbortsAndIsLeftAlone refuses a
		// real one, and setup runs the installer's own prepare_node, whose
		// snap rule the unit table TestOnlyAnAnsweringDockerCE28OrNewerIsUsedAsItIs
		// covers.
		t.Run("docker-ce older than 28", func(t *testing.T) {
			onlyOn(t, d, "debian-12", "ubuntu-24.04")
			b := substrate.Boot(t, d, DockerConflictOldDockerCE)
			trustPantalan(t, b, "root", key, false)
			before := hostState(t, b)
			log, done := a.addBuildNode(t, b, "root")
			assertNoNodeAndNothingAdded(t, a, b, before, log, done, "is installed, and Pantalan needs 28 or newer")
		})
		t.Run("a user without sudo", func(t *testing.T) {
			b := substrate.Boot(t, d, Bare)
			trustPantalan(t, b, "bob", key, false)
			before := hostState(t, b)
			log, done := a.addBuildNode(t, b, "bob")
			assertNoNodeAndNothingAdded(t, a, b, before, log, done, "bob is neither root nor can sudo without a password")
		})
		t.Run("Docker CE 28 or newer, through sudo", func(t *testing.T) {
			b := substrate.Boot(t, d, DockerOK)
			const docker = "dpkg-query -W docker-ce docker-ce-cli containerd.io; docker version --format '{{.Server.Version}}'"
			trustPantalan(t, b, "carol", key, true)
			before := sh(t, b, docker)
			log, done := a.addBuildNode(t, b, "carol")
			if done != "ready" {
				t.Fatalf("setup ended %q, want ready", done)
			}
			assertBuildNodeReady(t, a, b, log)
			if after := sh(t, b, docker); after != before {
				t.Errorf("setup changed the server's Docker:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			id := a.addedNodes(t)[0]["id"].(string)
			wantFirewall(t, readFirewallOf(t, a, id), "not_installed", nil, "")

			// Turning it on installs ufw there.
			a.api(t, "PUT", "/api/v1/nodes/"+id+"/firewall", `{"on": true}`)
			wantFirewall(t, readFirewallOf(t, a, id), "on",
				[]apiRule{{Text: "allow 22/tcp", Port: "22", Protocol: "tcp", Note: "pantalan-ssh", SSH: true}}, "")
			if got := ufwStatus(t, b); got != "active" {
				t.Errorf("turned on, the Build Node's ufw is %s", got)
			}
			assertSSHFromOutside(t, b, 22)
			a.api(t, "PUT", "/api/v1/nodes/"+id+"/firewall", `{"on": false}`)
			if got := ufwStatus(t, b); got != "inactive" {
				t.Errorf("turned off, the Build Node's ufw is %s", got)
			}
		})
	})
}

func TestAddingABuildNodeWithAPastedPrivateKeyKeepsNoCopyOfIt(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-13")
		a := installAppNode(t, d)
		b := substrate.Boot(t, d, Bare)
		key, public := adminKey(t, "")
		trustPantalan(t, b, "root", public, false) // the server trusts the Admin's key, not Pantalan's

		withPassphrase, _ := adminKey(t, "correct horse")
		for name, refused := range map[string]struct{ key, want string }{
			"a key with a passphrase": {withPassphrase, "protected by a passphrase"},
			"a public key":            {public, "isn't an SSH private key"},
		} {
			out := a.api(t, "POST", "/api/v1/nodes", a.addBody(b, "build", "root", refused.key))
			if !strings.Contains(out, `"field":"private_key"`) || !strings.Contains(out, refused.want) {
				t.Errorf("POST /api/v1/nodes with %s = %s, want it refused saying %q", name, out, refused.want)
			}
		}
		if nodes := a.addedNodes(t); len(nodes) != 0 {
			t.Fatalf("after the refused keys the App Node lists %v, want no added Node", nodes)
		}

		log, done := a.addNode(t, b, "build", "root", key)

		if done != "ready" {
			t.Fatalf("setup with a pasted key ended %q, want ready", done)
		}
		assertBuildNodeReady(t, a, b, log)
		// Every line of the key but its armour: none may be on the App Node.
		var secret []string
		for line := range strings.Lines(key) {
			if !strings.HasPrefix(line, "-----") {
				secret = append(secret, strings.TrimSpace(line))
			}
		}
		r := a.Run(t, Cmd{
			Script: `cat >/root/pasted-key-lines
				found=$(grep -rlF -f /root/pasted-key-lines /var/lib/pantalan /etc/pantalan)
				journal=$(journalctl --no-pager | grep -cF -f /root/pasted-key-lines)
				rm -f /root/pasted-key-lines
				echo "files: $found"; echo "journal lines: $journal"
				[ -z "$found" ] && [ "$journal" = 0 ]`,
			Stdin: strings.Join(secret, "\n") + "\n",
		})
		if r.Code != 0 {
			t.Errorf("the App Node kept the pasted key:\n%s", r.Output())
		}
	})
}
