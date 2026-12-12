package httpapi_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
)

// nodeInList waits until the Nodes list shows the Node id as want, a
// JSON NodeListItem, and fails if it never does.
func (s *seam) nodeInList(id, want string) {
	s.t.Helper()
	var wantV any
	if err := json.Unmarshal([]byte(want), &wantV); err != nil {
		s.t.Fatalf("want is not JSON: %v", err)
	}
	var last string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got := s.get("/api/v1/nodes", withToken(adminToken))
		var nodes []map[string]any
		if err := json.Unmarshal([]byte(got.body), &nodes); err != nil {
			s.t.Fatalf("GET /api/v1/nodes = %d %q: %v", got.status, got.body, err)
		}
		for _, n := range nodes {
			if n["id"] == id {
				last = asJSON(s.t, n)
				for k := range n {
					if _, ok := wantV.(map[string]any)[k]; !ok {
						delete(n, k) // only what want has is compared
					}
				}
				if asJSON(s.t, n) == asJSON(s.t, wantV) {
					return
				}
			}
		}
	}
	s.t.Fatalf("the Nodes list shows Node %s as %s, want %s", id, last, want)
}

func readyNode(id, hostname string) string {
	return `{"id":"` + id + `","role":"build","hostname":"` + hostname + `","status":{"level":"ok","reasons":["Healthy"]}}`
}

func unreachableNode(id, hostname string) string {
	return `{"id":"` + id + `","role":"build","hostname":"` + hostname + `","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`
}

func TestANodeAgentWithItsNodesSecretConnectsAndItsNodeShowsReady(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	s.nodeInList(id, unreachableNode(id, ""))

	s.startNodeAgent(secret, "build-1")

	s.nodeInList(id, readyNode(id, "build-1"))
}

func TestANodeWhoseLinkDropsCantBeReachedUntilItsNodeAgentReconnectsByItself(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))

	agent.cut()

	s.nodeInList(id, unreachableNode(id, "build-1"))
	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
}

func TestANodeAgentReconnectsToPantalanAfterARestart(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))

	s.restart()

	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
}

func TestANodeAgentWithAWrongOrUnknownSecretIsRefused(t *testing.T) {
	s := newSeam(t)
	id, _ := s.addBuildNode()
	_, otherSecret := s.addBuildNode()

	for name, secret := range map[string]string{"an unknown secret": "not-a-secret", "no secret": ""} {
		got := s.get("/node-agent", withToken(secret), withHeader("Upgrade", "pantalan-node-agent"), withHeader("Connection", "Upgrade"))
		if got.status != http.StatusUnauthorized {
			t.Errorf("GET /node-agent with %s = %d %q, want 401", name, got.status, got.body)
		}
	}
	unknown := s.startNodeAgent("not-a-secret", "build-1")
	unknown.reconnect() // it was refused once, and tries again
	if !strings.Contains(unknown.log.String(), "401 Unauthorized") {
		t.Errorf("the Node agent's log = %q, want it to say Pantalan refused it", unknown.log.String())
	}
	// Another Node's secret connects that Node, not this one.
	s.startNodeAgent(otherSecret, "build-2")
	s.nodeInList(id, unreachableNode(id, ""))
}

func TestTheNodeAgentsEndpointTakesOnlyANodesSecretAndANodesSecretOpensNothingElse(t *testing.T) {
	s := newSeam(t)
	_, secret := s.addBuildNode()
	upgrade := []option{withHeader("Upgrade", "pantalan-node-agent"), withHeader("Connection", "Upgrade")}

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		if got := s.get("/node-agent", append(upgrade, cred)...); got.status != http.StatusUnauthorized {
			t.Errorf("GET /node-agent with %s = %d %q, want 401", name, got.status, got.body)
		}
	}
	for _, path := range []string{"/api/v1/nodes", "/api/v1/apps", "/api/v1/node", "/api/v1/notifications"} {
		if got := s.get(path, withToken(secret)); got.status != http.StatusUnauthorized {
			t.Errorf("GET %s with a Node's secret = %d %q, want 401", path, got.status, got.body)
		}
	}
	if got := s.get("/", withToken(secret)); got.status == http.StatusOK {
		t.Errorf("GET / with a Node's secret = 200, want the sign-in screen")
	}
}

func TestANodesSecretAppearsInNoLogAndNoAPIResponse(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	agent.cut()
	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))

	for _, path := range []string{"/api/v1/nodes", "/api/v1/node"} {
		if got := s.get(path, withToken(adminToken)); strings.Contains(got.body, secret) {
			t.Errorf("GET %s gives the Node's secret: %s", path, got.body)
		}
	}
	if strings.Contains(s.notifyLog.String(), secret) || strings.Contains(agent.log.String(), secret) {
		t.Errorf("the Node's secret is in a log:\n%s\n%s", s.notifyLog, agent.log)
	}
	if _, other, _ := s.nodes.AddBuildNode(t.Context()); other == secret || len(secret) < 26 {
		t.Errorf("secrets %q and %q: want each random, long and its Node's own", secret, other)
	}
}

func TestANodeAgentRefusesAServerThatIsntPantalan(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	var asked atomic.Int32
	// A server with a certificate of its own, as any other would have:
	// httptest's own is the seam's.
	dir := t.TempDir()
	if _, err := dashtls.Generate(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	impostor := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	impostor.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	impostor.StartTLS()
	t.Cleanup(impostor.Close)

	agent := s.startNodeAgent(secret, "build-1", toServer(impostor.Listener.Addr().String()))
	agent.reconnect() // it gave up once, and tries again

	if asked.Load() != 0 {
		t.Errorf("the Node agent sent %d requests, and its secret, to a server that isn't Pantalan", asked.Load())
	}
	if !strings.Contains(agent.log.String(), "isn't Pantalan's") {
		t.Errorf("the Node agent's log = %q, want it to say the server isn't Pantalan", agent.log.String())
	}
	s.nodeInList(id, unreachableNode(id, ""))
}

func TestTheLinkCarriesWhatABuildNeedsToTheNodesDocker(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	docker := newFakeNodeDocker(t)
	s.startNodeAgent(secret, "build-1", withDocker(docker.socket))
	s.nodeInList(id, readyNode(id, "build-1"))

	// Two connections at once, as buildx opens them, through the one link.
	a, err := s.nodes.DialDocker(t.Context(), id)
	if err != nil {
		t.Fatalf("dial the Node's Docker: %v", err)
	}
	b, err := s.nodes.DialDocker(t.Context(), id)
	if err != nil {
		t.Fatalf("dial the Node's Docker a second time: %v", err)
	}
	// Each answer comes back as it is made, not when the connection ends.
	for i, c := range []io.ReadWriter{a, b, a} {
		line := fmt.Sprintf("line %d\n", i)
		if _, err := io.WriteString(c, line); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(line))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != line {
			t.Fatalf("Docker echoed %q, %v; want %q", got, err, line)
		}
	}
	// A half-close reaches Docker, and what it sends after still comes
	// back; a large body crosses whole.
	big := strings.Repeat("layer ", 200_000)
	go func() {
		io.WriteString(a, big)
		a.(interface{ CloseWrite() error }).CloseWrite()
	}()
	rest, err := io.ReadAll(a)
	if want := big + "bye\n"; err != nil || string(rest) != want {
		t.Errorf("after the half-close Docker sent %d bytes, %v; want the %d echoed and bye", len(rest), err, len(want))
	}
	a.Close()

	// Ending a connection on the App Node ends it on the Node.
	ctx, cancel := context.WithCancel(t.Context())
	c, err := s.nodes.DialDocker(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "hold\n")
	io.ReadFull(c, make([]byte, 5))
	before := docker.ended.Load()
	cancel()
	docker.waitEnded(t, before+1)
	b.Close()
}

func TestTheNodesDockerCantBeDialledWhileItsNodeAgentIsntConnected(t *testing.T) {
	s := newSeam(t)
	id, _ := s.addBuildNode()

	if _, err := s.nodes.DialDocker(t.Context(), id); err == nil || !strings.Contains(err.Error(), "can't be reached") {
		t.Errorf("dial the Docker of a Node whose Node agent isn't connected: %v, want it can't be reached", err)
	}
}
