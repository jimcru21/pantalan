//go:build installtest

package installtest

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dustin/go-humanize"
)

// A build on a Build Node, end to end: an App Node adds a bare server as
// its Build Node, then deploys an App from a Dockerfile. The build runs
// in BuildKit on the Build Node and pushes its image to the Build Node's
// registry, which answers on the App Node's loopback, relayed through
// the Node agent's link; the App Node pulls it from there and runs it. A
// second Deployment of the same App pulls fewer bytes and replaces
// nothing, BuildKit and the registry being on their pins. An App on an
// added App Node is pulled there by that Node's own Docker, fewer bytes
// the second time, and that Node can't read another App's image. With
// BuildKit and the registry put on other images, Refresh now brings them back to their pins, and the
// next build still hits BuildKit's cache.

// helloRepo is a git repo on the App Node whose Dockerfile builds a
// small web server, readable by Pantalan's user.
const helloRepo = "/var/lib/pantalan/hello"

func TestABuildRunsOnTheBuildNodeAndItsImageRunsOnTheAppNode(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-13")
		a := installAppNode(t, d)
		b := substrate.Boot(t, d, Bare)
		trustPantalan(t, b, "root", a.publicKey(t), false)
		if log, done := a.addBuildNode(t, b, "root"); done != "ready" || !strings.Contains(log, "==> Running a test build") {
			t.Fatalf("setup ended %q, want ready after a test build", done)
		}
		sh(t, a, `runuser -u pantalan -- sh -c 'set -e
			git init -q -b main "$0" && cd "$0"
			printf "FROM busybox:1.37\nRUN echo built >/built\nCMD [\"httpd\", \"-f\", \"-p\", \"8080\"]\n" >Dockerfile
			git add Dockerfile && git -c user.name=t -c user.email=t@example.test commit -qm hello' `+helloRepo)

		var project, app, dep struct {
			ID string `json:"id"`
		}
		mustJSON(t, a.api(t, "POST", "/api/v1/projects", `{"name":"default"}`), &project)
		body, _ := json.Marshal(map[string]any{"project_id": project.ID, "name": "hello", "repo_url": helloRepo, "port": 8080})
		mustJSON(t, a.api(t, "POST", "/api/v1/apps", string(body)), &app)
		var got deployment
		deployApp := func(appID string) (log string) {
			t.Helper()
			mustJSON(t, a.api(t, "POST", "/api/v1/apps/"+appID+"/deployments", ""), &dep)
			depPath := "/api/v1/apps/" + appID + "/deployments/" + dep.ID
			got.Status = ""
			for deadline := time.Now().Add(10 * time.Minute); got.Status != "live" && got.Status != "failed"; time.Sleep(3 * time.Second) {
				if time.Now().After(deadline) {
					t.Fatalf("the Deployment is still %s after 10 minutes", got.Status)
				}
				mustJSON(t, a.api(t, "GET", depPath, ""), &got)
			}
			log = a.api(t, "GET", depPath+"/log", "")
			t.Logf("the Deployment Log:\n%s", log)
			return log
		}
		deploy := func() (log string) { t.Helper(); return deployApp(app.ID) }
		log := deploy()
		if got.Status != "live" || !strings.Contains(log, "==> building on the Build Node") {
			t.Fatalf("the Deployment ended %s %q, want live, built on the Build Node", got.Status, got.Error)
		}
		if out := sh(t, a, "docker run --rm --entrypoint cat "+got.Image+" /built"); out != "built" {
			t.Errorf("the image on the App Node has /built = %q, want built", out)
		}
		first := pulled(t, log)
		if tags := sh(t, a, "docker image ls --format '{{.Repository}}' | grep -c '^127.0.0.1:5000/' || true"); tags != "0" {
			t.Errorf("the App Node keeps %s images under the registry's name, want none: only pantalan/<app>:<deployment>", tags)
		}
		// Whether BuildKit warns about PANTALAN_ENV_HASH, which this
		// Dockerfile doesn't declare: if so, the Dockerfile hint must say
		// the warning is harmless (#432).
		t.Logf("BuildKit mentions the unused PANTALAN_ENV_HASH in the log: %v", strings.Contains(log, "PANTALAN_ENV_HASH"))
		if names := sh(t, b, "docker ps --format '{{.Names}}' | sort; docker image ls -q 'pantalan/*'"); names != "buildx_buildkit_pantalan-build-node0\npantalan-registry" {
			t.Errorf("on the Build Node: %q, want only BuildKit's and the registry's containers running and no App image", names)
		}
		if out := sh(t, b, "ss -Htln 'sport = :5000' | awk '{print $4}'"); out != "127.0.0.1:5000" {
			t.Errorf("the registry listens on %q on the Build Node, want its loopback only", out)
		}
		if out := sh(t, a, "curl -fsS -o /dev/null -w '%{http_code}' http://127.0.0.1:5000/v2/"); out != "200" {
			t.Errorf("GET /v2/ at the relayed port on the App Node = %q, want 200 from the Build Node's registry", out)
		}
		sh(t, a, `test "$(stat -c '%a %U' /var/lib/pantalan/build-node)" = "700 pantalan"
			test "$(stat -c '%a %U' /var/lib/pantalan/build-node/docker.sock)" = "600 pantalan"`)

		images := func() string {
			t.Helper()
			return sh(t, b, "docker inspect --format '{{.Name}} {{.Config.Image}}' buildx_buildkit_pantalan-build-node0 pantalan-registry")
		}
		t.Logf("on the Build Node, as Docker reports them:\n%s", images())

		log = deploy()
		if got.Status != "live" || strings.Contains(log, "==> bringing BuildKit") {
			t.Errorf("the second Deployment ended %s %q, want live, replacing nothing: both run their pins", got.Status, got.Error)
		}
		if second := pulled(t, log); second >= first {
			t.Errorf("the second pull moved %d B, the first %d B; want fewer, the App Node having the layers", second, first)
		}
		deployOnAnAddedAppNode(t, a, d, deployApp, &got, got.Image)

		// As if Pantalan's pins had moved: BuildKit on an older image, its
		// state kept, and the registry on an image not its pin.
		sh(t, a, `runuser -u pantalan -- sh -c 'set -e
			docker buildx rm --keep-state pantalan-build-node
			docker buildx create --name pantalan-build-node --node pantalan-build-node0 --driver docker-container --driver-opt image=moby/buildkit:v0.35.1 pantalan-build-node-docker
			docker buildx inspect --bootstrap pantalan-build-node >/dev/null'`)
		sh(t, b, `set -e
			image=$(docker inspect --format '{{.Image}}' pantalan-registry)
			docker tag "$image" pantalan-test/zot:old
			docker rm --force pantalan-registry >/dev/null
			docker create --name pantalan-registry --volume pantalan-registry:/var/lib/registry pantalan-test/zot:old >/dev/null`)
		var nodes []struct{ ID, Role string }
		mustJSON(t, a.api(t, "GET", "/api/v1/nodes", ""), &nodes)
		i := slices.IndexFunc(nodes, func(n struct{ ID, Role string }) bool { return n.Role == "build" })
		if i < 0 {
			t.Fatal("GET /api/v1/nodes lists no Build Node")
		}
		nodePath := "/api/v1/nodes/" + nodes[i].ID
		type nodeState struct {
			Refreshing   bool    `json:"refreshing"`
			RefreshedAt  *string `json:"refreshed_at"`
			RefreshError string  `json:"refresh_error"`
		}
		var node nodeState
		if out := a.api(t, "POST", nodePath+"/refresh", ""); json.Unmarshal([]byte(out), &node) != nil || !node.Refreshing {
			t.Fatalf("Refresh now = %s, want the Build Node refreshing", out)
		}
		for deadline := time.Now().Add(5 * time.Minute); node.Refreshing || node.RefreshedAt == nil; time.Sleep(3 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatal("Refresh now hasn't ended after 5 minutes")
			}
			node = nodeState{} // refreshing is left out once false
			mustJSON(t, a.api(t, "GET", nodePath, ""), &node)
		}
		if node.RefreshError != "" {
			t.Errorf("Refresh now failed: %s", node.RefreshError)
		}

		log = deploy()
		if got.Status != "live" || strings.Contains(log, "==> bringing BuildKit") {
			t.Errorf("the Deployment after Refresh now ended %s %q, want live, replacing nothing: Refresh now did", got.Status, got.Error)
		}
		if !regexp.MustCompile(`RUN echo built >/built\n#[0-9]+ CACHED`).MatchString(log) {
			t.Errorf("the build after Refresh now didn't hit BuildKit's cache")
		}
		pins := images()
		t.Logf("on the Build Node after Refresh now:\n%s", pins)
		for _, pin := range []string{buildkitDigest, zotDigest} {
			if !strings.Contains(pins, "@"+pin) {
				t.Errorf("on the Build Node after Refresh now:\n%s\nwant both on their pins", pins)
			}
		}
	})
}

// deployment is a Deployment as the API answers it.
type deployment struct {
	Status, Image, Error string
}

// deployOnAnAddedAppNode deploys an App twice on an App Node added to a,
// with deploy, which leaves how each ended in got. other is another App's
// image, still in the Build Node's registry.
func deployOnAnAddedAppNode(t *testing.T, a appNode, d Distro, deploy func(appID string) string, got *deployment, other string) {
	t.Helper()
	c := substrate.Boot(t, d, Bare)
	trustPantalan(t, c, "root", a.publicKey(t), false)
	if _, done := a.addNode(t, c, "app", "root", ""); done != "ready" {
		t.Fatalf("the App Node's setup ended %q, want ready", done)
	}
	var nodes []struct{ ID, Address string }
	mustJSON(t, a.api(t, "GET", "/api/v1/nodes", ""), &nodes)
	i := slices.IndexFunc(nodes, func(n struct{ ID, Address string }) bool { return n.Address == c.Addr() })
	if i < 0 {
		t.Fatalf("GET /api/v1/nodes lists no App Node at %s", c.Addr())
	}
	// A layer big enough that its pull can be watched from the Node.
	const repo = "/var/lib/pantalan/there"
	sh(t, a, `runuser -u pantalan -- sh -c 'set -e
		git init -q -b main "$0" && cd "$0"
		printf "FROM busybox:1.37\nRUN dd if=/dev/urandom of=/big bs=1M count=200\nCMD [\"httpd\", \"-f\", \"-p\", \"8080\"]\n" >Dockerfile
		git add Dockerfile && git -c user.name=t -c user.email=t@example.test commit -qm there' `+repo)
	var project, app struct {
		ID string `json:"id"`
	}
	mustJSON(t, a.api(t, "POST", "/api/v1/projects", `{"name":"there","node_id":"`+nodes[i].ID+`"}`), &project)
	body, _ := json.Marshal(map[string]any{"project_id": project.ID, "node_id": nodes[i].ID, "name": "there", "repo_url": repo, "port": 8080})
	mustJSON(t, a.api(t, "POST", "/api/v1/apps", string(body)), &app)

	// As the Node agent would, with its secret: once the pull runs, which
	// the registry's version check answering 200 says, ask for the other
	// App's image.
	name, tag, _ := strings.Cut(other, ":")
	sh(t, c, `cat >/root/probe.sh <<'EOF'
conf() { sed -n "s/^$1=//p" /etc/pantalan/agent.conf; }
server=$(conf server) secret=$(conf secret)
ask() { curl -ks -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $secret" "https://$server/node-agent/registry/v2/$1"; }
echo "before $(ask '')"
until [ "$(ask '')" = 200 ]; do sleep 0.05; done
echo "other $(ask '`+name+`/manifests/`+tag+`')"
echo "running $(ask '')"
EOF
		nohup sh /root/probe.sh >/root/probe.log 2>&1 </dev/null &`)
	log := deploy(app.ID)
	if got.Status != "live" || !strings.Contains(log, "==> building on the Build Node") || strings.Contains(log, "==> sending the image") {
		t.Fatalf("the Deployment on the added App Node ended %s %q, want live, built on the Build Node and pulled, not sent", got.Status, got.Error)
	}
	if out := sh(t, c, "cat /root/probe.log"); out != "before 403\nother 403\nrunning 200" {
		t.Errorf("asked with the App Node's secret, the registry answered %q; want nothing before the pull, and another App's image refused while it runs", out)
	}
	if out := sh(t, a, "docker image ls -q "+got.Image); out != "" {
		t.Errorf("Pantalan's Node has the image %s, want it only on the App Node it runs on", out)
	}
	if tags := sh(t, c, "docker image ls --format '{{.Repository}}:{{.Tag}}'"); tags != got.Image {
		t.Errorf("the added App Node has the images %q, want only %s", tags, got.Image)
	}
	first := pulled(t, log)

	log = deploy(app.ID)
	if got.Status != "live" {
		t.Fatalf("the second Deployment on the added App Node ended %s %q, want live", got.Status, got.Error)
	}
	if second := pulled(t, log); second >= first {
		t.Errorf("the second pull on the added App Node moved %d B, the first %d B; want fewer, the Node having the layers", second, first)
	}
	if out := sh(t, c, "ss -Htlnp 'src 127.0.0.1' | grep -c pantalan || true"); out != "0" {
		t.Errorf("the Node agent still listens on %s ports of its loopback, want none once no pull runs", out)
	}
}

// The digests BuildKit and the registry are pinned to in
// internal/build/build_node.go.
const (
	buildkitDigest = "sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c"
	zotDigest      = "sha256:d8e106547699efc16c0267d7ff29efd7b17d93ecfc8c3b4d76437c2a690d9030"
)

// pulled is how many bytes log says the pull from the Build Node's
// registry moved.
func pulled(t *testing.T, log string) uint64 {
	t.Helper()
	m := regexp.MustCompile(`(?m)^==> pulling the image from the Build Node \S+'s registry(?: on the App Node \S+)? took \S+: (.+)$`).FindStringSubmatch(log)
	if m == nil {
		t.Fatal("the Deployment Log doesn't say what the pull from the Build Node's registry moved")
	}
	n, err := humanize.ParseBytes(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustJSON(t *testing.T, body string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
}
