package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func TestTheNodesListHasTheNodePantalanIsInstalledOnAsAnAppNode(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		got := s.get("/api/v1/nodes", cred)

		assertJSON(t, "GET /api/v1/nodes with "+name, got, http.StatusOK, `[{
			"id": "node",
			"role": "app",
			"name": "node",
			"hostname": "node-1",
			"status": {"level": "ok", "reasons": ["Healthy"]},
			"host": {
				"hostname": "node-1",
				"os": "Linux 6.8.0-49-generic",
				"uptime_seconds": 93810,
				"load": [0.5, 0.25, 0.125],
				"cpu": {"ratio": 0.25, "history": [0.5, 0.25]},
				"memory": {
					"total": 8589934592, "available": 2147483648, "used": 6442450944,
					"swap_total": 0, "swap_used": 0,
					"history": [0.5, 0.5, 0.75]
				},
				"disks": [
					{"path": "/var/lib/docker", "total": 214748364800, "free": 161061273600},
					{"path": "/", "total": 107374182400, "free": 53687091200}
				]
			}
		}]`)
	}
}

func TestTheNodesListAgreesWithTheOverview(t *testing.T) {
	s := newSeam(t)
	lowMemory(s)

	overview := s.get("/api/v1/node", withToken(adminToken))
	list := s.get("/api/v1/nodes", withToken(adminToken))

	var first any
	if l, ok := field(t, wrapped(list), "list").([]any); ok && len(l) == 1 {
		first = l[0]
	} else {
		t.Fatalf("GET /api/v1/nodes = %s, want one Node", list.body)
	}
	node := first.(map[string]any)
	if asJSON(t, node["status"]) != asJSON(t, field(t, overview, "status")) ||
		asJSON(t, node["host"]) != asJSON(t, field(t, overview, "host")) {
		t.Errorf("the Nodes list's Node = %s, want the Overview's status and host %s", list.body, overview.body)
	}
}

func TestTheNodePantalanIsInstalledOnCantBeRemoved(t *testing.T) {
	s := newSeam(t)

	got := s.do(http.MethodDelete, "/api/v1/nodes/node", "", withToken(adminToken))
	if got.status != http.StatusConflict {
		t.Errorf("DELETE /api/v1/nodes/node = %d %q, want 409", got.status, got.body)
	}
	if l, _ := field(t, wrapped(s.get("/api/v1/nodes", withToken(adminToken))), "list").([]any); len(l) != 1 {
		t.Errorf("after the refused removal the Nodes list has %d Nodes, want 1", len(l))
	}
	if got := s.do(http.MethodDelete, "/api/v1/nodes/nope", "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("DELETE /api/v1/nodes/nope = %d %q, want 404", got.status, got.body)
	}
}

type pollingNodeStore struct {
	service.NodeRepository
	nodes []domain.Node
}

func (s pollingNodeStore) ListNodes(context.Context) ([]domain.Node, error)    { return s.nodes, nil }
func (pollingNodeStore) SetNodeHostname(context.Context, string, string) error { return nil }

type pollingNodeLink struct {
	service.NodeLink
	done <-chan struct{}
	read func(context.Context) (service.NodeAgentReading, error)
}

func (l *pollingNodeLink) Done() <-chan struct{} { return l.done }

func (l *pollingNodeLink) Read(ctx context.Context) (service.NodeAgentReading, error) {
	return l.read(ctx)
}

func TestTheNodesListBoundsSlowReadsAndKeepsUnavailableNodesInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := pollingNodeStore{nodes: []domain.Node{
			{ID: "slow-a", Role: domain.NodeRoleApp},
			{ID: "healthy", Role: domain.NodeRoleApp},
			{ID: "slow-b", Role: domain.NodeRoleApp},
		}}
		h := pollingNodesHandler(t, store, func(id string, ctx context.Context) (service.NodeAgentReading, error) {
			if id == "healthy" {
				return service.NodeAgentReading{Node: service.NodeReading{Sampled: true}}, nil
			}
			<-ctx.Done()
			return service.NodeAgentReading{}, ctx.Err()
		})
		start := time.Now()
		items := readPollingNodes(t, h, t.Context())
		if elapsed := time.Since(start); elapsed != 10*time.Second {
			t.Errorf("two stalled Nodes took %s, want one 10s read timeout", elapsed)
		}
		if len(items) != 3 {
			t.Fatalf("got %d entries, want all three Nodes", len(items))
		}
		for i, item := range items {
			if want := store.nodes[i].ID; item.ID != want {
				t.Errorf("entry %d = %q, want %q", i, item.ID, want)
			}
			if item.ID == "healthy" {
				if item.Host == nil {
					t.Errorf("healthy Node lost its host reading: %+v", item)
				}
			} else if item.Status.Level != "unreachable" || item.Host != nil {
				t.Errorf("stalled Node = %+v, want an unavailable entry", item)
			}
		}
	})
}

func TestTheNodesListCancelsInFlightReadsWithoutStartingQueuedReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := pollingNodeStore{}
		for i := range 12 {
			store.nodes = append(store.nodes, domain.Node{ID: fmt.Sprintf("node-%d", i), Role: domain.NodeRoleApp})
		}
		started := make(chan struct{}, len(store.nodes))
		stopped := make(chan struct{}, len(store.nodes))
		h := pollingNodesHandler(t, store, func(_ string, ctx context.Context) (service.NodeAgentReading, error) {
			started <- struct{}{}
			<-ctx.Done()
			if ctx.Err() == context.Canceled {
				stopped <- struct{}{}
			}
			return service.NodeAgentReading{}, ctx.Err()
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/nodes", nil)
			r.Header.Set("Authorization", "Bearer "+adminToken)
			h.ServeHTTP(httptest.NewRecorder(), r)
		}()
		synctest.Wait()
		if got := len(started); got != 8 {
			t.Errorf("%d reads in flight, want the cap of 8", got)
		}
		cancel()
		<-done
		if len(started) != 8 || len(stopped) != 8 {
			t.Errorf("started %d and cancelled %d reads, want 8 of each and no queued reads started", len(started), len(stopped))
		}
	})
}

func pollingNodesHandler(t *testing.T, store pollingNodeStore, read func(string, context.Context) (service.NodeAgentReading, error)) http.Handler {
	t.Helper()
	nodes := service.NewNodeService(store, nil, service.NodeAgentVersion{}, nil, nil)
	for _, node := range store.nodes {
		done := make(chan struct{})
		t.Cleanup(func() { close(done) })
		link := &pollingNodeLink{done: done, read: func(ctx context.Context) (service.NodeAgentReading, error) {
			return read(node.ID, ctx)
		}}
		if err := nodes.Connect(t.Context(), node.ID, node.ID, "", link); err != nil {
			t.Fatal(err)
		}
	}
	return httpapi.NewHandler(httpapi.Deps{
		Nodes: nodes, AdminToken: adminToken, Log: slog.New(slog.DiscardHandler),
		NodeAgents: http.NotFoundHandler(), Dashboard: http.NotFoundHandler(),
	})
}

func readPollingNodes(t *testing.T, h http.Handler, ctx context.Context) []httpapi.NodeListItem {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/nodes", nil)
	r.Header.Set("Authorization", "Bearer "+adminToken)
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes = %d: %s", w.Code, w.Body)
	}
	var items []httpapi.NodeListItem
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	return items
}

// wrapped is got with its body as the "list" field of an object, so
// field can read a body that is a JSON array.
func wrapped(got response) response {
	got.body = `{"list":` + got.body + `}`
	return got
}
