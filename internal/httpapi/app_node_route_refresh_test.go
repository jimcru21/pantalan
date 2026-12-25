package httpapi_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func (s *seam) observeAppRoutes(name string) (node string, agent *fakeNodeAgent, next func() <-chan struct{}) {
	var routes atomic.Pointer[chan struct{}]
	node, _, agent = s.readyAppNode(name, func(a *nodelink.Agent) {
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

func reconnectAppRoutes(t *testing.T, agent *fakeNodeAgent, nextRoutes func() <-chan struct{}) {
	t.Helper()
	agent.cut()
	done := nextRoutes()
	agent.reconnect()
	awaitRouteEvent(t, done, "reconnected proxy's routes")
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
	node, agent, nextRoutes := s.observeAppRoutes("node-b")
	rt := s.appNode(node)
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
	reconnectAppRoutes(t, agent, nextRoutes)
	answers("reconnect before publication", "v1")
	build.finish()
	awaitRouteEvent(t, retiring, "publication before the previous Deployment's retirement")
	answers("after publication", "v2")
	path := "/api/v1/apps/" + app + "/deployments/"
	if got := s.get(path+first, withToken(adminToken)); field(t, got, "status") != "live" {
		t.Fatalf("previous Deployment between publication and retirement = %s, want live", got.body)
	}

	rt.rebindPort(old, movedOldPort)
	reconnectAppRoutes(t, agent, nextRoutes)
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
	reconnectAppRoutes(t, agent, nextRoutes)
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
	reconnectAppRoutes(t, agent, nextRoutes)
	answers("failed lookup", "v2 after direct refresh")
	rt.mu.Lock()
	rt.upstreamLookup = nil
	rt.mu.Unlock()
	reconnectAppRoutes(t, agent, nextRoutes)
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
	reconnectAppRoutes(t, agent, nextRoutes)
	answers("controller restart with a changed port", "v2 after controller restart")
}

func TestReconnectRefreshesTheRetainedMoveSource(t *testing.T) {
	t.Run("with a late lookup", func(t *testing.T) { testRetainedMoveSource(t, false) })
	t.Run("after controller restart", func(t *testing.T) { testRetainedMoveSource(t, true) })
}

func testRetainedMoveSource(t *testing.T, restart bool) {
	const host, destIP = "web.example.com", "198.51.100.30"
	const disabled, removed, manual = "disabled.example.com", "removed.example.com", "manual.example.com"
	s := withCloudflare(t)
	source, oldAgent, nextSourceRoutes := s.observeAppRoutes("node-b")
	oldAgent.publicIP.set(nodeBIP)
	oldRT := s.appNode(source)
	oldRT.listenAt(revisionBackend(t, "previous Deployment"))
	app := s.createPrivateApp("web")
	for _, name := range []string{host, disabled, removed} {
		s.mustAddDomain(app, name)
	}
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "external", Type: "A", Name: manual, Content: publicIP})
	if got := s.addDomainAnswering(app, manual, "false"); got.status != http.StatusCreated || dnsRecordOf(t, got, manual) != "manual" {
		t.Fatalf("add manual Domain = %d %q, want 201 and manual DNS", got.status, got.body)
	}
	previous := s.deployNow(app, "v1")
	old := oldRT.containersOf(app)[0]
	s.waitPointing(map[string]string{host: nodeBIP, disabled: nodeBIP, removed: nodeBIP})

	dest, newAgent, nextDestRoutes := s.observeAppRoutes("node-c")
	newAgent.publicIP.set(destIP)
	newRT := s.appNode(dest)
	newRT.listenAt(revisionBackend(t, "replacement Deployment"))

	answers := func(when string, agent *fakeNodeAgent, want string) {
		t.Helper()
		if got := agent.request(host); got.status != http.StatusOK || got.body != want {
			t.Errorf("%s: %s answered %d %q, want 200 %q", when, host, got.status, got.body, want)
		}
	}
	notServed := func(agent *fakeNodeAgent, names ...string) {
		t.Helper()
		for _, name := range names {
			if got := agent.request(name); got.status != http.StatusNotFound {
				t.Errorf("%s answered %d %q, want 404", name, got.status, got.body)
			}
		}
	}
	move := func() {
		t.Helper()
		if got := s.moveNode(app, dest); got.status != http.StatusAccepted {
			t.Fatalf("move = %d %q, want 202", got.status, got.body)
		}
		s.runQueued()
	}

	s.builder.fail("cannot build on the destination")
	move()
	s.builder.fail("")
	oldRT.rebindPort(old, revisionBackend(t, "previous Deployment after failed move"))
	reconnectAppRoutes(t, oldAgent, nextSourceRoutes)
	answers("source reconnect after failed move", oldAgent, "previous Deployment after failed move")
	notServed(newAgent, host)
	appPath := "/api/v1/apps/" + app
	if got := s.get(appPath, withToken(adminToken)); field(t, got, "node_id") != source || field(t, got, "pending_node_id") != nil {
		t.Fatalf("App after failed move = %s, want only the original assignment", got.body)
	}

	s.cloudflare.fail("503 Service Unavailable")
	move()
	s.clock.waitForTimer(t)
	// Cutover installs the destination and records source retention under
	// Serving's change lock. A reconnect sees a coherent snapshot, not an
	// in-between state. Delayed DNS keeps the source routed after cutover.
	answers("source during DNS outage", oldAgent, "previous Deployment after failed move")
	answers("destination during DNS outage", newAgent, "replacement Deployment")
	for _, name := range []string{disabled, removed} {
		if got := oldAgent.request(name); got.status != http.StatusOK || got.body != "previous Deployment after failed move" {
			t.Errorf("%s before its edit = %d %q, want the retained Deployment", name, got.status, got.body)
		}
	}
	if got := s.setEnabled(app, disabled, false); got.status != http.StatusOK {
		t.Fatalf("disable %s = %d %q, want 200", disabled, got.status, got.body)
	}
	if got := s.removeDomain(app, removed); got.status != http.StatusOK {
		t.Fatalf("remove %s = %d %q, want 200", removed, got.status, got.body)
	}

	setLookup := func(lookup func(string, int) error) {
		oldRT.mu.Lock()
		defer oldRT.mu.Unlock()
		oldRT.upstreamLookup = lookup
	}
	updated := revisionBackend(t, "previous Deployment at new port")
	oldRT.rebindPort(old, updated)
	failLookup := func(_ string, _ int) error { return errors.New("Docker cannot read the published port") }
	setLookup(failLookup)
	reconnectAppRoutes(t, oldAgent, nextSourceRoutes)
	answers("source reconnect with lookup failure", oldAgent, "previous Deployment after failed move")
	setLookup(nil)
	reconnectAppRoutes(t, oldAgent, nextSourceRoutes)
	answers("source reconnect with recovered port", oldAgent, "previous Deployment at new port")
	notServed(oldAgent, disabled, removed, manual)
	answers("destination after source reconnect", newAgent, "replacement Deployment")
	if got := newAgent.request(manual); got.status != http.StatusOK || got.body != "replacement Deployment" {
		t.Errorf("manual Domain on destination = %d %q, want the replacement Deployment", got.status, got.body)
	}

	newRT.rebindPort(newRT.containersOf(app)[0], revisionBackend(t, "replacement Deployment at new port"))
	reconnectAppRoutes(t, newAgent, nextDestRoutes)
	answers("destination reconnect", newAgent, "replacement Deployment at new port")
	answers("source after destination reconnect", oldAgent, "previous Deployment at new port")

	var releaseLookup func()
	if restart {
		s.restartWithReopenedStore()
		// With Docker temporarily unable to answer, an empty source proxy
		// must be rebuilt from the last address saved before the restart.
		setLookup(failLookup)
		sourceRoutes, destRoutes := nextSourceRoutes(), nextDestRoutes()
		oldAgent.restartProcess()
		newAgent.restartProcess()
		awaitRouteEvent(t, sourceRoutes, "restored source routes")
		awaitRouteEvent(t, destRoutes, "restored destination routes")
		answers("restored source", oldAgent, "previous Deployment at new port")
		answers("restored destination", newAgent, "replacement Deployment at new port")
		notServed(oldAgent, disabled, removed, manual)
		setLookup(nil)
	} else {
		lookupStarted, lookupRelease := make(chan struct{}), make(chan struct{})
		releaseLookup = sync.OnceFunc(func() { close(lookupRelease) })
		defer releaseLookup()
		oldRT.rebindPort(old, revisionBackend(t, "stale source lookup"))
		setLookup(func(id string, _ int) error {
			if id == old {
				close(lookupStarted)
				<-lookupRelease
			}
			return nil
		})
		oldAgent.cut()
		oldAgent.reconnect()
		awaitRouteEvent(t, lookupStarted, "retained source's address lookup")
	}

	retired := nextSourceRoutes()
	s.cloudflare.fail("")
	reconnectAppRoutes(t, newAgent, nextDestRoutes) // the destination retries its managed DNS
	awaitRouteEvent(t, retired, "DNS settlement to publish the source table")
	notServed(oldAgent, host, disabled, removed, manual)
	// After a restart the retirement worker may still need to finish the
	// destination's private alias before it can remove the source container.
	deadline := time.After(10 * time.Second)
	for {
		oldRT.mu.Lock()
		_, exists := oldRT.find(old)
		containerChanged := oldRT.output.changes
		oldRT.mu.Unlock()
		if !exists {
			break
		}
		select {
		case <-containerChanged:
		case <-deadline:
			t.Fatal("source container still exists after DNS settlement")
		}
	}
	if releaseLookup != nil {
		republished := nextSourceRoutes()
		releaseLookup()
		awaitRouteEvent(t, republished, "reconnect with a stale source lookup")
		notServed(oldAgent, host)
	}
	setLookup(nil)
	reconnectAppRoutes(t, oldAgent, nextSourceRoutes)
	notServed(oldAgent, host, disabled, removed, manual)
	answers("destination after source retirement", newAgent, "replacement Deployment at new port")
	if got := s.get(appPath+"/deployments/"+previous, withToken(adminToken)); field(t, got, "status") != "superseded" || field(t, got, "upstream") != updated {
		t.Errorf("retired Deployment after DNS settlement = %s, want superseded and its last known address", got.body)
	}
}

func TestDirectRefreshWinsOverAnOlderReconnectLookup(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		directFirst, unchanged bool
	}{
		{name: "reconnect finishes first"},
		{name: "direct refresh finishes first", directFirst: true},
		{name: "direct refresh confirms the original address", directFirst: true, unchanged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeam(t)
			node, agent, nextRoutes := s.observeAppRoutes("node-b")
			rt := s.appNode(node)
			const host = "web.example.test"
			original := revisionBackend(t, "original address")
			rt.listenAt(original)
			app := s.createPrivateApp("web")
			s.mustAddDomain(app, host)
			dep := s.deployNow(app, "v1")
			container := rt.containersOf(app)[0]
			rt.rebindPort(container, revisionBackend(t, "reconnect address"))
			wantBody := "restart address"
			var newAddress string
			if tc.unchanged {
				newAddress, wantBody = original, "original address"
			} else {
				newAddress = revisionBackend(t, wantBody)
			}

			reconnectStarted, directStarted := make(chan struct{}), make(chan struct{})
			reconnectRelease, directRelease := make(chan struct{}), make(chan struct{})
			releaseReconnect := sync.OnceFunc(func() { close(reconnectRelease) })
			releaseDirect := sync.OnceFunc(func() { close(directRelease) })
			defer releaseReconnect()
			defer releaseDirect()
			var lookups atomic.Int32
			rt.mu.Lock()
			rt.upstreamLookup = func(id string, _ int) error {
				if id == container {
					switch lookups.Add(1) {
					case 1:
						close(reconnectStarted)
						<-reconnectRelease
					case 2:
						close(directStarted)
						<-directRelease
					}
				}
				return nil
			}
			rt.mu.Unlock()
			agent.cut()
			agent.reconnect()
			awaitRouteEvent(t, reconnectStarted, "reconnect to read Docker's address")
			// The reconnect already read the old port; Docker now exposes the
			// port that the direct refresh after Restart will read.
			rt.rebindPort(container, newAddress)
			restarted := make(chan struct{})
			t.Cleanup(func() { <-restarted })
			go func() {
				defer close(restarted)
				if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/restart", "", withToken(adminToken)); got.status != http.StatusOK {
					t.Errorf("restart = %d %q, want 200", got.status, got.body)
				}
			}()
			awaitRouteEvent(t, directStarted, "direct refresh to read Docker's new address")
			finishReconnect := func() {
				republished := nextRoutes()
				releaseReconnect()
				awaitRouteEvent(t, republished, "reconnect to publish routes")
			}
			finishDirect := func() {
				releaseDirect()
				awaitRouteEvent(t, restarted, "direct restart to finish")
			}
			if tc.directFirst {
				finishDirect()
				finishReconnect()
			} else {
				finishReconnect()
				finishDirect()
			}
			if got := agent.request(host); got.status != http.StatusOK || got.body != wantBody {
				t.Errorf("Domain answered %d %q, want 200 %q", got.status, got.body, wantBody)
			}
			if got := s.get("/api/v1/apps/"+app+"/deployments/"+dep, withToken(adminToken)); field(t, got, "upstream") != newAddress {
				t.Errorf("live Deployment = %s, want the restart address %s", got.body, newAddress)
			}
		})
	}
}

func TestDirectRefreshServesTheNewAddressWhenSQLiteCannotSaveIt(t *testing.T) {
	s := newSeam(t)
	node, agent, nextRoutes := s.observeAppRoutes("node-b")
	rt := s.appNode(node)
	const host = "web.example.test"
	original := revisionBackend(t, "original address")
	rt.listenAt(original)
	app := s.createPrivateApp("web")
	s.mustAddDomain(app, host)
	dep := s.deployNow(app, "v1")
	newAddress := revisionBackend(t, "restart address")
	rt.rebindPort(rt.containersOf(app)[0], newAddress)

	exec := s.execStoreSQL()
	exec(`CREATE TRIGGER fail_upstream_save BEFORE UPDATE OF upstream ON deployments
		BEGIN SELECT RAISE(FAIL, 'cannot save refreshed upstream'); END`)
	s.appAction(app, "restart")
	if !strings.Contains(s.notifyLog.String(), "save refreshed upstream") {
		t.Error("the SQLite address write failure was not logged")
	}
	if got := agent.request(host); got.status != http.StatusOK || got.body != "restart address" {
		t.Errorf("Domain with a failed save answered %d %q, want 200 and the restart address", got.status, got.body)
	}
	path := "/api/v1/apps/" + app + "/deployments/" + dep
	if got := s.get(path, withToken(adminToken)); field(t, got, "status") != "live" || field(t, got, "upstream") != original {
		t.Errorf("Deployment with a failed save = %s, want live at the original durable address", got.body)
	}

	exec(`DROP TRIGGER fail_upstream_save`)
	reconnectAppRoutes(t, agent, nextRoutes)
	if got := s.get(path, withToken(adminToken)); field(t, got, "status") != "live" || field(t, got, "upstream") != newAddress {
		t.Errorf("Deployment after reconnect = %s, want live at the recovered address %s", got.body, newAddress)
	}
}

func TestReconnectDiscardsTheAddressOfARouteChangedDuringLookup(t *testing.T) {
	for _, change := range []string{"replace", "delete"} {
		t.Run(change, func(t *testing.T) {
			s := newSeam(t)
			node, agent, nextRoutes := s.observeAppRoutes("node-b")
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
