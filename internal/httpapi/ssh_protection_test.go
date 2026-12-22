package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/sshprotection"
)

type protectionNode struct {
	mu      sync.Mutex
	on      bool
	bans    []string
	state   domain.SSHProtectionState
	problem string
}

func (n *protectionNode) SSHProtection(_ context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch action {
	case domain.SSHProtectionEnable:
		n.on = true
	case domain.SSHProtectionDisable:
		n.on = false
	case domain.SSHProtectionUnban:
		n.bans = slices.DeleteFunc(n.bans, func(ban string) bool { return ban == ip.String() })
	}
	if n.on {
		state := n.state
		if state == "" {
			state = domain.SSHProtectionOn
		}
		return domain.SSHProtection{State: state, Managed: true, Ports: []int{2222}, ActiveBans: slices.Clone(n.bans), Problem: n.problem}
	}
	return domain.SSHProtection{State: domain.SSHProtectionOff}
}

func firstProtectionNode(t *testing.T) sshprotection.Helper {
	t.Helper()
	path := filepath.Join(shortDir(t), "protect.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	var node protectionNode
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			scanner := bufio.NewScanner(conn)
			if scanner.Scan() {
				action, addr, _ := strings.Cut(scanner.Text(), " ")
				ip, _ := netip.ParseAddr(addr)
				json.NewEncoder(conn).Encode(node.SSHProtection(t.Context(), domain.SSHProtectionAction(action), ip))
			}
			conn.Close()
		}
	}()
	return sshprotection.Helper{Socket: path}
}

func TestSSHProtectionChangesOnlyTheSelectedNode(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) { cfg.sshProtection = firstProtectionNode(t) })
	app, appSecret := s.addAppNode()
	s.startNodeAgent(appSecret, "protected-app", func(a *nodelink.Agent) { a.SSHProtection = &protectionNode{} })
	build, buildSecret := s.addBuildNode()
	agent := s.startNodeAgent(buildSecret, "protected-build", func(a *nodelink.Agent) { a.SSHProtection = &protectionNode{} })
	s.nodeInList(app, `{"id":"`+app+`","role":"app","name":"protected-app","status":{"level":"ok","reasons":["Healthy"]}}`)
	s.nodeInList(build, readyNode(build, "protected-build"))
	path := func(id string) string { return "/api/v1/nodes/" + id + "/ssh/protection" }
	session := withSession(s.signedIn())
	const on = `{"state":"on","managed":true,"ports":[2222]}`
	const off = `{"state":"off"}`

	assertJSON(t, "enable first Node", s.do(http.MethodPost, path("node")+"/enable", "", session), http.StatusOK, on)
	assertJSON(t, "App Node stays off", s.get(path(app), session), http.StatusOK, off)
	assertJSON(t, "enable Build Node", s.do(http.MethodPost, path(build)+"/enable", "", session), http.StatusOK, on)
	assertJSON(t, "disable first Node", s.do(http.MethodPost, path("node")+"/disable", "", session), http.StatusOK, off)
	assertJSON(t, "Build Node stays on", s.get(path(build), withToken(adminToken)), http.StatusOK, on)
	agent.cut()
	assertJSON(t, "disconnected Build Node", s.get(path(build), session), http.StatusOK, `{"state":"unavailable"}`)
	assertJSON(t, "cannot disable disconnected Build Node", s.do(http.MethodPost, path(build)+"/disable", "", session), http.StatusOK, `{"state":"unavailable"}`)
}

func TestSSHProtectionUnbansOnlyTheSelectedAddressOnTheSelectedNode(t *testing.T) {
	s := newSeam(t, func(cfg *seamConfig) { cfg.sshProtection = firstProtectionNode(t) })
	app, secret := s.addAppNode()
	agent := s.startNodeAgent(secret, "protected-app", func(a *nodelink.Agent) {
		a.SSHProtection = &protectionNode{on: true, bans: []string{"192.0.2.1", "2001:db8::2"}}
	})
	s.nodeInList(app, `{"id":"`+app+`","role":"app","name":"protected-app","status":{"level":"ok","reasons":["Healthy"]}}`)
	path := "/api/v1/nodes/" + app + "/ssh/protection"
	session, token := withSession(s.signedIn()), withToken(adminToken)
	const both = `{"state":"on","managed":true,"ports":[2222],"active_bans":["192.0.2.1","2001:db8::2"]}`
	const remaining = `{"state":"on","managed":true,"ports":[2222],"active_bans":["192.0.2.1"]}`
	for _, credential := range []option{session, token} {
		assertJSON(t, "read current bans", s.get(path, credential), http.StatusOK, both)
	}
	for _, creds := range [][]option{{token}, {token, session}, nil} {
		if got := s.do(http.MethodPost, path+"/unban/2001:db8::2", "", creds...); got.status != http.StatusUnauthorized {
			t.Errorf("unban without session alone = %d, want 401", got.status)
		}
	}
	if got := s.do(http.MethodPost, path+"/unban/2001:db8::2", "", session, withHeader("Origin", "https://elsewhere.test")); got.status != http.StatusForbidden {
		t.Errorf("cross-origin unban = %d, want 403", got.status)
	}
	if got := s.do(http.MethodPost, path+"/unban/192.0.2.1%2F24", "", session); got.status != http.StatusBadRequest {
		t.Errorf("unban network = %d, want 400", got.status)
	}
	assertJSON(t, "refused mutations didn't unban", s.get(path, session), http.StatusOK, both)
	assertJSON(t, "unban selected address", s.do(http.MethodPost, path+"/unban/2001:db8::2", "", session), http.StatusOK, remaining)
	assertJSON(t, "read remaining ban", s.get(path, token), http.StatusOK, remaining)
	assertJSON(t, "first Node stays off", s.get("/api/v1/nodes/node/ssh/protection", session), http.StatusOK, `{"state":"off"}`)
	agent.cut()
	assertJSON(t, "disconnected Node has no current list", s.get(path, session), http.StatusOK, `{"state":"unavailable"}`)
	assertJSON(t, "disconnected unban is not success", s.do(http.MethodPost, path+"/unban/192.0.2.1", "", session), http.StatusOK, `{"state":"unavailable"}`)
}

func TestBansReportLocalSSHProtectionByOrigin(t *testing.T) {
	s := newSeam(t)
	const ip = "2001:db8::2"
	app, secret := s.addAppNode()
	s.startNodeAgent(secret, "protected-app", func(a *nodelink.Agent) {
		a.SSHProtection = &protectionNode{on: true, bans: []string{ip}, state: domain.SSHProtectionUnverified, problem: "SSH listener coverage changed."}
	})
	s.nodeInList(app, `{"id":"`+app+`","role":"app","name":"protected-app","status":{"level":"ok","reasons":["Healthy"]}}`)
	build, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "protected-build", func(a *nodelink.Agent) {
		a.SSHProtection = &protectionNode{on: true, bans: []string{ip}}
	})
	s.nodeInList(build, readyNode(build, "protected-build"))
	operator, secret := s.addAppNode()
	s.startNodeAgent(secret, "operator-app", func(a *nodelink.Agent) {
		a.SSHProtection = &protectionNode{on: true, state: domain.SSHProtectionOperator, problem: "The SSH jail is managed outside Pantalan."}
	})
	s.nodeInList(operator, `{"id":"`+operator+`","role":"app","name":"operator-app","status":{"level":"ok","reasons":["Healthy"]}}`)

	wantList := func(node string) string { return `{"nodes":[` + node + `],"shared":[],"apps":[]}` }
	const fleet = "/api/v1/bans"
	appPath := "/api/v1/nodes/" + app + "/bans"
	buildPath := "/api/v1/nodes/" + build + "/bans"
	operatorPath := "/api/v1/nodes/" + operator + "/bans"
	unban := "/api/v1/nodes/" + app + "/ssh/protection/unban/" + ip
	session, token := withSession(s.signedIn()), withToken(adminToken)
	const ban = `{"ip":"2001:db8::2","scope":"ssh","reason":"Repeated failed SSH sign-ins","local_only":true}`
	appStatus := fmt.Sprintf(`{"node_id":%q,"node_name":"protected-app","state":"unverified","upgrade_required":true,"problem":"SSH listener coverage changed.","bans":[%s]}`, app, ban)
	buildStatus := fmt.Sprintf(`{"node_id":%q,"node_name":"protected-build","state":"on","upgrade_required":true,"bans":[%s]}`, build, ban)
	operatorStatus := fmt.Sprintf(`{"node_id":%q,"node_name":"operator-app","state":"operator","upgrade_required":true,"problem":"The SSH jail is managed outside Pantalan."}`, operator)
	for _, path := range []string{fleet, appPath} {
		if got := s.get(path); got.status != http.StatusUnauthorized {
			t.Errorf("anonymous GET %s = %d, want 401", path, got.status)
		}
	}
	if got := s.get("/api/v1/nodes/missing/bans", session); got.status != http.StatusNotFound {
		t.Errorf("unknown Node = %d, want 404", got.status)
	}
	for _, cred := range []option{session, token} {
		got := s.get(fleet, cred)
		var envelope struct{ Nodes []json.RawMessage }
		err := json.Unmarshal([]byte(got.body), &envelope)
		entries := envelope.Nodes
		if got.status != http.StatusOK || err != nil || len(entries) != 4 {
			t.Fatalf("fleet = %d %q, want reports for four Nodes", got.status, got.body)
		}
		for _, want := range []string{appStatus, buildStatus, operatorStatus} {
			var matched bool
			var node struct {
				ID string `json:"node_id"`
			}
			json.Unmarshal([]byte(want), &node)
			for _, entry := range entries {
				var actual struct {
					ID string `json:"node_id"`
				}
				json.Unmarshal(entry, &actual)
				if actual.ID == node.ID {
					assertJSON(t, "fleet report", response{status: got.status, header: got.header, body: string(entry)}, http.StatusOK, want)
					matched = true
				}
			}
			if !matched {
				t.Errorf("fleet report missing Node %s", node.ID)
			}
		}
		assertJSON(t, "filtered to App Node", s.get(appPath, cred), http.StatusOK, wantList(appStatus))
	}
	assertJSON(t, "operator jail is not a verified empty list", s.get(operatorPath, token), http.StatusOK, wantList(operatorStatus))
	for _, creds := range [][]option{{token}, {token, session}, nil} {
		if got := s.do(http.MethodPost, unban, "", creds...); got.status != http.StatusUnauthorized {
			t.Errorf("unban without session alone = %d, want 401", got.status)
		}
	}
	if got := s.do(http.MethodPost, unban, "", session, withHeader("Origin", "https://elsewhere.test")); got.status != http.StatusForbidden {
		t.Errorf("cross-origin unban = %d, want 403", got.status)
	}
	assertJSON(t, "refused mutations didn't unban", s.get(appPath, token), http.StatusOK, wantList(appStatus))
	if got := s.do(http.MethodPost, unban, "", session); got.status != http.StatusOK {
		t.Fatalf("session unban = %d %q, want 200", got.status, got.body)
	}
	assertJSON(t, "only selected occurrence lifted", s.get(appPath, token), http.StatusOK, wantList(fmt.Sprintf(`{"node_id":%q,"node_name":"protected-app","state":"unverified","upgrade_required":true,"problem":"SSH listener coverage changed.","bans":[]}`, app)))
	assertJSON(t, "same IP stays banned on the other Node", s.get(buildPath, token), http.StatusOK, wantList(buildStatus))
	agent.cut()
	assertJSON(t, "disconnected Node does not appear clear", s.get(buildPath, session), http.StatusOK, wantList(fmt.Sprintf(`{"node_id":%q,"node_name":"protected-build","state":"unavailable"}`, build)))
}

func TestSSHProtectionRequiresADashboardSessionToChange(t *testing.T) {
	s := newSeam(t)
	path := "/api/v1/nodes/node/ssh/protection"
	session := withSession(s.signedIn())
	for _, cred := range []option{withToken(adminToken), session} {
		assertJSON(t, "unreachable protection", s.get(path, cred), http.StatusOK, `{"state":"unavailable"}`)
	}
	if got := s.get(path); got.status != http.StatusUnauthorized {
		t.Errorf("anonymous status = %d, want 401", got.status)
	}
	if got := s.get("/api/v1/nodes/missing/ssh/protection", session); got.status != http.StatusNotFound {
		t.Errorf("unknown Node = %d, want 404", got.status)
	}
	for _, action := range []string{"enable", "disable"} {
		for _, creds := range [][]option{{withToken(adminToken)}, {withToken(adminToken), session}, nil} {
			if got := s.do(http.MethodPost, path+"/"+action, "", creds...); got.status != http.StatusUnauthorized {
				t.Errorf("%s without session alone = %d, want 401", action, got.status)
			}
		}
		if got := s.do(http.MethodPost, path+"/"+action, "", session, withHeader("Origin", "https://elsewhere.test")); got.status != http.StatusForbidden {
			t.Errorf("cross-origin %s = %d, want 403", action, got.status)
		}
		assertJSON(t, "session mutation with unavailable Node", s.do(http.MethodPost, path+"/"+action, "", session), http.StatusOK, `{"state":"unavailable"}`)
	}
}
