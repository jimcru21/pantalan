package httpapi_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

type stubSSHStatus domain.SSHStatus

func (s stubSSHStatus) ReadSSHStatus(context.Context) domain.SSHStatus {
	return domain.SSHStatus(s)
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

func agentSSHStatus(role domain.NodeRole) stubSSHStatus {
	if role == domain.NodeRoleApp {
		return stubSSHStatus{State: domain.SSHAvailable, Ports: &[]int{2201}, Password: domain.SSHAllowed, Root: domain.SSHDisabled}
	}
	return stubSSHStatus{State: domain.SSHAvailable, Ports: &[]int{2202}, Password: domain.SSHConditional, Root: domain.SSHConditional}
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
