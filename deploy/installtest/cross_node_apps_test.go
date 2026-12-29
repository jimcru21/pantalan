//go:build installtest

package installtest

import (
	"encoding/json"
	"fmt"
	"net/http"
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
		repo := makePrivateProbeRepo(t, a)
		project := func(name string) string {
			t.Helper()
			var p struct{ ID string }
			mustJSON(t, a.api(t, "POST", "/api/v1/projects", fmt.Sprintf(`{"name":%q}`, name)), &p)
			return p.ID
		}
		deploy := func(project, node, name string, env map[string]string) (string, string) {
			t.Helper()
			var app, dep struct{ ID string }
			if env == nil {
				env = map[string]string{}
			}
			env["MARK"] = name
			body, _ := json.Marshal(map[string]any{"project_id": project, "node_id": node, "name": name, "repo_url": repo, "port": 8080, "env": env})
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
		database := func(node, name, engine, version, user string) (id, url string) {
			t.Helper()
			var db struct {
				ID     string
				NodeID string `json:"node_id"`
				State  string
				Error  string
			}
			password := "FixturePassword123"
			if user == "writer" {
				password = "OtherFixture456"
			}
			body := fmt.Sprintf(`{"project_id":%q,"node_id":%q,"name":%q,"engine":%q,"version":%q,"username":%q,"database_name":%q,"password":%q}`, shared, node, name, engine, version, user, user, password)
			mustJSON(t, a.api(t, "POST", "/api/v1/databases", body), &db)
			if db.NodeID != node || db.ID == "" {
				t.Fatalf("Database %s creation = %+v, want assigned to %s", name, db, node)
			}
			path := "/api/v1/databases/" + db.ID
			for deadline := time.Now().Add(3 * time.Minute); db.State != "running"; time.Sleep(time.Second) {
				mustJSON(t, a.api(t, "GET", path, ""), &db)
				if db.State == "failed" || time.Now().After(deadline) {
					t.Fatalf("Database %s = %s: %s", name, db.State, db.Error)
				}
			}
			if engine == "mariadb" {
				return db.ID, ""
			}
			var connection struct{ URL string }
			mustJSON(t, a.api(t, "GET", path+"/connection", ""), &connection)
			if want := "postgresql://fixture:FixturePassword123@" + name + ":5432/fixture"; connection.URL != want {
				t.Fatalf("Database %s Connection URL = %q, want %q", name, connection.URL, want)
			}
			return db.ID, connection.URL
		}
		remoteDB, dbURL := database(remote, "remote-db", "postgresql", "17", "fixture")
		localDB, localURL := database("node", "local-db", "postgresql", "17", "fixture")
		localMariaDB, _ := database("node", "local-maria", "mariadb", "11.8", "shop")
		_, client := deploy(shared, "node", "client", map[string]string{"DATABASE_URL": dbURL, "LOCAL_DATABASE_URL": localURL})
		_, local := deploy(shared, "node", "local", nil)
		remoteApp, server := deploy(shared, remote, "remote", nil)
		isolated := project("Isolated")
		outsiderApp, outsider := deploy(isolated, "node", "outsider", map[string]string{"DATABASE_URL": dbURL})
		if client == "" || local == "" || server == "" || outsider == "" {
			t.Fatal("a live App is missing from its assigned Node")
		}
		request := func(n Node, container, host string) Result {
			return n.Run(t, Cmd{Script: `docker exec "$CTR" /busybox wget -T 2 -qO- "http://$HOST:8080/"`, Env: []string{"CTR=" + container, "HOST=" + host}})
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
		query := func(container, urlEnv, address string) Result {
			return a.Run(t, Cmd{
				Script: `docker exec -e PGCONNECT_TIMEOUT=2 -e PGHOSTADDR="$ADDRESS" "$CTR" sh -ec 'exec psql -XAt -w "$(printenv "$1")" -c "select current_database()"' sh "$URL_ENV"`,
				Env:    []string{"CTR=" + container, "URL_ENV=" + urlEnv, "ADDRESS=" + address},
			})
		}
		waitDatabase := func(container, urlEnv string, reachable bool) {
			t.Helper()
			for deadline := time.Now().Add(35 * time.Second); ; time.Sleep(time.Second) {
				got := query(container, urlEnv, "")
				if (reachable && got.Code == 0 && strings.TrimSpace(got.Stdout) == "fixture") ||
					(!reachable && got.Code != 0) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("Database query via %s = exit %d %q, want reachable=%v", urlEnv, got.Code, got.Output(), reachable)
				}
			}
		}
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")
		waitRequest(a, client, "local", "local")
		waitDatabase(client, "DATABASE_URL", true)
		waitDatabase(client, "LOCAL_DATABASE_URL", true)

		// Desired placement stays unchanged while Docker loses its helpers.
		sh(t, a, "docker rm -f $(docker ps -q --filter label=dev.pantalan.private-relay)")
		sh(t, b, `relay=$(docker ps -q --filter label=dev.pantalan.private-relay --filter name=-client)
			docker network disconnect pantalan-`+shared+` "$relay"`)
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")
		waitDatabase(client, "DATABASE_URL", true)

		var unstarted struct{ ID string }
		body := fmt.Sprintf(`{"project_id":%q,"node_id":"node","name":"unstarted","repo_url":%q,"port":8080}`, shared, repo)
		mustJSON(t, a.api(t, "POST", "/api/v1/apps", body), &unstarted)
		// Docker and the Node agent still respond, but a new private stream
		// can no longer reach the mounted socket.
		sh(t, b, "rm /var/lib/pantalan-agent/private-relay/socket/stream.sock")
		var refusal struct{ Error string }
		movePath := "/api/v1/apps/" + unstarted.ID + "/move"
		mustJSON(t, a.api(t, "POST", movePath, fmt.Sprintf(`{"node_id":%q}`, remote)), &refusal)
		if !strings.Contains(refusal.Error, "verify the private path") {
			t.Fatalf("move with broken private path = %q, want a private connectivity refusal", refusal.Error)
		}
		sh(t, b, "systemctl restart pantalan-agent.service")
		waitRequest(b, server, "client", "client")
		a.api(t, "DELETE", "/api/v1/apps/"+unstarted.ID, "")
		dbIP := sh(t, a, "docker exec "+client+` /busybox ping -c 1 -W 1 remote-db | sed -n '1s/.*(\([0-9.]*\)).*/\1/p'`)
		if _, err := netip.ParseAddr(dbIP); err != nil {
			t.Fatalf("can't find the address presented to the App for remote-db: %q", dbIP)
		}
		for _, address := range []string{"", dbIP, b.Addr()} {
			if got := query(outsider, "DATABASE_URL", address); got.Code == 0 {
				t.Errorf("a different Project queried the Database at %q: %q", address, got.Stdout)
			}
		}
		// Open once before adding the second MariaDB. Its creation must
		// replace the existing tool without changing the Dashboard link.
		pma := openFixturePhpMyAdmin(t, a, shared, localMariaDB)
		pma.check(t, 100, "shop")
		remoteMariaDB, _ := database(remote, "remote-maria", "mariadb", "11.8", "writer")
		pma.checkRedirect(t, remoteMariaDB)
		pma.check(t, 100, "shop", "writer")
		// The first scheduled Backup can overlap password rotation.
		for deadline := time.Now().Add(35 * time.Second); ; time.Sleep(time.Second) {
			out := a.api(t, "POST", "/api/v1/databases/"+remoteMariaDB+"/password", `{"password":"ChangedPassword456"}`)
			if out == "" {
				break
			}
			var refusal struct{ Error string }
			if json.Unmarshal([]byte(out), &refusal) != nil ||
				refusal.Error != "conflict: a Backup of this Database is running; wait for it to end" ||
				time.Now().After(deadline) {
				t.Fatalf("rekey remote MariaDB: %s", out)
			}
		}
		pma.check(t, 100, "shop", "writer")
		pma.setLimit(t, 128)
		pma.check(t, 128, "shop", "writer")
		pma.checkIsolation(t, client, outsider, isolated)
		for _, target := range []struct {
			n  Node
			id string
		}{{a, localDB}, {b, remoteDB}, {a, localMariaDB}, {b, remoteMariaDB}} {
			if ports := sh(t, target.n, "docker port pantalan-db-"+target.id); ports != "" {
				t.Errorf("Database has published ports: %s", ports)
			}
		}
		ip := sh(t, a, "docker exec "+client+` /busybox ping -c 1 -W 1 remote | sed -n '1s/.*(\([0-9.]*\)).*/\1/p'`)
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
		waitDatabase(client, "DATABASE_URL", false)
		waitDatabase(client, "LOCAL_DATABASE_URL", true)
		var assignment struct {
			NodeID string `json:"node_id"`
		}
		mustJSON(t, a.api(t, "GET", "/api/v1/databases/"+remoteDB, ""), &assignment)
		if assignment.NodeID != remote {
			t.Errorf("Database assigned to %q during outage, want %q", assignment.NodeID, remote)
		}
		waitRequest(a, client, "localhost", "client")
		if got := public(); got != "remote" {
			t.Errorf("public Domain during the private outage = %q, want remote", got)
		}
		waitRequest(a, client, "local", "local")
		waitRequest(a, outsider, "localhost", "outsider")
		sh(t, b, "iptables -D"+filter)
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")
		waitDatabase(client, "DATABASE_URL", true)
		a.api(t, "DELETE", "/api/v1/databases/"+localMariaDB, "")
		pma.check(t, 128, "writer")
		a.api(t, "DELETE", "/api/v1/databases/"+remoteMariaDB, "")
		pma.checkMissing(t, shared)
		a.api(t, "DELETE", "/api/v1/databases/"+localDB, "")
		waitDatabase(client, "LOCAL_DATABASE_URL", false)
		waitDatabase(client, "DATABASE_URL", true)
		a.api(t, "DELETE", "/api/v1/databases/"+remoteDB, "")
		waitDatabase(client, "DATABASE_URL", false)
		waitRequest(a, client, "remote", "remote")
		waitRequest(a, client, "local", "local")
		waitRequest(b, server, "client", "client")

		isolatedRemote, _ := deploy(isolated, remote, "remote", nil)
		for _, app := range []string{outsiderApp, isolatedRemote} {
			a.api(t, "DELETE", "/api/v1/apps/"+app, "")
		}
		if status, body := api(t, a, "DELETE", "/api/v1/projects/"+isolated); status != http.StatusNoContent {
			t.Fatalf("delete empty Project = %d %s, want 204", status, body)
		}
		for _, node := range []Node{a, b} {
			if networks := sh(t, node, "docker network ls -q --filter label=pantalan.project="+isolated); networks != "" {
				t.Errorf("deleted Project still has networks on %s", node.Addr())
			}
		}
		waitRequest(a, client, "remote", "remote")
		waitRequest(b, server, "client", "client")

		// Moving a stopped App must not publish the candidate as running.
		path := "/api/v1/apps/" + remoteApp
		a.api(t, "POST", path+"/stop", "")
		a.api(t, "POST", path+"/move", `{"node_id":"node"}`)
		var moved struct {
			NodeID            string `json:"node_id"`
			State             string
			DeploymentSummary struct {
				Live struct{ ID, Commit string }
			} `json:"deployment_summary"`
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			mustJSON(t, a.api(t, "GET", path, ""), &moved)
			if moved.NodeID == "node" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("stopped App did not move: %s", a.api(t, "GET", path+"/deployments", ""))
			}
		}
		if moved.State != "stopped" || moved.DeploymentSummary.Live.Commit == "" {
			t.Fatalf("moved App = %+v, want the stopped live revision", moved)
		}
		waitRequest(a, client, "remote", "")
		a.api(t, "POST", path+"/start", "")
		waitRequest(a, client, "remote", "remote")
		movedID := moved.DeploymentSummary.Live.ID
		mustJSON(t, a.api(t, "GET", path, ""), &moved)
		if moved.State != "running" || moved.DeploymentSummary.Live.ID != movedID {
			t.Fatalf("started App = %+v, want the same Deployment running", moved)
		}
	})
}

func makePrivateProbeRepo(t *testing.T, n Node) string {
	t.Helper()
	const repo = "/var/lib/pantalan/private-test"
	sh(t, n, `runuser -u pantalan -- sh -c 'set -e
		git init -q -b main "$0" && cd "$0"
		printf "FROM postgres:17-alpine\nCOPY --from=busybox:1.37-musl /bin/busybox /busybox\nCOPY serve /serve\nENTRYPOINT [\"sh\", \"/serve\"]\n" >Dockerfile
		printf "mkdir -p /www; echo \"\$MARK\" >/www/index.html; exec /busybox httpd -f -p 8080 -h /www\n" >serve
		git add Dockerfile serve && git -c user.name=t -c user.email=t@example.test commit -qm serve' `+repo)
	return repo
}

type fixturePhpMyAdmin struct {
	a       appNode
	project string
}

const fixtureToolSession = "/tmp/cross-node-tool-session"

func openFixturePhpMyAdmin(t *testing.T, a appNode, project, db string) fixturePhpMyAdmin {
	t.Helper()
	r := a.Run(t, Cmd{
		Script: `curl -ksSf -c ` + fixtureToolSession + ` -H 'Content-Type: application/json' --data-binary @- https://127.0.0.1:8443/api/v1/sessions`,
		Stdin:  fmt.Sprintf(`{"username":"alice","password":%q}`, a.adminPassword),
	})
	if r.Code != 0 {
		t.Fatalf("sign in to open phpMyAdmin: %s", r.Output())
	}
	p := fixturePhpMyAdmin{a, project}
	p.setLimit(t, 100)
	p.checkRedirect(t, db)
	return p
}

func (p fixturePhpMyAdmin) setLimit(t *testing.T, mb int) {
	t.Helper()
	var project struct {
		UploadLimitMB int `json:"upload_limit_mb"`
	}
	mustJSON(t, p.a.api(t, "PUT", "/api/v1/projects/"+p.project, fmt.Sprintf(`{"name":"Shared","upload_limit_mb":%d}`, mb)), &project)
	if project.UploadLimitMB != mb {
		t.Fatalf("Project Upload limit = %d, want %d", project.UploadLimitMB, mb)
	}
}

func (p fixturePhpMyAdmin) checkRedirect(t *testing.T, db string) {
	t.Helper()
	got := sh(t, p.a, `curl -ksS -b `+fixtureToolSession+` -o /dev/null -w '%{http_code} %{redirect_url}' https://127.0.0.1:8443/api/v1/databases/`+db+`/admin-tool`)
	if want := "303 https://127.0.0.1:8444/phpmyadmin/" + p.project + "/"; got != want {
		t.Fatalf("Dashboard link for Database %s = %q, want %q", db, got, want)
	}
}

func (p fixturePhpMyAdmin) get(t *testing.T, project, query string) Result {
	t.Helper()
	return p.a.Run(t, Cmd{
		Script: `curl -ksSL --max-time 8 -b ` + fixtureToolSession + ` -w '\n%{http_code}' "$URL"`,
		Env:    []string{"URL=https://127.0.0.1:8444/phpmyadmin/" + project + "/" + query},
	})
}

func (p fixturePhpMyAdmin) check(t *testing.T, mb int, users ...string) {
	t.Helper()
	seen := map[string]bool{}
	for i := range users {
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
			page := p.get(t, p.project, fmt.Sprintf("index.php?route=/&server=%d", i+1))
			if page.Code == 0 && strings.HasSuffix(page.Stdout, "\n200") && !strings.Contains(page.Stdout, "pma_username") {
				for _, user := range users {
					if !seen[user] && strings.Contains(page.Stdout, user+"@") {
						seen[user] = true
						break
					}
				}
			}
			if len(seen) == i+1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("phpMyAdmin server %d didn't log in as a distinct Database user among %v: %.1500s", i+1, users, page.Output())
			}
		}
		page := p.get(t, p.project, fmt.Sprintf("index.php?route=/server/import&server=%d", i+1))
		if want := fmt.Sprintf("Max: %dMiB", mb); page.Code != 0 || !strings.HasSuffix(page.Stdout, "\n200") || !strings.Contains(page.Stdout, want) {
			t.Fatalf("phpMyAdmin server %d import didn't show %q: %.1500s", i+1, want, page.Output())
		}
	}
}

func (p fixturePhpMyAdmin) checkMissing(t *testing.T, project string) {
	t.Helper()
	if got := p.get(t, project, ""); got.Code != 0 || !strings.HasSuffix(got.Stdout, "\n404") {
		t.Errorf("phpMyAdmin for a Project without MariaDB = %.300s, want 404", got.Output())
	}
}

func (p fixturePhpMyAdmin) checkIsolation(t *testing.T, client, outsider, isolated string) {
	t.Helper()
	p.checkMissing(t, isolated)
	ip := sh(t, p.a, `docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' pantalan-phpmyadmin-`+p.project)
	if _, err := netip.ParseAddr(ip); err != nil {
		t.Fatalf("can't find the phpMyAdmin address: %q", ip)
	}
	for _, ctr := range []string{client, outsider} {
		got := p.a.Run(t, Cmd{
			Script: `docker exec "$CTR" /busybox wget -S -T 2 -O- "$URL"`,
			Env:    []string{"CTR=" + ctr, "URL=http://" + ip + "/phpmyadmin/" + p.project + "/"},
		})
		if got.Code == 0 || strings.Contains(got.Output(), "HTTP/") {
			t.Errorf("an App could reach phpMyAdmin directly")
		}
	}
}
