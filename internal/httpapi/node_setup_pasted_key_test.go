package httpapi_test

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Admin's own private keys, as pasted in the Add Build Node form: one
// Pantalan can use, one protected by a passphrase, and a public key
// pasted by mistake.
const (
	pastedKey      = "-----BEGIN OPENSSH PRIVATE KEY-----\nthe Admin's own key\n-----END OPENSSH PRIVATE KEY-----\n"
	passphraseKey  = "-----BEGIN OPENSSH PRIVATE KEY-----\nthe Admin's key, encrypted\n-----END OPENSSH PRIVATE KEY-----\n"
	notAPrivateKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAdminsPublicKey admin@laptop"
)

// pastedKeySecret is the part of pastedKey that is secret.
const pastedKeySecret = "the Admin's own key"

func TestABuildNodeIsSetUpWithAPastedPrivateKeyThatIsNeverKept(t *testing.T) {
	s := newSeam(t)
	public, _ := s.ssh.PublicKey([]byte(pastedKey))
	s.ssh.server("10.0.0.5:22", "build-1", public) // trusts only the Admin's key

	got := s.addNodeWithKey("10.0.0.5", "root", pastedKey)
	id, _ := field(t, got, "id").(string)
	if got.status != http.StatusAccepted || id == "" {
		t.Fatalf("POST /api/v1/nodes with a pasted key = %d %q, want 202 with the Node's ID", got.status, got.body)
	}
	log, _, done := logText(t, s.stream("/api/v1/nodes/"+id+"/setup/stream", withToken(adminToken)))

	if done != "ready" {
		t.Fatalf("setup with a pasted key ended %q, want ready; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Signing in", "SHA256:build-1-host-key", "==> Marking the Node ready", "build-1 is ready")
	s.nodeInList(id, `{"id":"`+id+`","role":"build","hostname":"build-1","address":"10.0.0.5","status":{"level":"ok","reasons":["Healthy"]}}`)

	seen := map[string]string{
		"POST /api/v1/nodes":    got.body,
		"the setup log":         log,
		"GET /api/v1/nodes":     s.get("/api/v1/nodes", withToken(adminToken)).body,
		"GET /api/v1/nodes/:id": s.get("/api/v1/nodes/"+id, withToken(adminToken)).body,
		"Pantalan's log":        s.notifyLog.String(),
	}
	s.stop() // its files as a stolen disk would have them
	for _, dir := range []string{s.storeDir, s.dataDir} {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(path)
				seen[path] = string(data)
			}
			return nil
		})
	}
	for where, text := range seen {
		if strings.Contains(text, pastedKeySecret) {
			t.Errorf("the pasted key is in %s", where)
		}
	}
}

func TestAPastedKeyThatPantalanCantUseIsRefusedBeforeAnyConnection(t *testing.T) {
	s := newSeam(t)
	srv := s.ssh.server("10.0.0.5:22", "build-1", s.publicKey())
	for name, tc := range map[string]struct{ key, want string }{
		"a key protected by a passphrase": {passphraseKey, "protected by a passphrase"},
		"a public key":                    {notAPrivateKey, "isn't an SSH private key"},
		"text":                            {"hello", "isn't an SSH private key"},
	} {
		got := s.addNodeWithKey("10.0.0.5", "root", tc.key)
		if msg, _ := field(t, got, "error").(string); got.status != http.StatusBadRequest || field(t, got, "field") != "private_key" || !strings.Contains(msg, tc.want) {
			t.Errorf("POST /api/v1/nodes with %s = %d %q, want 400 about private_key saying %q", name, got.status, got.body, tc.want)
		}
		if strings.Contains(got.body, tc.key) {
			t.Errorf("POST /api/v1/nodes with %s answered with the key: %s", name, got.body)
		}
	}
	if cmds := srv.ran(); len(cmds) != 0 {
		t.Errorf("Pantalan signed in to the server and ran %v, want no connection", cmds)
	}
	s.wantNoAddedNode()
}

func TestASetupWhoseServerRefusesThePastedKeySaysSo(t *testing.T) {
	s := newSeam(t)
	s.ssh.server("10.0.0.5:22", "build-1", s.publicKey()) // trusts only Pantalan's key

	_, log, done := s.setUpWithKey("10.0.0.5", "root", pastedKey)

	if done != "failed" {
		t.Fatalf("setup ended %q, want failed; its log:\n%s", done, log)
	}
	inOrder(t, log, "==> Setup failed while signing in: 10.0.0.5:22 refused the pasted key for root")
	s.wantNoAddedNode()
}
