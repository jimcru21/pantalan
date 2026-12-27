package nodelink

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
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
	srv := httptest.NewServer(mux)
	defer srv.Close()
	tr := &http.Transport{}
	cc, err := tr.NewClientConn(t.Context(), "http", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	link := &Link{cc: cc}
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
