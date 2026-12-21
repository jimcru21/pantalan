//go:build installtest

package installtest

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestAppsSharePrivateNamesAcrossTwoAppNodes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-13")
		a := installAppNode(t, d)
		b := substrate.Boot(t, d, Bare)
		trustPantalan(t, b, "root", a.publicKey(t), false)
		if _, done := a.addNode(t, b, "app", "root", ""); done != "ready" {
			t.Fatalf("added App Node setup = %q, want ready", done)
		}
		var nodes []struct{ ID, Address string }
		mustJSON(t, a.api(t, "GET", "/api/v1/nodes", ""), &nodes)
		var remote string
		for _, n := range nodes {
			if n.Address == b.Addr() {
				remote = n.ID
			}
		}
		if remote == "" {
			t.Fatal("added App Node absent from GET /api/v1/nodes")
		}
		const listeners = `ss -Htln | awk '$4 !~ /^127[.]0[.]0[.]1:/ {print $4}' | sort -u`
		aPorts, bPorts := sh(t, a, listeners), sh(t, b, listeners)
		const repo = "/var/lib/pantalan/private-test"
		sh(t, a, `runuser -u pantalan -- sh -c 'set -e
			git init -q -b main "$0" && cd "$0"
			printf "FROM busybox:1.37\nCOPY serve /serve\nCMD [\"sh\", \"/serve\"]\n" >Dockerfile
			printf "mkdir -p /www; echo \"\$MARK\" >/www/index.html; exec httpd -f -p 8080 -h /www\n" >serve
			git add Dockerfile serve && git -c user.name=t -c user.email=t@example.test commit -qm serve' `+repo)
		project := func(name string) string {
			t.Helper()
			var p struct{ ID string }
			mustJSON(t, a.api(t, "POST", "/api/v1/projects", fmt.Sprintf(`{"name":%q}`, name)), &p)
			return p.ID
		}
		deploy := func(project, node, name string) (string, string) {
			t.Helper()
			var app, dep struct{ ID string }
			body, _ := json.Marshal(map[string]any{"project_id": project, "node_id": node, "name": name, "repo_url": repo, "port": 8080, "env": map[string]string{"MARK": name}})
			mustJSON(t, a.api(t, "POST", "/api/v1/apps", string(body)), &app)
			if app.ID == "" {
				t.Fatalf("no ID creating %s on %s", name, node)
			}
			mustJSON(t, a.api(t, "POST", "/api/v1/apps/"+app.ID+"/deployments", ""), &dep)
			path := "/api/v1/apps/" + app.ID + "/deployments/" + dep.ID
			for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
				var state struct{ Status, Error string }
				mustJSON(t, a.api(t, "GET", path, ""), &state)
				if state.Status == "live" {
					n := Node(a)
					if node == remote {
						n = b
					}
					return app.ID, sh(t, n, "docker ps -q --filter label=pantalan.deployment="+dep.ID)
				}
				if state.Status == "failed" || time.Now().After(deadline) {
					t.Fatalf("%s Deployment = %s: %s\n%s", name, state.Status, state.Error, a.api(t, "GET", path+"/log", ""))
				}
			}
		}
		shared := project("Shared")
		_, client := deploy(shared, "node", "client")
		_, local := deploy(shared, "node", "local")
		remoteApp, server := deploy(shared, remote, "remote")
		_, outsider := deploy(project("Isolated"), "node", "outsider")
		if client == "" || local == "" || server == "" || outsider == "" {
			t.Fatal("a live App is missing from its assigned Node")
		}
		request := func(n Node, container, host string) Result {
			return n.Run(t, Cmd{Script: `docker exec "$CTR" wget -T 2 -qO- "http://$HOST:8080/"`, Env: []string{"CTR=" + container, "HOST=" + host}})
		}
		waitRequest := func(n Node, container, host, want string) {
			t.Helper()
			for deadline := time.Now().Add(35 * time.Second); ; time.Sleep(time.Second) {
				got := request(n, container, host)
				if (want == "" && got.Code != 0) || (got.Code == 0 && strings.TrimSpace(got.Stdout) == want) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("private request to %s = exit %d %q, want %q (empty means refused)", host, got.Code, got.Output(), want)
				}
			}
		}
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")
		waitRequest(a, client, "local", "local")
		ip := sh(t, a, "docker exec "+client+` ping -c 1 -W 1 remote | sed -n '1s/.*(\([0-9.]*\)).*/\1/p'`)
		if _, err := netip.ParseAddr(ip); err != nil {
			t.Fatalf("can't find the address presented to the App for remote: %q", ip)
		}
		for _, endpoint := range []string{"remote", ip} {
			if got := request(a, outsider, endpoint); got.Code == 0 {
				t.Errorf("different Project could reach %s: %q", endpoint, got.Stdout)
			}
		}
		if after := sh(t, a, listeners); after != aPorts {
			t.Errorf("Dashboard Node listeners changed:\nbefore: %q\nafter: %q", aPorts, after)
		}
		if after := sh(t, b, listeners); after != bPorts {
			t.Errorf("added App Node listeners changed:\nbefore: %q\nafter: %q", bPorts, after)
		}
		a.api(t, "POST", "/api/v1/apps/"+remoteApp+"/domains", `{"hostname":"remote.example.test","certificate_authority":"none"}`)
		public := func() string {
			return sh(t, a, `curl --noproxy '*' -fsS --max-time 4 -H 'Host: remote.example.test' http://`+b.Addr())
		}
		if got := public(); got != "remote" {
			t.Fatalf("public Domain = %q, want remote", got)
		}
		// Interrupt only the existing outbound agent path. The destination
		// proxy and App can still serve the Domain through the entire outage.
		filter := " OUTPUT -p tcp -d " + a.Addr() + " --dport 8443 -j REJECT --reject-with tcp-reset"
		sh(t, b, "iptables -I"+filter)
		waitRequest(b, server, "client", "")
		waitRequest(a, client, "remote", "")
		if got := public(); got != "remote" {
			t.Errorf("public Domain during the private outage = %q, want remote", got)
		}
		waitRequest(a, client, "local", "local")
		waitRequest(a, outsider, "localhost", "outsider")
		sh(t, b, "iptables -D"+filter)
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")
	})
}
