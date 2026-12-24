package httpapi_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/service"
)

type accessLogResponse struct {
	Available  bool   `json:"available"`
	Enabled    bool   `json:"enabled"`
	NodeName   string `json:"node_name"`
	Generation string `json:"generation"`
	Entries    []struct {
		At              time.Time `json:"at"`
		Method          string    `json:"method"`
		Domain          string    `json:"domain"`
		Path            string    `json:"path"`
		Status          int       `json:"status"`
		FirstResponseMS float64   `json:"first_response_ms"`
	} `json:"entries"`
}

func accessLogPath(app string) string { return "/api/v1/apps/" + app + "/http-access-log" }

func readAccessLog(s *seam, app string) accessLogResponse {
	s.t.Helper()
	res := s.get(accessLogPath(app), withToken(adminToken))
	if res.status != http.StatusOK || res.header.Get("Cache-Control") != "no-store" {
		s.t.Fatalf("read HTTP Access Log: %d %q %s", res.status, res.body, res.header)
	}
	var snapshot accessLogResponse
	if err := json.Unmarshal([]byte(res.body), &snapshot); err != nil {
		s.t.Fatal(err)
	}
	return snapshot
}

func setAccessCapture(s *seam, app string, enabled bool) {
	s.t.Helper()
	if res := s.do(http.MethodPut, accessLogPath(app), fmt.Sprintf(`{"enabled":%t}`, enabled), withToken(adminToken)); res.status != http.StatusNoContent {
		s.t.Fatalf("set capture: %d %s", res.status, res.body)
	}
}

func TestHTTPAccessLogOptInScopeAndTraffic(t *testing.T) {
	s := newSeam(t, withProxy())
	s.stop()
	s.proxy = proxy.New(slog.New(slog.DiscardHandler), func(host string) bool { return host == "tls.shop.example.test" })
	s.edges.Router = s.proxy
	s.start()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/upstream-redirect" {
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
			return
		}
		if r.Method == http.MethodPost {
			if body, _ := io.ReadAll(r.Body); string(body) != "payload-secret" || r.Header.Get("Authorization") != "Bearer header-secret" || r.Header.Get("Cookie") != "fixture=cookie-secret" || r.URL.RawQuery != "q=query-secret" {
				t.Error("logging changed the forwarded request")
			}
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("shop")
	otherApp := s.createApp("other")
	s.mustAddDomain(app, "tls.shop.example.test")
	if res := s.addRedirect(app, "redirect.example.test", "shop.example.test"); res.status != http.StatusCreated {
		t.Fatalf("add redirect: %d %s", res.status, res.body)
	}
	s.deployNow(app, "v1")
	s.deployNow(otherApp, "v1")
	s.proxy.Dashboard = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	s.proxy.ServeDashboard("dashboard.example.test")
	request := func(method, url, remote string, tlsRequest bool, want int) {
		t.Helper()
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader("payload-secret")
		}
		r := httptest.NewRequest(method, url, body)
		r.RemoteAddr = remote
		if tlsRequest {
			r.TLS = &tls.ConnectionState{}
		}
		if body != nil {
			r.Header.Set("Authorization", "Bearer header-secret")
			r.Header.Set("Cookie", "fixture=cookie-secret")
		}
		w := httptest.NewRecorder()
		s.proxy.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d, want %d", method, url, w.Code, want)
		}
	}
	get := func(host, path string, status int) {
		t.Helper()
		request(http.MethodGet, "http://"+host+path, "192.0.2.10:12345", false, status)
	}
	const shop = "shop.example.test"
	get(shop, "/before-enable", 201)
	if res := readAccessLog(s, app); !res.Available || res.Enabled || res.NodeName != "node" || len(res.Entries) != 0 {
		t.Fatalf("default log = %+v", res)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if res := s.do(method, accessLogPath(app), `{"enabled":true}`); res.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s: %d", method, res.status)
		}
	}
	if res := s.do(http.MethodPut, accessLogPath(app), `{}`, withToken(adminToken)); res.status != http.StatusBadRequest {
		t.Fatalf("missing preference: %d", res.status)
	}
	setAccessCapture(s, app, true)
	setAccessCapture(s, otherApp, true)
	if res := readAccessLog(s, app); !res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("enable backfilled: %+v", res)
	}
	s.proxy.TakeTraffic()
	request(http.MethodPost, "http://user-secret:password-secret@"+shop+"/hello%3Cb%3E?q=query-secret", "192.0.2.10:12345", false, 201)
	request(http.MethodGet, "https://tls.shop.example.test/upstream-redirect", "192.0.2.11:12345", true, 307)
	get("redirect.example.test", "/domain-redirect", 308)
	get("tls.shop.example.test", "/scheme-redirect", 308)
	get("unknown.example.test", "/unknown", 404)
	request(http.MethodGet, "https://dashboard.example.test/a-dashboard-page", "192.0.2.10:12345", true, 200)
	get("other.example.test", "/other-app", 201)
	res, err := http.Get(backend.URL + "/bypassed-proxy")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	put := fmt.Sprintf(`{"project_id":%q,"name":"shop","repo_url":"https://example.test/shop.git","port":8080,"rate_limit":{"requests_per_second":1,"burst":1}}`, s.project())
	if res := s.do(http.MethodPut, "/api/v1/apps/"+app, put, withToken(adminToken)); res.status != 200 {
		t.Fatalf("set rate limit: %d %s", res.status, res.body)
	}
	get(shop, "/permitted", 201)
	get(shop, "/rate-limited", 429)
	backend.Close()
	request(http.MethodGet, "http://"+shop+"/upstream-failed", "192.0.2.12:12345", false, 502)
	if got := s.proxy.TakeTraffic()[app]; got.Requests != 4 || got.Errors != 1 {
		t.Fatalf("Traffic = %+v, want 4 forwarded and 1 failure", got)
	}
	rows := readAccessLog(s, app).Entries
	want := []struct {
		method, domain, path string
		status               int
	}{
		{"POST", shop, "/hello<b>", 201}, {"GET", "tls.shop.example.test", "/upstream-redirect", 307},
		{"GET", shop, "/permitted", 201}, {"GET", shop, "/rate-limited", 429}, {"GET", shop, "/upstream-failed", 502},
	}
	if len(rows) != len(want) {
		t.Fatalf("captured: %+v", rows)
	}
	for i, row := range rows {
		if w := want[i]; row.Method != w.method || row.Domain != w.domain || row.Path != w.path || row.Status != w.status || row.At.IsZero() || row.FirstResponseMS < 0 {
			t.Errorf("row %d: %+v; want %+v", i, row, w)
		}
	}
	if rows := readAccessLog(s, otherApp).Entries; len(rows) != 1 || rows[0].Path != "/other-app" {
		t.Fatalf("other App: %+v", rows)
	}
	body := s.get(accessLogPath(app), withToken(adminToken)).body
	for _, excluded := range []string{"user-secret", "password-secret", "query-secret", "192.0.2.", "header-secret", "cookie-secret", "payload-secret"} {
		if strings.Contains(body, excluded) {
			t.Errorf("retained %q in %s", excluded, body)
		}
	}
	setAccessCapture(s, app, false)
	request(http.MethodGet, "http://"+shop+"/after-disable", "192.0.2.13:12345", false, 502)
	if res := readAccessLog(s, app); res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("disable did not purge: %+v", res)
	}
	setAccessCapture(s, app, true)
	if res := readAccessLog(s, app); !res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("re-enable replayed old rows: %+v", res)
	}
}

func TestHTTPAccessLogRecordsBeforeAnOpenResponseEnds(t *testing.T) {
	s := newSeam(t, withProxy())
	finished := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		select {
		case <-finished:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("stream")
	s.deployNow(app, "v1")
	setAccessCapture(s, app, true)
	listener := httptest.NewServer(s.proxy)
	t.Cleanup(listener.Close)
	defer close(finished)
	client := listener.Client()
	client.Timeout = 5 * time.Second
	r, err := http.NewRequest(http.MethodGet, listener.URL+"/open", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "stream.example.test"
	start := time.Now()
	res, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	untilHeaders := time.Since(start)
	rows := readAccessLog(s, app).Entries
	if res.StatusCode != 202 || len(rows) != 1 || rows[0].Status != 202 || rows[0].Path != "/open" || rows[0].FirstResponseMS < 0 || rows[0].FirstResponseMS > float64(untilHeaders)/float64(time.Millisecond) || rows[0].At.Before(start) {
		t.Fatalf("open response should already have one final row: status %d, rows %+v, headers after %s", res.StatusCode, rows, untilHeaders)
	}
}

func TestHTTPAccessLogEvictsAndOnlyPreferenceSurvivesRestart(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	send := func(host, path string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.proxy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+host+".example.test"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", host, w.Code)
		}
	}
	const name = "recent"
	app := s.createApp(name)
	s.deployNow(app, "v1")
	setAccessCapture(s, app, true)
	send(name, "/redeploy")
	s.deployNow(app, "v2")
	if rows := readAccessLog(s, app).Entries; len(rows) != 1 || rows[0].Path != "/redeploy" {
		t.Fatalf("history on redeploy: %+v", rows)
	}
	for i := range 201 {
		send(name, fmt.Sprintf("/new/%d", i))
	}
	send(name, "/"+strings.Repeat("x", 4096))
	rows := readAccessLog(s, app).Entries
	if len(rows) != 200 || rows[0].Path != "/new/2" || len(rows[199].Path) != 1024 {
		t.Fatalf("bounded rows: count %d", len(rows))
	}
	// Other Apps may fill the proxy, so an App's own limit isn't the only limit.
	for i := range 6 {
		name := fmt.Sprintf("many-%d", i)
		id := s.createApp(name)
		s.deployNow(id, "v1")
		setAccessCapture(s, id, true)
		for range 200 {
			send(name, "/fill")
		}
	}
	if rows := readAccessLog(s, app).Entries; len(rows) != 0 {
		t.Fatalf("proxy-wide eviction did not evict %d old rows", len(rows))
	}
	send(name, "/before-restart")
	s.restart()
	if res := readAccessLog(s, app); !res.Available || !res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("restart: %+v", res)
	}
	send(name, "/after-restart")
	if rows := readAccessLog(s, app).Entries; len(rows) != 1 || rows[0].Path != "/after-restart" {
		t.Fatalf("restart did not resume capture: %+v", rows)
	}
}

func TestHTTPAccessLogRestoresAnUndeployedAppsPreference(t *testing.T) {
	s := newSeam(t, withProxy())
	app := s.createApp("not-deployed")
	setAccessCapture(s, app, true)
	s.restart()
	if res := readAccessLog(s, app); !res.Available || !res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("restart lost the empty capture on the assigned Node: %+v", res)
	}
}

func TestHTTPAccessLogFollowsOnlyTheServingNode(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	const host = "remote-log.example.test"
	app := s.createApp("remote-log")
	s.deployNow(app, "v1")
	setAccessCapture(s, app, true)
	node, _, agent := s.readyAppNode("added-log-node")
	s.backendOn(node)
	if res := s.moveNode(app, node); res.status != http.StatusAccepted {
		t.Fatalf("request move: %d %s", res.status, res.body)
	}
	rec := httptest.NewRecorder()
	s.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+host+"/only-on-source", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("original proxy during move: %d", rec.Code)
	}
	original := readAccessLog(s, app)
	if !original.Available || !original.Enabled || original.NodeName != "node" || len(original.Entries) != 1 {
		t.Fatalf("moved before cutover: %+v", original)
	}

	s.builder.fail("candidate build failed")
	s.runQueued()
	if failed := readAccessLog(s, app); !failed.Available || failed.NodeName != "node" ||
		failed.Generation != original.Generation || len(failed.Entries) != 1 {
		t.Fatalf("failed move lost the source log: %+v", failed)
	}
	s.builder.fail("")
	if res := s.moveNode(app, node); res.status != http.StatusAccepted {
		t.Fatalf("retry move: %d %s", res.status, res.body)
	}
	s.runQueued()
	if got := agent.request(host); got.status != http.StatusOK {
		t.Fatalf("destination proxy: %+v", got)
	}
	moved := readAccessLog(s, app)
	if !moved.Available || !moved.Enabled || moved.NodeName != "added-log-node" || moved.Generation == original.Generation ||
		len(moved.Entries) != 1 || moved.Entries[0].Path != "/" || moved.Entries[0].Domain != host || moved.Entries[0].Status != http.StatusOK {
		t.Fatalf("destination mixed in source history or missed its first request: %+v", moved)
	}
	if got := s.throughProxy(host); got != http.StatusNotFound {
		t.Fatalf("first proxy after cutover: %d", got)
	}

	if res := s.moveNode(app, domain.FirstNodeID); res.status != http.StatusAccepted {
		t.Fatalf("move back: %d %s", res.status, res.body)
	}
	s.runQueued()
	if got := s.throughProxy(host); got != http.StatusOK {
		t.Fatalf("first proxy after moving back: %d", got)
	}
	if got := agent.request(host); got.status != http.StatusNotFound {
		t.Fatalf("added proxy after moving back: %+v", got)
	}
	if returned := readAccessLog(s, app); !returned.Available || !returned.Enabled || returned.NodeName != "node" ||
		returned.Generation == original.Generation || len(returned.Entries) != 1 || returned.Entries[0].Path != "/" {
		t.Fatalf("move back restored previously served rows: %+v", returned)
	}
}

func TestHTTPAccessLogDisableWaitsForTheDisconnectedMoveSource(t *testing.T) {
	s := withCloudflare(t, withProxy())
	const host = "shop.example.com"
	source, _, agent := s.readyAppNode("source")
	agent.publicIP.set(nodeBIP)
	s.onNode(source)
	_, upstream := s.backendOn(source)
	s.runtime.listenAt(upstream)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, host)
	s.deployNow(app, "v1")
	s.waitPointing(map[string]string{host: nodeBIP})
	setAccessCapture(s, app, true)
	if got := agent.requestAt(host, "/before-move", "192.0.2.1:1234"); got.status != http.StatusOK {
		t.Fatalf("source before move: %+v", got)
	}
	if before := readAccessLog(s, app); !before.Available || len(before.Entries) != 1 {
		t.Fatalf("source did not capture before move: %+v", before)
	}

	if res := s.moveNode(app, domain.FirstNodeID); res.status != http.StatusAccepted {
		t.Fatalf("request move: %d %s", res.status, res.body)
	}
	build := s.builder.hold()
	defer build.finish()
	live := s.runQueuedInBackground()
	build.started(t)
	agent.cut()
	s.nodeInList(source, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	build.finish()
	<-live

	if moved := readAccessLog(s, app); !moved.Available || !moved.Enabled || moved.NodeName != "node" || len(moved.Entries) != 0 {
		t.Fatalf("cutover did not isolate the destination: %+v", moved)
	}
	if got := agent.requestAt(host, "/during-retirement", "192.0.2.1:1234"); got.status != http.StatusOK {
		t.Fatalf("disconnected source is no longer serving: %+v", got)
	}
	s.onNode(domain.FirstNodeID)
	if other := s.createPrivateApp("other"); !readAccessLog(s, other).Available {
		t.Fatal("an unrelated App's confirmation depends on the move source")
	}
	if res := s.do(http.MethodPut, accessLogPath(app), `{"enabled":false}`, withToken(adminToken)); res.status != http.StatusAccepted {
		t.Fatalf("disable with the source disconnected: %d %s", res.status, res.body)
	}
	assertPending := func() {
		t.Helper()
		if log := readAccessLog(s, app); log.Available || log.Enabled || len(log.Entries) != 0 {
			t.Fatalf("reported purge before source acknowledged it: %+v", log)
		}
	}
	assertPending()
	s.restart()
	assertPending()
	s.reconnected(source, agent)
	deadline := time.Now().Add(5 * time.Second)
	for {
		log := readAccessLog(s, app)
		if log.Available && !log.Enabled && len(log.Entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("source did not confirm purge after reconnect: %+v", log)
		}
		time.Sleep(5 * time.Millisecond)
	}
	setAccessCapture(s, app, true)
	if got := s.throughProxy(host); got != http.StatusOK {
		t.Fatalf("destination after re-enable: %d", got)
	}
	if resumed := readAccessLog(s, app); !resumed.Available || len(resumed.Entries) != 1 || resumed.Entries[0].Path != "/" {
		t.Fatalf("re-enable did not start with only the new request: %+v", resumed)
	}
}

type heldAccessLogProxy struct {
	*proxy.Proxy
	read, release chan struct{}
}

func (p heldAccessLogProxy) ReadHTTPAccessLog(app, session string) service.HTTPAccessLogSnapshot {
	snapshot := p.Proxy.ReadHTTPAccessLog(app, session)
	close(p.read)
	<-p.release
	return snapshot
}

func TestHTTPAccessLogStalledLinkedReadDoesNotBlockChangesOrReturnStaleRows(t *testing.T) {
	for _, change := range []string{"disable", "move"} {
		t.Run(change, func(t *testing.T) {
			s := newSeam(t, withProxy())
			read, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			node, _, agent := s.readyAppNode("source", func(a *nodelink.Agent) {
				a.Proxy = heldAccessLogProxy{a.Proxy.(*proxy.Proxy), read, release}
			})
			s.onNode(node)
			_, upstream := s.backendOn(node)
			s.runtime.listenAt(upstream)
			app := s.createApp("shop")
			s.deployNow(app, "v1")
			setAccessCapture(s, app, true)
			if got := agent.requestAt("shop.example.test", "/before-change", "192.0.2.1:1234"); got.status != http.StatusOK {
				t.Fatalf("source before change: %+v", got)
			}
			s.onNode(domain.FirstNodeID)
			other, _ := s.liveApp("here")
			result := inBackground(func() response { return s.get(accessLogPath(app), withToken(adminToken)) })
			select {
			case <-read:
			case <-time.After(5 * time.Second):
				t.Fatal("linked log read did not reach the proxy")
			}

			changed := inBackground(func() response { return s.setEnabled(other, "here.example.test", false) })
			if res := waitFor(t, changed); res.status != http.StatusOK {
				t.Fatalf("unrelated Domain change: %d %s", res.status, res.body)
			}
			if got := s.throughProxy("here.example.test"); got != http.StatusNotFound {
				t.Fatalf("unrelated Domain still serves after being turned off: %d", got)
			}
			nodeName := "source"
			if change == "disable" {
				disabled := inBackground(func() response {
					return s.do(http.MethodPut, accessLogPath(app), `{"enabled":false}`, withToken(adminToken))
				})
				if res := waitFor(t, disabled); res.status != http.StatusNoContent {
					t.Fatalf("disable during stalled read: %d %s", res.status, res.body)
				}
			} else {
				moved := inBackground(func() response { return s.moveNode(app, domain.FirstNodeID) })
				if res := waitFor(t, moved); res.status != http.StatusAccepted {
					t.Fatalf("move during stalled read: %d %s", res.status, res.body)
				}
				s.runQueued()
				nodeName = "node"
			}
			unblock()
			res := waitFor(t, result)
			var log accessLogResponse
			if res.status != http.StatusOK || json.Unmarshal([]byte(res.body), &log) != nil ||
				log.NodeName != nodeName || log.Available || len(log.Entries) != 0 || log.Enabled != (change == "move") {
				t.Fatalf("stalled read returned stale state after %s: %d %s", change, res.status, res.body)
			}
		})
	}
}

func TestHTTPAccessLogPurgesAfterAnUnconfirmedDisableOnAnAddedNode(t *testing.T) {
	s := newSeam(t)
	const host = "remote-log.example.test"
	app, node, agent := s.liveOnAppNode("remote-log")
	send := func(target string) {
		t.Helper()
		if got := agent.requestAt(host, target, "192.0.2.77:1234"); got.status != http.StatusOK {
			t.Fatalf("added App Node %s: %+v", target, got)
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if res := s.do(method, accessLogPath(app), `{"enabled":true}`); res.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s: %d", method, res.status)
		}
	}
	send("/before-enable")
	if log := readAccessLog(s, app); !log.Available || log.Enabled || len(log.Entries) != 0 {
		t.Fatalf("linked capture was not initially off: %+v", log)
	}
	setAccessCapture(s, app, true)
	send("/first%3Cb%3E?secret=hidden")
	first := readAccessLog(s, app)
	if !first.Available || !first.Enabled || len(first.Entries) != 1 || first.Entries[0].Path != "/first<b>" {
		t.Fatalf("linked log did not contain just the sanitized request: %+v", first)
	}

	s.deployNow(app, "v2")
	send("/after-redeploy")
	redeployed := readAccessLog(s, app)
	if redeployed.Generation != first.Generation || len(redeployed.Entries) != 2 || redeployed.Entries[1].Path != "/after-redeploy" {
		t.Fatalf("same-Node redeploy lost history: %+v", redeployed)
	}
	for i := range 201 {
		send(fmt.Sprintf("/bounded-%03d", i))
	}
	if bounded := readAccessLog(s, app); len(bounded.Entries) != 200 || bounded.Entries[0].Path != "/bounded-001" {
		t.Fatalf("linked proxy did not evict the oldest rows (got %d)", len(bounded.Entries))
	}
	s.usageMinute()
	points := s.usage("/api/v1/apps/"+app+"/usage", "1h").Buckets
	if latest := points[len(points)-1]; val(latest.Requests) != 204 || val(latest.Errors) != 0 {
		t.Fatalf("Traffic no longer counted the requests through the linked proxy: %+v", latest)
	}

	agent.cut()
	s.nodeInList(node, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	if lost := readAccessLog(s, app); lost.Available || !lost.Enabled || lost.NodeName != "node-b" || len(lost.Entries) != 0 {
		t.Fatalf("unreachable Node presented stale output or lost the preference: %+v", lost)
	}
	if res := s.do(http.MethodPut, accessLogPath(app), `{"enabled":false}`, withToken(adminToken)); res.status != http.StatusAccepted {
		t.Fatalf("unconfirmed disable: %d %s", res.status, res.body)
	}
	send("/while-disconnected")
	if lost := readAccessLog(s, app); lost.Available || lost.Enabled || len(lost.Entries) != 0 {
		t.Fatalf("disable preference not saved or purge reported before confirmation: %+v", lost)
	}

	s.restart() // The previous proxy process still has its buffer.
	s.reconnected(node, agent)
	deadline := time.Now().Add(5 * time.Second)
	for {
		disabled := readAccessLog(s, app)
		if disabled.Available && !disabled.Enabled && len(disabled.Entries) == 0 {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("recovery did not confirm purge: %+v", disabled)
		}
		time.Sleep(5 * time.Millisecond)
	}
	send("/while-disabled")
	setAccessCapture(s, app, true)
	send("/after-re-enable")
	resumed := readAccessLog(s, app)
	if !resumed.Available || !resumed.Enabled || resumed.Generation == first.Generation ||
		len(resumed.Entries) != 1 || resumed.Entries[0].Path != "/after-re-enable" {
		t.Fatalf("re-enable restored old rows or missed the new one: %+v", resumed)
	}
	setAccessCapture(s, app, false)
	if disabled := readAccessLog(s, app); !disabled.Available || disabled.Enabled || len(disabled.Entries) != 0 {
		t.Fatalf("connected Node did not confirm disable and purge: %+v", disabled)
	}
}

func TestHTTPAccessLogDoesNotRestoreInFlightResponsesAfterPurge(t *testing.T) {
	s := newSeam(t, withProxy())
	reached, release := make(chan struct{}), make(chan struct{}, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(reached)
		select {
		case <-release:
			w.WriteHeader(http.StatusAccepted)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(backend.Close)
	defer close(release)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("pending-response")
	s.deployNow(app, "v1")
	setAccessCapture(s, app, true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	status := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		s.proxy.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://pending-response.example.test/old", nil))
		status <- w.Code
	}()
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	setAccessCapture(s, app, false)
	setAccessCapture(s, app, true)
	release <- struct{}{}
	select {
	case got := <-status:
		if got != http.StatusAccepted {
			t.Fatalf("the old request should finish forwarding: %d", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if res := readAccessLog(s, app); !res.Enabled || len(res.Entries) != 0 {
		t.Fatalf("an in-flight response entered a new generation: %+v", res)
	}
}
