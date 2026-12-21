package httpapi_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

type stubSSHStatus struct {
	mu     sync.Mutex
	status domain.SSHStatus
}

func (s *stubSSHStatus) ReadSSHStatus(context.Context) domain.SSHStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *stubSSHStatus) ChangeSSH(_ context.Context, req service.SSHChangeRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Action != domain.SSHApply || req.Password != domain.SSHDisable || s.status.Change != nil {
		return domain.ErrConflict
	}
	s.status.Password = domain.SSHDisabled
	s.status.Change = &domain.SSHChange{ID: "password", State: domain.SSHChangePending}
	return nil
}

func firstNodeSSHStatus(t *testing.T) sshstatus.Helper {
	t.Helper()
	path := filepath.Join(shortDir(t), "ssh.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			json.NewEncoder(conn).Encode(domain.SSHStatus{
				State: domain.SSHAvailable, Ports: &[]int{2200}, Password: domain.SSHDisabled, Root: domain.SSHKeyOnly,
			})
			conn.Close()
		}
	}()
	return sshstatus.Helper{Socket: path}
}

func agentSSHStatus(role domain.NodeRole) *stubSSHStatus {
	if role == domain.NodeRoleApp {
		return &stubSSHStatus{status: domain.SSHStatus{State: domain.SSHAvailable, Ports: &[]int{2201}, Password: domain.SSHAllowed, Root: domain.SSHDisabled}}
	}
	return &stubSSHStatus{status: domain.SSHStatus{State: domain.SSHAvailable, Ports: &[]int{2202}, Password: domain.SSHConditional, Root: domain.SSHConditional}}
}

func TestSSHSignInChangeOnlyReachesTheSelectedAppNode(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) {
		cfg.sshStatus = &stubSSHStatus{status: domain.SSHStatus{State: domain.SSHAvailable, Password: domain.SSHAllowed}}
	})
	app, _, agent := s.readyAppNode("ssh-app")
	build, _, _ := s.readyBuildNode("ssh-build")
	session := withSession(s.signedIn())
	path := func(id string) string { return "/api/v1/nodes/" + id + "/ssh" }
	apply := func(id string, want int) {
		t.Helper()
		got := s.do(http.MethodPost, path(id)+"/apply", `{"password":"disable"}`, session, s.dashboardOrigin())
		if got.status != want {
			t.Fatalf("apply to %s = %d, want %d", id, got.status, want)
		}
	}
	const local = `{"state":"available","password":"allowed"}`
	apply("missing", http.StatusNotFound)
	apply(app, http.StatusNoContent)
	assertJSON(t, "App Node pending", s.get(path(app), session), http.StatusOK,
		`{"state":"available","ports":[2201],"password":"disabled","root":"disabled","change":{"id":"password","state":"pending"}}`)
	assertJSON(t, "Build Node unchanged", s.get(path(build), session), http.StatusOK,
		`{"state":"available","ports":[2202],"password":"conditional","root":"conditional"}`)
	assertJSON(t, "local Node unchanged", s.get(path("node"), session), http.StatusOK, local)
	apply(app, http.StatusConflict)
	agent.cut()
	apply(app, http.StatusServiceUnavailable)
	assertJSON(t, "no local fallback", s.get(path("node"), session), http.StatusOK, local)
}

func TestSSHSignInChangesRequireTheDashboardSession(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	for _, tc := range []struct{ action, body string }{
		{"apply", `{"root":"disable"}`},
		{"apply", `{"password":"disable"}`},
		{"apply", `{"password":"remove_restriction"}`},
		{"confirm", `{"id":"previous-change"}`},
		{"revert", `{"id":"previous-change"}`},
	} {
		action, body := tc.action, tc.body
		path := "/api/v1/nodes/node/ssh/" + action
		for _, opts := range [][]option{nil, {withToken(adminToken)}, {session, withToken(adminToken)}} {
			if got := s.do(http.MethodPost, path, body, opts...); got.status != http.StatusUnauthorized {
				t.Errorf("%s without a Dashboard session alone = %d, want 401", action, got.status)
			}
		}
		if got := s.do(http.MethodPost, path, body, session, withHeader("Origin", "https://other.example")); got.status != http.StatusForbidden {
			t.Errorf("%s across origins = %d, want 403", action, got.status)
		}
		if got := s.do(http.MethodPost, path, body, session, s.dashboardOrigin()); got.status != http.StatusServiceUnavailable {
			t.Errorf("%s %s with a Dashboard session and no root helper = %d, want 503", action, body, got.status)
		}
	}
	for _, body := range []string{
		`{"root":"disable","password":"disable"}`, `{"password":"allow"}`,
	} {
		if got := s.do(http.MethodPost, "/api/v1/nodes/node/ssh/apply", body, session, s.dashboardOrigin()); got.status != http.StatusBadRequest {
			t.Errorf("apply %s = %d, want 400", body, got.status)
		}
	}
}

func TestSSHSignInStatusUsesTheSelectedNode(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) { cfg.sshStatus = firstNodeSSHStatus(t) })
	app, _, _ := s.readyAppNode("ssh-app")
	build, _, agent := s.readyBuildNode("ssh-build")
	path := func(id string) string { return "/api/v1/nodes/" + id + "/ssh" }

	session := withSession(s.signedIn())
	for _, cred := range []option{withToken(adminToken), session} {
		assertJSON(t, "first Node SSH status", s.get(path("node"), cred), http.StatusOK,
			`{"state":"available","ports":[2200],"password":"disabled","root":"key_only"}`)
		assertJSON(t, "App Node SSH status", s.get(path(app), cred), http.StatusOK,
			`{"state":"available","ports":[2201],"password":"allowed","root":"disabled"}`)
		assertJSON(t, "Build Node SSH status", s.get(path(build), cred), http.StatusOK,
			`{"state":"available","ports":[2202],"password":"conditional","root":"conditional"}`)
	}
	if got := s.get(path("node")); got.status != http.StatusUnauthorized {
		t.Errorf("anonymous SSH status = %d, want 401", got.status)
	}
	if got := s.get(path("missing"), withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("unknown Node = %d, want 404", got.status)
	}
	if got := s.do(http.MethodPut, path("node"), `{"password":"allowed"}`, session); got.status != http.StatusMethodNotAllowed {
		t.Errorf("changing SSH status = %d, want 405", got.status)
	}

	agent.cut()
	assertJSON(t, "disconnected Node SSH status", s.get(path(build), withToken(adminToken)), http.StatusOK,
		`{"state":"unavailable"}`)
	agent.reconnect()
	s.nodeInList(build, readyNode(build, "ssh-build"))
	assertJSON(t, "reconnected Node SSH status", s.get(path(build), withToken(adminToken)), http.StatusOK,
		`{"state":"available","ports":[2202],"password":"conditional","root":"conditional"}`)
}
