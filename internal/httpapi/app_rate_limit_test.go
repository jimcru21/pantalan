package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAppRateLimitFollowsLiveRoutesAndMoveCutover(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("shop")
	s.deployNow(app, "v1")
	put := func(policy string) {
		t.Helper()
		body := fmt.Sprintf(`{"project_id":%q,"name":"shop","repo_url":"https://example.test/acme/shop.git","port":8080,"rate_limit":%s}`, s.project(), policy)
		if got := s.do(http.MethodPut, "/api/v1/apps/"+app, body, withToken(adminToken)); got.status != http.StatusOK {
			t.Fatalf("PUT rate_limit %s = %d %q", policy, got.status, got.body)
		}
	}
	const host, second = "shop.example.test", "www.shop.example.test"
	local := func(host string, want int) {
		t.Helper()
		if got := s.throughProxy(host); got != want {
			t.Fatalf("installation Node %s = %d, want %d", host, got, want)
		}
	}
	node, _, agent := s.readyAppNode("new")
	s.backendOn(node)
	remote := func(want int) {
		t.Helper()
		if got := agent.request(host); got.status != want {
			t.Fatalf("added App Node %s = %d, want %d", host, got.status, want)
		}
	}

	local(host, 200)
	local(host, 200)
	put(`{"requests_per_second":1,"burst":1}`)
	local(host, 200)
	local(host, 429)
	if got := s.deploymentCount(app); got != 1 {
		t.Fatalf("enabling the policy started a Deployment: %d Deployments", got)
	}
	s.mustAddDomain(app, second)
	local(second, 429)
	s.deployNow(app, "v2")
	local(host, 429)

	if got := s.moveNode(app, node); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %q, want 202", got.status, got.body)
	}
	local(host, 429)
	remote(404)
	put(`{"requests_per_second":1,"burst":2}`)
	local(host, 200)
	local(host, 200)
	local(host, 429)
	remote(404)
	s.runQueued()
	local(host, 404)
	remote(200)
	remote(200)
	remote(429)
	put(`{"requests_per_second":1,"burst":2}`)
	remote(429)
	// The agent keeps its in-memory budget while disconnected. Re-enabling
	// the same policy while it's away must still reset that budget.
	agent.cut()
	s.nodeInList(node, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	put(`null`)
	put(`{"requests_per_second":1,"burst":2}`)
	agent.reconnect()
	agent.waitServes(host, http.StatusOK)
	remote(200)
	remote(429)
	put(`null`)
	remote(200)
	remote(200)
	if got := s.deploymentCount(app); got != 3 {
		t.Fatalf("live policy edits started a Deployment: %d Deployments", got)
	}
}
