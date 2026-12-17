package httpapi_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The Build Node's registry listens on its loopback only. Pantalan
// relays it, through the Build Node's Node agent's link, on a loopback
// port of its own Node, where the App Node's Docker pulls from it
// (ADR 0019).

func TestTheBuildNodesRegistryAnswersOnPantalansNodeThroughTheNodeAgentsLink(t *testing.T) {
	relay := freeLoopbackAddr(t)
	s := newSeam(t, withBuildNodeRegistry(fakeRegistry(t), relay))

	if resp, err := http.Get("http://" + relay + "/v2/"); err == nil {
		resp.Body.Close()
		t.Fatalf("GET /v2/ at %s = %s with no Build Node, want the connection dropped: only the link reaches the registry", relay, resp.Status)
	}
	s.readyBuildNode("build-1")

	resp, err := http.Get("http://" + relay + "/v2/")
	if err != nil {
		t.Fatalf("GET /v2/ at %s: %v", relay, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Docker-Distribution-Api-Version") != "registry/2.0" {
		t.Errorf("GET /v2/ at %s = %s, want 200 from the Build Node's registry", relay, resp.Status)
	}
}

// pullingFromTheRegistry is the line a Deployment logs as Pantalan's
// Node pulls what a build on the Build Node build-1 pushed.
const pullingFromTheRegistry = "==> pulling the image from the Build Node build-1's registry"

func TestABuildOnTheBuildNodeIsPushedToItsRegistryAndPulledByPantalansNodeUnderTheTagUsedToday(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	app := s.createApp("shop")

	id, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	image := "pantalan/" + app + ":" + id
	reqs := s.nodeBuilder.requests()
	if len(reqs) != 1 {
		t.Fatalf("builds on the Build Node = %d, want 1", len(reqs))
	}
	if host, name, _ := strings.Cut(reqs[0].Image, "/"); name != image || !strings.HasPrefix(host, "127.0.0.1:") {
		t.Errorf("the build's image = %q, want %s in the registry Pantalan relays on its Node's loopback", reqs[0].Image, image)
	}
	if pulls := s.runtime.pulls(); !slices.Equal(pulls, []string{reqs[0].Image}) {
		t.Errorf("pulls on Pantalan's Node = %v, want the build's image from the registry", pulls)
	}
	if images := s.runtime.images(); !slices.Equal(images, []string{image}) {
		t.Errorf("images on Pantalan's Node = %v, want only %s, the tag used today", images, image)
	}
	log := s.plainLog(app, id)
	inOrder(t, log, "==> building on the Build Node build-1", "==> the build on the Build Node build-1 moved", pullingFromTheRegistry, "==> using port")
	took := regexp.MustCompile("(?m)^" + regexp.QuoteMeta(pullingFromTheRegistry) + ` took \S+: [1-9]\d* B$`)
	if !took.MatchString(log) {
		t.Errorf("the Deployment Log doesn't match %s, how long the pull took and what it moved:\n%s", took, log)
	}
}

func TestAFailedPullFromTheBuildNodesRegistryFailsTheDeploymentAndNothingIsLoaded(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	app := s.createApp("shop")
	s.runtime.failPulls("manifest unknown")

	id, status, failure := s.deployed(app)

	const reason = "pull the image from the Build Node build-1's registry: manifest unknown"
	if status != "failed" || !strings.Contains(failure, reason) {
		t.Errorf("the Deployment = %s %q, want failed saying %q", status, failure, reason)
	}
	if images, ctrs := s.runtime.images(), s.runtime.containersOf(app); len(images) != 0 || len(ctrs) != 0 {
		t.Errorf("Pantalan's Node has images %v and containers %v, want none: nothing is loaded instead", images, ctrs)
	}
	if log := s.plainLog(app, id); !strings.Contains(log, "==> deployment failed: build: "+reason) {
		t.Errorf("the Deployment Log doesn't say the pull failed:\n%s", log)
	}
}

// fakeRegistry stands in for zot on the Build Node's loopback, with every
// image there; it returns its address.
func fakeRegistry(t *testing.T) string {
	t.Helper()
	zot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		switch {
		case r.URL.Path == "/v2/":
			io.WriteString(w, "{}")
		case strings.Contains(r.URL.Path, "/manifests/"):
			io.WriteString(w, `{"schemaVersion":2}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(zot.Close)
	return zot.Listener.Addr().String()
}

// freeLoopbackAddr is an address on the loopback no one listens on.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}
