package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestRecoveryModeDoesNotProvisionMissingSSHKey(t *testing.T) {
	s := newSeam(t)
	if got := s.saveKey("laptop", pastedKey); got.status != http.StatusCreated {
		t.Fatalf("save SSH key: %d", got.status)
	}
	s.enterRecovery("missing-key")
	got := s.get("/api/v1/ssh-keys", withToken(adminToken))
	keys := decode[[]domain.SSHKey](t, got)
	if got.status != http.StatusOK || len(keys) != 1 || keys[0].Name != "laptop" {
		t.Fatal("reading restored SSH keys must list only the saved key")
	}
	if got := s.get("/api/v1/nodes/new", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Fatalf("generated a new SSH identity during recovery: %d", got.status)
	}
}

func TestRecoveryModeReenrollsOnlyTheVerifiedSurvivingNode(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.6:22", "survivor", s.publicKey())
	id, log, done := s.setUpAs("app", "10.0.0.6", "alice", "")
	if done != "ready" {
		t.Fatal(log)
	}
	s.onNode(id)
	s.backendOn(id)
	app, container := s.liveApp("surviving")
	oldSecret := secretOn(srv)
	post := func(target, fingerprint, address string, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"agent_address":%q,"host_key":%q}`, address, fingerprint)
		got := s.do(http.MethodPost, "/api/v1/recovery/nodes/"+target+"/reenroll", body, withToken(adminToken))
		if got.status != want || strings.Contains(got.body, oldSecret) || strings.Contains(got.body, "post-backup-secret") {
			t.Fatalf("re-enroll: status %d, want %d with no credentials", got.status, want)
		}
	}
	post(id, srv.hostKey, s.agentAddress(), http.StatusNotFound)
	srv.nodeAgent().stop()
	const drifted = "server=old:8443\nsecret=post-backup-secret\ndashboard-key=changed\nrole=app\n"
	srv.mu.Lock()
	srv.files[agentConfig] = drifted
	srv.commands = nil
	srv.mu.Unlock()
	s.enterRecovery("reenroll")
	post(id, srv.hostKey, s.agentAddress(), http.StatusConflict)
	s.recoveryAction(http.StatusNoContent, "review-access", "", "")
	s.recoveryAction(http.StatusNoContent, "fence-original", "", "")
	s.recoveryAction(http.StatusNoContent, "activate", "", "")
	if got := s.setUpAgainWith(id, `{}`); got.status != http.StatusConflict {
		t.Fatalf("ordinary setup was not blocked: %d", got.status)
	}
	post(domain.FirstNodeID, srv.hostKey, s.agentAddress(), http.StatusConflict)
	post(id, "SHA256:other", s.agentAddress(), http.StatusConflict)
	post(id, srv.hostKey, "old\nsecret=injected:8443", http.StatusBadRequest)
	if len(srv.ran()) != 0 {
		t.Fatal("ran SSH commands before verifying the surviving Node")
	}

	srv.failing = "restart pantalan-agent.service"
	post(id, srv.hostKey, s.agentAddress(), http.StatusConflict)
	if current, _ := srv.file(agentConfig); current != drifted {
		t.Fatal("failed restart did not put the original agent config back")
	}
	if n, err := s.nodes.Authenticate(t.Context(), oldSecret); err != nil || n.ID != id {
		t.Fatal("failed re-enrollment changed the saved trust")
	}
	srv.failing = ""
	post(id, srv.hostKey, s.agentAddress(), http.StatusNoContent)
	post(id, srv.hostKey, s.agentAddress(), http.StatusConflict)
	if s.agentStatus(oldSecret) != http.StatusUnauthorized || s.agentStatus("post-backup-secret") != http.StatusUnauthorized {
		t.Fatal("the old credentials still work")
	}
	n, err := s.nodes.Authenticate(t.Context(), secretOn(srv))
	if err != nil || n.ID != id || n.Role != domain.NodeRoleApp || n.AgentAddress != s.agentAddress() || n.SSHUser != "alice" {
		t.Fatalf("new credentials did not preserve the registration: %+v, %v", n, err)
	}
	for _, cmd := range srv.ran() {
		if strings.Contains(cmd, "sh -s") || strings.Contains(cmd, agentBinary) || strings.Contains(cmd, agentUnit) || strings.Contains(cmd, "docker") {
			t.Fatalf("ran an installer command during recovery: %s", cmd)
		}
	}
	if !slices.Equal(s.appNode(id).containersOf(app), []string{container}) || !slices.ContainsFunc(s.recoveryChecklist().Inventory.Apps, func(a service.RecoveryAppInspection) bool {
		return a.AppID == app && a.NodeID == id && a.Status == service.RecoveryExact
	}) {
		t.Fatal("the surviving App or its placement changed")
	}
}
