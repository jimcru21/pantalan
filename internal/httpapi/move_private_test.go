package httpapi_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

// A fake bridge maps a container on its Project network to a local test App.
type moveBridge struct {
	runtime *fakeRuntime
	address netip.Addr
}

func (b moveBridge) ProjectAddress(_ context.Context, container, project string) (string, netip.Addr, error) {
	if network, alias := b.runtime.networkOf(container); network != project || alias != "web" {
		return "", netip.Addr{}, errors.New("the App is not reachable by its Internal name")
	}
	return "lo", b.address, nil
}

func TestPrivateRelayProbeRequiresAConnectedAppNode(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) {
		cfg.privateSocket = func(*service.PrivateApps) error { return nil }
	})
	id, secret := s.addAppNode()
	docker := newFakeNodeDocker(t)
	agent := s.startNodeAgent(secret, "node-b", withDocker(docker.socket))
	s.nodeInList(id, `{"id":"`+id+`","status":{"level":"ok","reasons":["Healthy"]}}`)
	probe := func(token string) int {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/node-agent/private", nil)
		r.Proto, r.ProtoMajor, r.ProtoMinor = "HTTP/2.0", 2, 0
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		(*s.handler.Load()).ServeHTTP(w, r)
		return w.Code
	}
	if status := probe(secret); status != http.StatusNoContent {
		t.Fatalf("probe from connected App Node = %d, want 204", status)
	}
	if status := probe(adminToken); status != http.StatusUnauthorized {
		t.Fatalf("probe with Admin Token = %d, want 401", status)
	}
	agent.stop()
	s.nodeInList(id, `{"id":"`+id+`","status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	if status := probe(secret); status != http.StatusServiceUnavailable {
		t.Fatalf("probe from disconnected App Node = %d, want 503", status)
	}
}

func TestPrivateAppTrafficFollowsTheLiveNodeAfterMoveCutover(t *testing.T) {
	var private *service.PrivateApps
	s := newSeam(t, func(cfg *seamConfig) {
		cfg.privateSocket = func(p *service.PrivateApps) error { private = p; return nil }
	})
	project := s.project()
	s.createPrivateApp("caller") // the first Node participates in this Project

	serve := func(address, name string) netip.AddrPort {
		t.Helper()
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, name)
		}))
		server.Listener.Close()
		server.Listener = listener
		server.Start()
		t.Cleanup(server.Close)
		return listener.Addr().(*net.TCPAddr).AddrPort()
	}
	oldAddr := serve("127.0.0.1:0", "old")
	newAddr := serve(fmt.Sprintf("127.0.0.2:%d", oldAddr.Port()), "new")
	add := func(name string, addr netip.AddrPort) (string, *fakeNodeAgent) {
		t.Helper()
		id, secret := s.addAppNode()
		docker := newFakeNodeDocker(t)
		runtime := s.appNode(id)
		runtime.listenAt(addr.String())
		agent := s.startNodeAgent(secret, name, withDocker(docker.socket), func(a *nodelink.Agent) {
			a.ProjectStream = nodeinfo.DialProject(moveBridge{runtime: runtime, address: addr.Addr()})
		})
		s.nodeInList(id, `{"can_place_app":true}`)
		return id, agent
	}
	from, oldAgent := add("old", oldAddr)
	to, _ := add("new", newAddr)
	body := fmt.Sprintf(`{"project_id":%q,"node_id":%q,"name":"web","repo_url":"https://example.test/acme/web.git","port":%d,"rate_limit":{"requests_per_second":1,"burst":1}}`,
		project, from, oldAddr.Port())
	created := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("create the App = %d %q", created.status, created.body)
	}
	app := field(t, created, "id").(string)
	s.mustAddDomain(app, "web.example.test")
	s.deployNow(app, "v1")
	for _, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		if got := oldAgent.request("web.example.test"); got.status != want {
			t.Fatalf("public request = %d, want %d", got.status, want)
		}
	}

	throughRelay := func(source, want string) {
		t.Helper()
		conn, err := private.Dial(t.Context(), source, project, app, int(oldAddr.Port()))
		if err != nil {
			t.Fatalf("connect to web through the private relay: %v", err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: web\r\nConnection: close\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Fatalf("private App returned %q (%v), want %q", data, err, want)
		}
	}
	throughRelay(domain.FirstNodeID, "old")
	refuseCommit := func() error {
		runtime := s.appNode(to)
		for _, candidate := range runtime.containersOf(app) {
			if _, alias := runtime.networkOf(candidate); alias == "web" {
				t.Error("the candidate claimed the destination's canonical alias before commit")
			}
		}
		throughRelay(to, "old")
		return errors.New("placement cannot commit")
	}
	s.deploymentReads.refuseMoveCommit.Store(&refuseCommit)
	if got := s.moveNode(app, to); got.status != http.StatusAccepted {
		t.Fatalf("first move = %d %q", got.status, got.body)
	}
	s.runQueued()
	if s.deploymentReads.refuseMoveCommit.Load() != nil {
		t.Fatal("the move never attempted its placement transaction")
	}
	throughRelay(domain.FirstNodeID, "old")
	if got := s.moveNode(app, to); got.status != http.StatusAccepted {
		t.Fatalf("move = %d %q", got.status, got.body)
	}
	held := s.builder.hold()
	defer held.finish()
	done := s.runQueuedInBackground()
	held.started(t)
	throughRelay(domain.FirstNodeID, "old")
	held.finish()
	<-done
	throughRelay(domain.FirstNodeID, "new")
}
