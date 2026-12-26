package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// addBuildNode adds a Build Node to a running serve's store, as setup
// would, and returns its ID and secret.
func addBuildNode(t *testing.T, s *running) (id, secret string) {
	t.Helper()
	store, err := sqlite.Open(t.Context(), lookupIn(s.env)("PANTALAN_DATA_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	secret = rand.Text()
	sum := sha256.Sum256([]byte(secret))
	n := domain.Node{ID: domain.NewID(), Role: domain.NodeRoleBuild, State: domain.NodeReady}
	if err := store.AddNode(t.Context(), n, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	return n.ID, secret
}

// agentConfig writes the Node agent's file as setup writes it, readable
// by its owner only, pointing at serve's Dashboard listener and its key.
func agentConfig(t *testing.T, s *running, secret string) string {
	t.Helper()
	addr := s.addr(t, "dashboard")
	cert, err := dashtls.Load(t.Context(), lookupIn(s.env)("PANTALAN_DATA_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "agent.conf")
	body := fmt.Sprintf("# written by setup\nserver=%s\nsecret=%s\ndashboard-key=%s\n", addr, secret, dashtls.KeyPin(cert.Leaf()))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// startAgent runs `pantalan agent` with its file at config, on world.
func startAgent(t *testing.T, config string, world World) *running {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	a := &running{env: []string{"PANTALAN_AGENT_CONFIG=" + config}, stdout: &syncBuffer{}, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(a.done)
		a.code = run(ctx, []string{"agent"}, a.env, Stdio{In: strings.NewReader(""), Out: a.stdout, Err: a.stdout}, world)
	}()
	t.Cleanup(func() {
		stop()
		<-a.done
	})
	return a
}

func TestTheAgentModeConnectsToPantalanAndItsNodeShowsReady(t *testing.T) {
	s := startServe(t, serveEnv(t))
	id, secret := addBuildNode(t, s)
	host := newFakeProc(t)
	host.set(func(h *hostState) { h.Hostname = "build-1" })

	a := startAgent(t, agentConfig(t, s, secret), host.world(t))

	var nodes []map[string]any
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, body := apiCall(t, s, "GET", "/api/v1/nodes", "")
		if err := json.Unmarshal(body, &nodes); err != nil {
			t.Fatalf("GET /api/v1/nodes = %s: %v", body, err)
		}
		if len(nodes) == 2 && nodes[1]["id"] == id && nodes[1]["hostname"] == "build-1" &&
			nodes[1]["host"] != nil { // read from the fixtures, over the link

			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Build Node never showed connected with its host: %s\nagent:\n%s", body, a.stdout)
		}
	}
	a.stop()
	if code := a.wait(t); code != 0 {
		t.Errorf("agent exited %d after stop, want 0; output:\n%s", code, a.stdout)
	}
	if strings.Contains(a.stdout.String(), secret) || strings.Contains(s.stdout.String(), secret) {
		t.Errorf("the Node's secret is in a log:\n%s\n%s", a.stdout, s.stdout)
	}
}

func TestTheAgentModeRefusesAFileOthersCanRead(t *testing.T) {
	config := filepath.Join(t.TempDir(), "agent.conf")
	if err := os.WriteFile(config, []byte("server=127.0.0.1:1\nsecret=s\ndashboard-key=k\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := runCLI(t, t.Context(), []string{"PANTALAN_AGENT_CONFIG=" + config}, "agent")

	if got.code != 1 || !strings.Contains(got.stderr, "readable by others") {
		t.Errorf("agent with a file others can read = %d %q, want 1 and why", got.code, got.stderr)
	}
}
