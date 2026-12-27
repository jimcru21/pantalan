package nodelink

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	healthcheck "github.com/pantalan/pantalan/internal/health"
	"github.com/pantalan/pantalan/internal/service"
)

func TestLegacyAgentOnlyReceivesOrdinaryHealthChecks(t *testing.T) {
	const upstream = "127.0.0.1:8080"
	var legacyCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /health", func(w http.ResponseWriter, r *http.Request) {
		legacyCalls.Add(1)
		if r.URL.Query().Get("upstream") != upstream {
			t.Errorf("legacy probe targeted %q, want %s", r.URL.Query().Get("upstream"), upstream)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	link := healthLink(t, mux)
	for _, defaults := range []domain.HTTPHealthCheck{{}, {TimeoutSeconds: 60}} {
		if err := link.WaitHealthy(t.Context(), service.HTTPProbe{Upstream: upstream, ContainerID: "replacement", Policy: defaults}); err != nil {
			t.Errorf("ordinary health check with old agent: %v", err)
		}
	}
	for _, custom := range []domain.HTTPHealthCheck{{Path: "/"}, {TimeoutSeconds: 61}, {GraceSeconds: 1}} {
		err := link.WaitHealthy(t.Context(), service.HTTPProbe{Upstream: upstream, ContainerID: "replacement", Policy: custom})
		if err == nil || !strings.Contains(err.Error(), "upgrade the Node agent") {
			t.Errorf("custom health check with old agent: %v, want upgrade instruction", err)
		}
	}
	if got := legacyCalls.Load(); got != 2 {
		t.Errorf("legacy agent received %d probes, want just the two ordinary probes", got)
	}
}

func TestNodeAgentProbesLongTemplateReadinessPaths(t *testing.T) {
	path := "/ready/" + strings.Repeat("a", 4096)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(backend.Close)
	agent := &Agent{Health: healthcheck.NewHTTP(func(context.Context, string) error { return nil })}
	link := healthLink(t, agent.handler())
	probe := service.HTTPProbe{
		Upstream: backend.Listener.Addr().String(), ContainerID: "replacement",
		Policy: domain.HTTPHealthCheck{Path: path, TimeoutSeconds: 1},
	}
	if err := link.WaitHealthy(t.Context(), probe); err != nil {
		t.Fatal(err)
	}
}

func healthLink(t *testing.T, handler http.Handler) *Link {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	tr := &http.Transport{}
	cc, err := tr.NewClientConn(t.Context(), "http", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return &Link{cc: cc}
}
