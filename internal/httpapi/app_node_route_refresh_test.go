package httpapi_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

type observedAppRoutes struct {
	service.Router
	after *atomic.Pointer[chan struct{}]
}

func (r observedAppRoutes) SetAppRoutes(table []service.NodeDomain) {
	r.Router.SetAppRoutes(table)
	if done := r.after.Swap(nil); done != nil {
		close(*done)
	}
}

func (s *seam) observeAppRoutes() (node string, agent *fakeNodeAgent, next func() <-chan struct{}) {
	var routes atomic.Pointer[chan struct{}]
	node, _, agent = s.readyAppNode("node-b", func(a *nodelink.Agent) {
		a.Proxy = observedAppRoutes{a.Proxy, &routes}
	})
	s.onNode(node)
	return node, agent, func() <-chan struct{} {
		done := make(chan struct{})
		routes.Store(&done)
		return done
	}
}

func revisionBackend(t *testing.T, body string) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

func awaitRouteEvent(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func (rt *fakeRuntime) rebindPort(id, addr string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	container := rt.containers[id]
	container.upstream = addr
	rt.containers[id] = container
}

func TestReconnectKeepsTheRoutedDeploymentThroughRetirement(t *testing.T) {
	s := newSeam(t)
	node, agent, nextRoutes := s.observeAppRoutes()
	rt := s.appNode(node)
	reconnect := func() {
		t.Helper()
		agent.cut()
		done := nextRoutes()
		agent.reconnect()
		awaitRouteEvent(t, done, "reconnected proxy's routes")
	}
	const host, otherHost = "web.example.test", "other.example.test"
	deploy := func(name, host, revision string) (app, dep string) {
		rt.listenAt(revisionBackend(t, revision))
		app = s.createPrivateApp(name)
		s.mustAddDomain(app, host)
		return app, s.deployNow(app, revision)
	}
	app, first := deploy("web", host, "v1")
	old := rt.containersOf(app)[0]
	deploy("other", otherHost, "other revision")
	answers := func(when, want string) {
		t.Helper()
		if got := agent.request(host); got.status != http.StatusOK || got.body != want {
			t.Errorf("%s: %s answered %d %q, want 200 %q", when, host, got.status, got.body, want)
		}
		if got := agent.request(otherHost); got.status != http.StatusOK || got.body != "other revision" {
			t.Errorf("%s: unrelated %s answered %d %q, want 200 and its own revision", when, otherHost, got.status, got.body)
		}
	}
	answers("before replacement", "v1")

	rt.listenAt(revisionBackend(t, "v2"))
	movedOldPort := revisionBackend(t, "v1")
	replacement := s.deploy(app, "v2")
	build := s.builder.hold()
	defer build.finish()
	retiring, allowRetirement := make(chan struct{}), make(chan struct{})
	releaseRetirement := sync.OnceFunc(func() { close(allowRetirement) })
	defer releaseRetirement()
	holdRetirement := func() {
		close(retiring)
		<-allowRetirement
	}
	s.deploymentReads.beforeRetireSave.Store(&holdRetirement)
	done := s.runQueuedInBackground()
	build.started(t)
	reconnect()
	answers("reconnect before publication", "v1")
	build.finish()
	awaitRouteEvent(t, retiring, "publication before the previous Deployment's retirement")
	answers("after publication", "v2")
	path := "/api/v1/apps/" + app + "/deployments/"
	if got := s.get(path+first, withToken(adminToken)); field(t, got, "status") != "live" {
		t.Fatalf("previous Deployment between publication and retirement = %s, want live", got.body)
	}

	rt.rebindPort(old, movedOldPort)
	reconnect()
	answers("reconnect before retirement", "v2")

	var current string
	for _, id := range rt.containersOf(app) {
		if id != old {
			current = id
		}
	}
	if current == "" {
		t.Fatal("the routed replacement container is missing")
	}
	rt.rebindPort(current, revisionBackend(t, "v2 on its new port"))
	reconnect()
	answers("replacement port changed before retirement", "v2 on its new port")

	direct := revisionBackend(t, "v2 after direct refresh")
	rt.rebindPort(current, direct)
	s.appAction(app, "restart")
	answers("direct refresh before retirement", "v2 after direct refresh")
	if got := s.get(path+replacement, withToken(adminToken)); field(t, got, "status") != "starting" {
		t.Errorf("refresh changed the replacement's lifecycle before retirement: %s, want starting", got.body)
	}

	releaseRetirement()
	awaitRouteEvent(t, done, "replacement Deployment to finish")
	if ctrs := rt.containersOf(app); len(ctrs) != 1 || ctrs[0] != current {
		t.Fatalf("containers after retirement = %v, want only the replacement", ctrs)
	}
	answers("after old container removal", "v2 after direct refresh")
	if got := s.get(path+replacement, withToken(adminToken)); field(t, got, "status") != "live" || field(t, got, "upstream") != direct {
		t.Errorf("replacement after retirement = %s, want live at %s", got.body, direct)
	}

	recovered := revisionBackend(t, "v2 after Docker recovered")
	rt.rebindPort(current, recovered)
	rt.mu.Lock()
	rt.upstreamLookup = func(id string, port int) error {
		if id == current {
			if port != 8080 {
				t.Errorf("replacement port looked up = %d, want 8080", port)
			}
			return errors.New("Docker cannot read the published port")
		}
		return nil
	}
	rt.mu.Unlock()
	reconnect()
	answers("failed lookup", "v2 after direct refresh")
	rt.mu.Lock()
	rt.upstreamLookup = nil
	rt.mu.Unlock()
	reconnect()
	answers("recovered lookup", "v2 after Docker recovered")
	if got := s.get(path+replacement, withToken(adminToken)); field(t, got, "status") != "live" || field(t, got, "upstream") != recovered {
		t.Errorf("replacement after recovery = %s, want live at %s", got.body, recovered)
	}

	republished := nextRoutes()
	agent.restartProcess()
	awaitRouteEvent(t, republished, "restarted Agent's proxy table")
	answers("unchanged port after Agent restart", "v2 after Docker recovered")

	s.restartWithReopenedStore()
	rt.rebindPort(current, revisionBackend(t, "v2 after controller restart"))
	reconnect()
	answers("controller restart with a changed port", "v2 after controller restart")
}

func TestReconnectDiscardsTheAddressOfARouteChangedDuringLookup(t *testing.T) {
	for _, change := range []string{"replace", "delete"} {
		t.Run(change, func(t *testing.T) {
			s := newSeam(t)
			node, agent, nextRoutes := s.observeAppRoutes()
			rt := s.appNode(node)
			const host = "web.example.test"
			originalAddress := revisionBackend(t, "v1")
			rt.listenAt(originalAddress)
			app := s.createPrivateApp("web")
			s.mustAddDomain(app, host)
			first := s.deployNow(app, "v1")
			old := rt.containersOf(app)[0]
			rt.rebindPort(old, revisionBackend(t, "stale v1"))

			lookupStarted, lookupRelease := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(lookupRelease) })
			defer release()
			rt.mu.Lock()
			rt.upstreamLookup = func(id string, _ int) error {
				if id == old {
					close(lookupStarted)
					<-lookupRelease
				}
				return nil
			}
			rt.mu.Unlock()
			agent.cut()
			agent.reconnect()
			awaitRouteEvent(t, lookupStarted, "old upstream lookup")

			status, body := http.StatusOK, "v2"
			if change == "replace" {
				rt.listenAt(revisionBackend(t, body))
				s.deploy(app, "v2")
				awaitRouteEvent(t, s.runQueuedInBackground(), "replacement while lookup waits")
			} else {
				status, body = http.StatusNotFound, ""
				changed := make(chan struct{})
				t.Cleanup(func() { <-changed })
				go func() {
					defer close(changed)
					if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
						t.Errorf("DELETE App = %d %q, want 204", got.status, got.body)
					}
				}()
				awaitRouteEvent(t, changed, "deletion while lookup waits")
			}

			republished := nextRoutes()
			release()
			awaitRouteEvent(t, republished, "reconnect to finish")
			if got := agent.request(host); got.status != status || (body != "" && got.body != body) {
				t.Errorf("after %s and a stale lookup, Domain answered %d %q, want %d %q", change, got.status, got.body, status, body)
			}
			if change == "replace" {
				got := s.get("/api/v1/apps/"+app+"/deployments/"+first, withToken(adminToken))
				if field(t, got, "status") != "superseded" || field(t, got, "upstream") != originalAddress {
					t.Errorf("retired Deployment changed after stale lookup: %s", got.body)
				}
			}
		})
	}
}
