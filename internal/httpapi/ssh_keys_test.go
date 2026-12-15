package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// saveKey saves privateKey as an SSH key named name.
func (s *seam) saveKey(name, privateKey string) response {
	s.t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "private_key": privateKey})
	return s.do(http.MethodPost, "/api/v1/ssh-keys", string(body), withToken(adminToken))
}

// addNodeWithSavedKey is addNode signing in with saved SSH key keyID.
func (s *seam) addNodeWithSavedKey(host, user, keyID string) response {
	s.t.Helper()
	body, _ := json.Marshal(map[string]any{"role": "build", "host": host, "ssh_port": 22, "ssh_user": user, "agent_address": s.agentAddress(), "ssh_key_id": keyID})
	return s.do(http.MethodPost, "/api/v1/nodes", string(body), withToken(adminToken))
}

func TestSavedSSHKeysAreListedAfterPantalansWithoutTheirPrivateKeysAndCanBeDeleted(t *testing.T) {
	s := newSeam(t)
	pantalans := s.publicKey()

	saved := s.saveKey("  laptop ", pastedKey)
	id, _ := field(t, saved, "id").(string)
	if saved.status != http.StatusCreated || id == "" || field(t, saved, "name") != "laptop" || field(t, saved, "created_at") == nil {
		t.Fatalf("POST /api/v1/ssh-keys = %d %q, want 201 with the key named laptop", saved.status, saved.body)
	}
	list := s.get("/api/v1/ssh-keys", withToken(adminToken))
	var keys []struct{ ID, Name, PublicKey string }
	if err := json.Unmarshal([]byte(strings.ReplaceAll(list.body, "public_key", "publickey")), &keys); err != nil || len(keys) != 2 {
		t.Fatalf("GET /api/v1/ssh-keys = %d %q, want Pantalan's key and laptop", list.status, list.body)
	}
	if keys[0].ID != "pantalan" || keys[0].PublicKey != pantalans || keys[1].ID != id || keys[1].Name != "laptop" || keys[1].PublicKey == "" {
		t.Errorf("GET /api/v1/ssh-keys = %s, want Pantalan's key (%s) then laptop", list.body, pantalans)
	}
	// The fake's public key spells out the private key, so look for the field.
	for where, body := range map[string]string{"POST": saved.body, "GET": list.body} {
		if strings.Contains(body, "private_key") {
			t.Errorf("%s /api/v1/ssh-keys answered with the private key: %s", where, body)
		}
	}

	if got := s.do(http.MethodDelete, "/api/v1/ssh-keys/pantalan", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("DELETE Pantalan's key = %d %q, want 409", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/ssh-keys/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE laptop = %d %q, want 204", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/ssh-keys/"+id, "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("DELETE laptop again = %d %q, want 404", got.status, got.body)
	}
	if l, _ := field(t, wrapped(s.get("/api/v1/ssh-keys", withToken(adminToken))), "list").([]any); len(l) != 1 {
		t.Errorf("after the delete, GET /api/v1/ssh-keys lists %d keys, want Pantalan's alone", len(l))
	}
}

func TestAnSSHKeyIsRefusedBesideTheFieldAtFault(t *testing.T) {
	s := newSeam(t)
	s.saveKey("laptop", pastedKey)
	for name, tc := range map[string]struct{ name, key, field, want string }{
		"no name":      {" ", pastedKey, "name", "give the key a name"},
		"a taken name": {"laptop", pastedKey, "name", "an SSH key named laptop already exists"},
		"a passphrase": {"work", passphraseKey, "private_key", "protected by a passphrase"},
		"a public key": {"work", notAPrivateKey, "private_key", "isn't an SSH private key"},
	} {
		got := s.saveKey(tc.name, tc.key)
		if msg, _ := field(t, got, "error").(string); got.status/100 != 4 || field(t, got, "field") != tc.field || !strings.Contains(msg, tc.want) {
			t.Errorf("saving a key with %s = %d %q, want a 4xx about %s saying %q", name, got.status, got.body, tc.field, tc.want)
		}
	}
}

func TestABuildNodeIsSetUpWithASavedSSHKey(t *testing.T) {
	s := newSeam(t)
	id, _ := field(t, s.saveKey("laptop", pastedKey), "id").(string)
	public, _ := s.ssh.PublicKey([]byte(pastedKey))
	s.ssh.server("10.0.0.5:22", "build-1", public) // trusts only the saved key

	got := s.addNodeWithSavedKey("10.0.0.5", "root", id)
	nodeID, _ := field(t, got, "id").(string)
	if got.status != http.StatusAccepted || nodeID == "" {
		t.Fatalf("POST /api/v1/nodes with a saved key = %d %q, want 202", got.status, got.body)
	}
	log, _, done := logText(t, s.stream("/api/v1/nodes/"+nodeID+"/setup/stream", withToken(adminToken)))
	if done != "ready" {
		t.Fatalf("setup with a saved key ended %q, want ready; its log:\n%s", done, log)
	}
	if strings.Contains(log, pastedKeySecret) {
		t.Errorf("the setup log holds the saved private key:\n%s", log)
	}
}

func TestASetupWhoseServerRefusesTheSavedKeyNamesIt(t *testing.T) {
	s := newSeam(t)
	id, _ := field(t, s.saveKey("laptop", pastedKey), "id").(string)
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey()) // trusts only Pantalan's key

	got := s.addNodeWithSavedKey("10.0.0.5", "root", id)
	nodeID, _ := field(t, got, "id").(string)
	log, _, done := logText(t, s.stream("/api/v1/nodes/"+nodeID+"/setup/stream", withToken(adminToken)))

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, `==> Setup failed while signing in: 10.0.0.5:22 refused the SSH key "laptop" for root`)
	s.wantNoAddedNode()
}

func TestASetupWithAnSSHKeyNoLongerSavedIsRefused(t *testing.T) {
	s := newSeam(t)
	got := s.addNodeWithSavedKey("10.0.0.5", "root", "gone")
	if got.status != http.StatusBadRequest || field(t, got, "field") != "ssh_key_id" {
		t.Errorf("POST /api/v1/nodes with an unknown key = %d %q, want 400 about ssh_key_id", got.status, got.body)
	}
	s.wantNoAddedNode()
}
