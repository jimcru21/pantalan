package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

func TestAppIPBanFollowsMoveAndReconcilesAfterDisconnect(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("shop")
	s.deployNow(app, "v1")
	put := func(id, name, extra string) {
		t.Helper()
		body := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":%q,"port":8080%s}`, s.project(), name, "https://example.test/"+name+".git", extra)
		if got := s.do(http.MethodPut, "/api/v1/apps/"+id, body, withToken(adminToken)); got.status != http.StatusOK {
			t.Fatalf("PUT App: %d %s", got.status, got.body)
		}
	}
	const enabled = `,"rate_limit":{"requests_per_second":1,"burst":1},"ip_bans":true`
	put(app, "shop", enabled)
	blog := s.createApp("blog")
	s.deployNow(blog, "v1")
	put(blog, "blog", enabled)
	const host = "shop.example.test"
	localFrom := func(host, addr string) proxied {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.RemoteAddr = addr
		s.proxy.ServeHTTP(w, req)
		return proxied{status: w.Code, retryAfter: w.Header().Get("Retry-After")}
	}
	local := func(host string) proxied { return localFrom(host, "192.0.2.1:1234") }
	ban := func(request func() proxied) {
		t.Helper()
		if got := request(); got.status != http.StatusOK {
			t.Fatalf("first request = %+v, want 200", got)
		}
		for range 29 {
			if got := request(); got.status != 429 || got.retryAfter != "1" {
				t.Fatalf("ordinary rejection = %+v", got)
			}
		}
		if got := request(); got.status != 429 || got.retryAfter != "600" {
			t.Fatalf("ban trigger = %+v", got)
		}
	}
	beforeBan := time.Now()
	ban(func() proxied { return local(host) })
	afterBan := time.Now()
	ban(func() proxied { return local("blog.example.test") })
	node, secret := s.addAppNode()
	docker := newFakeNodeDocker(t)
	const lateAddr = "192.0.2.42:1234"
	var detect, observe sync.Once
	agent := s.startNodeAgent(secret, "destination", withDocker(docker.socket), func(a *nodelink.Agent) {
		proxy := a.Proxy.(banSyncRouter)
		a.Proxy = &cutoverBanRouter{banSyncRouter: proxy, app: app, detect: &detect, observe: &observe, activate: func() {
			for range 31 {
				localFrom(host, lateAddr)
			}
			if got := localFrom(host, lateAddr); got.status != 429 || got.retryAfter == "1" {
				t.Errorf("source did not detect the ban during destination preparation: %+v", got)
			}
		}, served: func() {
			req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
			req.RemoteAddr = lateAddr
			w := httptest.NewRecorder()
			proxy.(http.Handler).ServeHTTP(w, req)
			if retry := w.Header().Get("Retry-After"); w.Code != 429 || retry == "" || retry == "1" {
				t.Errorf("destination first served without the new source ban: %d, Retry-After %q", w.Code, retry)
			}
		}}
	})
	s.nodeInList(node, `{"status":{"level":"ok","reasons":["Healthy"]}}`)
	s.backendOn(node)
	if got := s.moveNode(app, node); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %s", got.status, got.body)
	}
	if got := local(host); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("source during move = %+v", got)
	}
	s.runQueued()
	remote := func() proxied { return agent.request(host) }
	if got := remote(); got.status != 429 || got.retryAfter == "1" || got.retryAfter == "" {
		t.Fatalf("destination at cutover = %+v", got)
	}
	const ip = "192.0.2.1"
	list := func(filter, status string) domain.AppBanView {
		t.Helper()
		path := "/api/v1/bans"
		if filter != "" {
			path = "/api/v1/nodes/" + filter + "/bans"
		}
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			r := s.get(path, withToken(adminToken))
			var view struct{ Apps []domain.AppBanView }
			if r.status == 200 && json.Unmarshal([]byte(r.body), &view) == nil {
				for _, ban := range view.Apps {
					if ban.AppID == app && ban.IP == ip && string(ban.Nodes[node]) == status {
						return ban
					}
				}
			}
			if time.Now().After(until) {
				t.Fatalf("Bans want %s: %d %s", status, r.status, r.body)
			}
		}
	}
	moved := list(node, "confirmed")
	if origin := moved.Origins[domain.FirstNodeID]; origin.NodeName == "" ||
		moved.ExpiresAt.Before(beforeBan.Add(domain.AppBanDuration)) ||
		moved.ExpiresAt.After(afterBan.Add(domain.AppBanDuration)) {
		t.Fatalf("move changed the original ban: %+v", moved)
	}
	agent.cut()
	list("", "unreachable")
	if got := remote(); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("disconnected destination = %+v", got)
	}
	path := "/api/v1/nodes/" + node + "/bans/apps/" + app + "/" + ip
	if r := s.do(http.MethodDelete, path, "", withToken(adminToken)); r.status != 401 {
		t.Fatalf("Admin Token unban = %d %s", r.status, r.body)
	}
	if r := s.do(http.MethodDelete, path, "", withSession(s.signedIn())); r.status != 204 {
		t.Fatalf("session unban = %d %s", r.status, r.body)
	}
	list(node, "pending_removal")
	if got := local("blog.example.test"); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("lifting the Shop ban affected the Blog ban: %+v", got)
	}
	s.restart()
	list(node, "pending_removal")
	agent.reconnect()
	agent.waitServes(host, http.StatusOK)
	agent.cut()
	for range 30 {
		remote()
	}
	if got := remote(); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("new detection while disconnected = %+v", got)
	}
	agent.restartProcess()
	agent.waitServes(host, http.StatusTooManyRequests)
	if got := remote(); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("offline detection after agent restart = %+v", got)
	}
	list(node, "confirmed")
	put(app, "shop", `,"ip_bans":false`)
	if got := remote(); got.status != 200 {
		t.Fatalf("disabled IP ban remained in effect: %+v", got)
	}
	if got := remote(); got.status != 429 || got.retryAfter != "1" {
		t.Fatalf("disable IP bans should keep ordinary throttling: %+v", got)
	}
	put(app, "shop", `,"ip_bans":true`)
	for range 30 {
		remote()
	}
	if got := remote(); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("re-enabled IP bans = %+v", got)
	}
	put(app, "shop", `,"rate_limit":null`)
	if got := remote(); got.status != 200 {
		t.Fatalf("disable rate limiting = %+v", got)
	}
}

func TestAppIPBanReportsFromDisconnectedSourceAfterDNSRetiresIt(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	s.publicIP.set(publicIP)
	s.cloudflareToken("cf-token")
	if r := s.saveCloudflareToken("cf-token"); r.status != http.StatusOK {
		t.Fatalf("connect Cloudflare: %d %s", r.status, r.body)
	}
	from, _, old := s.readyAppNode("source")
	old.publicIP.set(nodeBIP)
	s.backendOn(from)
	s.onNode(from)
	const host = "shop.example.com"
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, host)
	s.deployNow(app, "")
	appPath := "/api/v1/apps/" + app
	body := fmt.Sprintf(`{"project_id":%q,"name":"shop","repo_url":"https://example.test/shop.git","port":8080,"rate_limit":{"requests_per_second":1,"burst":1},"ip_bans":true}`, s.project())
	if r := s.do(http.MethodPut, appPath, body, withToken(adminToken)); r.status != http.StatusOK {
		t.Fatalf("enable App bans: %d %s", r.status, r.body)
	}
	s.waitPointing(map[string]string{host: nodeBIP})
	s.cloudflare.fail("unavailable")
	if r := s.moveNode(app, domain.FirstNodeID); r.status != http.StatusAccepted {
		t.Fatalf("queue move: %d %s", r.status, r.body)
	}
	s.runQueued()
	if r := s.get(appPath, withToken(adminToken)); field(t, r, "node_id") != domain.FirstNodeID {
		t.Fatalf("destination did not take over: %s", r.body)
	}
	old.cut()
	s.nodeInList(from, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	for range 31 {
		old.request(host)
	}
	if got := old.request(host); got.status != 429 || got.retryAfter == "" || got.retryAfter == "1" {
		t.Fatalf("disconnected source did not ban on its cached route: %+v", got)
	}

	s.cloudflare.fail("")
	if r := s.do(http.MethodPost, appPath+"/domains/"+host+"/dns-record/replace", "", withToken(adminToken)); r.status != http.StatusOK {
		t.Fatalf("settle DNS while the source is disconnected: %d %s", r.status, r.body)
	}
	s.waitPointing(map[string]string{host: publicIP})
	const tooLate = "192.0.2.43:1234"
	for range 31 {
		old.requestFrom(host, tooLate)
	}
	if got := old.requestFrom(host, tooLate); got.status != 429 || got.retryAfter == "1" {
		t.Fatalf("the stale proxy did not queue a post-retirement detection: %+v", got)
	}
	s.restart()
	old.reconnect()
	old.waitServes(host, http.StatusNotFound)
	for until := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r := s.get("/api/v1/bans", withToken(adminToken))
		var list struct{ Apps []domain.AppBanView }
		if r.status == 200 && json.Unmarshal([]byte(r.body), &list) == nil &&
			len(list.Apps) == 1 && list.Apps[0].AppID == app && list.Apps[0].Origins[from].NodeName == "source" &&
			list.Apps[0].Nodes[domain.FirstNodeID] == domain.BanConfirmed {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("retired source's queued detection never reconciled: %d %s", r.status, r.body)
		}
	}
}

type banSyncRouter interface {
	service.Router
	SyncAppBans(string, domain.AppBanPolicy) (domain.AppBanReport, error)
}

type cutoverBanRouter struct {
	banSyncRouter
	app      string
	activate func()
	served   func()
	detect   *sync.Once
	observe  *sync.Once
}

func (r *cutoverBanRouter) SyncAppBans(app string, policy domain.AppBanPolicy) (domain.AppBanReport, error) {
	if app == r.app {
		r.detect.Do(r.activate)
	}
	return r.banSyncRouter.SyncAppBans(app, policy)
}

func (r *cutoverBanRouter) SetAppRoutes(table []service.NodeDomain) {
	r.banSyncRouter.SetAppRoutes(table)
	for _, entry := range table {
		if entry.AppID == r.app && entry.Upstream != "" {
			r.observe.Do(r.served)
		}
	}
}

type legacyAppBanRouter struct{ service.Router }

type unconfirmedAppBanRouter struct{ service.Router }

func (unconfirmedAppBanRouter) SyncAppBans(string, domain.AppBanPolicy) (domain.AppBanReport, error) {
	return domain.AppBanReport{}, nil
}

type disconnectingAppBanRouter struct {
	service.Router
	cut func()
}

func (r disconnectingAppBanRouter) SyncAppBans(string, domain.AppBanPolicy) (domain.AppBanReport, error) {
	r.cut()
	return domain.AppBanReport{}, context.Canceled
}

func TestAppIPBanMoveRequiresDestinationConfirmationOnlyWhenOptedIn(t *testing.T) {
	for _, destination := range []string{"old agent", "unconfirmed enforcement", "unreachable"} {
		t.Run(destination, func(t *testing.T) {
			s := newSeam(t, withProxy())
			backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Cleanup(backend.Close)
			s.runtime.listenAt(backend.Listener.Addr().String())
			app := s.createApp("shop")
			s.deployNow(app, "v1")
			path := "/api/v1/apps/" + app
			put := func(optedIn bool) {
				t.Helper()
				body := fmt.Sprintf(`{"project_id":%q,"name":"shop","repo_url":"https://example.test/shop.git","port":8080,"rate_limit":{"requests_per_second":1,"burst":1},"ip_bans":%t}`, s.project(), optedIn)
				if r := s.do(http.MethodPut, path, body, withToken(adminToken)); r.status != 200 {
					t.Fatalf("PUT App = %d %s", r.status, r.body)
				}
			}
			put(true)
			const host = "shop.example.test"
			for range 31 {
				s.throughProxy(host)
			}
			node, secret := s.addAppNode()
			docker := newFakeNodeDocker(t)
			var agent *fakeNodeAgent
			agent = s.startNodeAgent(secret, "destination", withDocker(docker.socket), func(a *nodelink.Agent) {
				switch destination {
				case "old agent":
					a.Proxy = legacyAppBanRouter{a.Proxy}
				case "unconfirmed enforcement":
					a.Proxy = unconfirmedAppBanRouter{a.Proxy}
				case "unreachable":
					a.Proxy = disconnectingAppBanRouter{a.Proxy, func() { agent.cut() }}
				}
			})
			s.nodeInList(node, `{"status":{"level":"ok","reasons":["Healthy"]}}`)
			s.backendOn(node)
			if r := s.moveNode(app, node); r.status != 202 {
				t.Fatalf("queue move = %d %s", r.status, r.body)
			}
			s.runQueued()
			if r := s.get(path, withToken(adminToken)); field(t, r, "node_id") != domain.FirstNodeID {
				t.Fatalf("unconfirmed destination took over: %s", r.body)
			}
			if got := s.throughProxy(host); got != 429 {
				t.Fatalf("serving Node stopped enforcing = %d", got)
			}
			if got := agent.request(host); got.status != 404 {
				t.Fatalf("unconfirmed destination is serving: %+v", got)
			}

			if destination == "unreachable" {
				s.nodeInList(node, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
				agent.reconnect()
				s.nodeInList(node, `{"status":{"level":"ok","reasons":["Healthy"]}}`)
			}
			put(false)
			if r := s.moveNode(app, node); r.status != 202 {
				t.Fatalf("queue ordinary move = %d %s", r.status, r.body)
			}
			s.runQueued()
			if r := s.get(path, withToken(adminToken)); field(t, r, "node_id") != node {
				t.Fatalf("ordinary move failed: %s", r.body)
			}
			if got := agent.request(host); got.status != 200 {
				t.Fatalf("ordinary destination = %+v", got)
			}
		})
	}
}
