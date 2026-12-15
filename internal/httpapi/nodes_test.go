package httpapi_test

import (
	"net/http"
	"testing"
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

// wrapped is got with its body as the "list" field of an object, so
// field can read a body that is a JSON array.
func wrapped(got response) response {
	got.body = `{"list":` + got.body + `}`
	return got
}
