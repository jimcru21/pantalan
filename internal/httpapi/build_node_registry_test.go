package httpapi_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The Build Node's registry listens on its loopback only. Pantalan
// relays it, through the Build Node's Node agent's link, on a loopback
// port of its own Node, where the App Node's Docker pulls from it
// (ADR 0019).

func TestTheBuildNodesRegistryAnswersOnPantalansNodeThroughTheNodeAgentsLink(t *testing.T) {
	zot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		io.WriteString(w, "{}")
	}))
	t.Cleanup(zot.Close)
	relay := freeLoopbackAddr(t)
	s := newSeam(t, withBuildNodeRegistry(zot.Listener.Addr().String(), relay))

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
