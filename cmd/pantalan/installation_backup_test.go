package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestInstallationBackupCLIRoundTripAndRotation(t *testing.T) {
	env := append(adminEnv(t), "PANTALAN_ADMIN_TOKEN=test-private-admin-token", "PANTALAN_WEBHOOK_SECRET=test-private-hook")
	createAdmin(t, env, "Alice")
	if got := runCLI(t, t.Context(), env, "tls", "regenerate"); got.code != 0 {
		t.Fatal(got.stderr)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	setup := func(previous string) (*age.X25519Identity, service.RecoveryKit, string) {
		t.Helper()
		key, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"installation-backup-keys", "set-recipient", key.Recipient().String()}
		if previous != "" {
			args = append(args, previous)
		}
		got := runCLI(t, t.Context(), env, args...)
		var kit service.RecoveryKit
		if got.code != 0 || json.Unmarshal([]byte(got.stdout), &kit) != nil {
			t.Fatalf("set recipient (exit %d): %s", got.code, got.stderr)
		}
		return key, kit, got.stdout
	}
	create := func(dst string) cli {
		return runCLI(t, t.Context(), env, "installation-backup", "create", "--from-env", dst)
	}
	state := lookupIn(env)("PANTALAN_DATA_DIR")
	first := filepath.Join(dir, "first.backup")
	if got := create(first); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "signing identity") {
		t.Fatalf("capture without signing identity: %+v", got)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("failed capture left its destination: %v", err)
	}
	key1, kit1, _ := setup("")
	if got := create(first); got.code != 0 || !strings.Contains(got.stdout, kit1.RecipientFingerprint) {
		t.Fatalf("create first copy: %+v", got)
	}
	original := read(first)
	if bytes.Contains(original, []byte("SQLite format")) || bytes.Contains(original, []byte("test-private-")) || bytes.Contains(original, []byte(key1.String())) {
		t.Fatal("artifact contains plaintext secrets or SQLite data")
	}
	info, err := os.Stat(first)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("artifact is not private")
	}
	if got := create(first); got.code != 1 || !bytes.Equal(read(first), original) {
		t.Fatal("capture overwrote an existing artifact")
	}
	key2, kit2, external := setup(kit1.Revision)
	second := filepath.Join(dir, "second.backup")
	if got := create(second); got.code != 0 || !strings.Contains(got.stdout, kit2.RecipientFingerprint) {
		t.Fatalf("create rotated copy: %+v", got)
	}

	kitPath := write("dashboard.txt", fmt.Appendf(nil, "# Pantalan Recovery Kit\n# Installation ID: %s\n# Trusted signing fingerprint: %s\n%s\n", kit1.InstallationID, kit1.SigningFingerprint, key1.String()))
	externalPath := write("external.json", []byte(external))
	keyPath := write("age-key.txt", []byte("# managed separately\n"+key2.String()+"\n"))
	db := filepath.Join(state, "pantalan.db")
	before := read(db)
	offlineDir := filepath.Join(dir, "no-installation")
	verifierPublic, verifierPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(verifierPrivate)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(verifierPublic)
	if err != nil {
		t.Fatal(err)
	}
	verifierKeyPath := write("verifier.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}))
	verifierPublicPath := write("verifier.pub", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))
	verify := func(args ...string) cli {
		return runCLI(t, t.Context(), []string{"PANTALAN_DATA_DIR=" + offlineDir}, append([]string{"installation-backup", "verify"}, args...)...)
	}
	for _, tc := range []struct {
		args        []string
		fingerprint string
	}{
		{[]string{first, kitPath}, kit1.RecipientFingerprint},
		{[]string{second, externalPath, keyPath}, kit2.RecipientFingerprint},
	} {
		got := verify(tc.args...)
		var result domain.InstallationBackupArtifact
		if got.code != 0 || json.Unmarshal([]byte(got.stdout), &result) != nil || result.InstallationID != kit1.InstallationID || result.RecipientFingerprint != tc.fingerprint {
			t.Fatalf("verify copy: %+v", got)
		}
		if strings.Contains(got.stdout, "test-private-") || strings.Contains(got.stdout, "AGE-SECRET-KEY") {
			t.Fatal("verification leaked secrets")
		}
	}
	receiptFor := func(path string, kitAndKey ...string) cli {
		return verify(append([]string{"--verifier-key", verifierKeyPath, path}, kitAndKey...)...)
	}
	manualReceipt := receiptFor(first, kitPath)
	if digest := fmt.Sprintf("sha256:%x", sha256.Sum256(original)); manualReceipt.code != 0 || !strings.Contains(manualReceipt.stdout, digest) {
		t.Fatalf("issue manual receipt: %+v", manualReceipt)
	}
	if got := receiptFor(second, kitPath); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "wrong Recovery Key") {
		t.Fatalf("failed verification issued a receipt: %+v", got)
	}
	if got := receiptFor(write("tampered.backup", append(bytes.Clone(original), 0)), kitPath); got.code != 1 || got.stdout != "" {
		t.Fatalf("artifact with trailing bytes issued a receipt: %+v", got)
	}
	if got := verify(second, kitPath); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "wrong Recovery Key") || strings.Contains(got.stderr, key1.String()) {
		t.Fatal("rotated copy did not safely reject the old key")
	}
	if got := verify(filepath.Join(dir, "missing.backup"), kitPath); got.code != 1 || got.stdout != "" {
		t.Fatal("verification accepted a missing artifact")
	}
	if _, err := os.Stat(offlineDir); !os.IsNotExist(err) || !bytes.Equal(before, read(db)) || !bytes.Equal(original, read(first)) {
		t.Fatal("offline verification modified an input or installation")
	}

	createS3 := func() cli {
		return runCLI(t, t.Context(), env, "installation-backup", "create", "--from-env", "--s3")
	}
	if got := createS3(); got.code != 1 || !strings.Contains(got.stderr, "configure the S3 Backup destination") {
		t.Fatalf("create S3 copy without a destination: %+v", got)
	}
	type object struct {
		path string
		data []byte
	}
	received := make(chan object, 1)
	s3 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if r.Method != http.MethodPut || err != nil {
			http.Error(w, "expected a PUT", http.StatusBadRequest)
			return
		}
		received <- object{r.URL.Path, data}
		w.Header().Set("ETag", `"fixture-receipt"`)
	}))
	defer s3.Close()
	oldTransport := http.DefaultTransport
	http.DefaultTransport = s3.Client().Transport
	defer func() { http.DefaultTransport = oldTransport }()
	store, err := sqlite.Open(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveBackupDestination(t.Context(), domain.BackupDestinationConfig{
		Destination: domain.BackupDestination{Provider: domain.BackupProviderCustom, Endpoint: s3.URL, Bucket: "backup-bucket", Region: "test-1"},
		AccessKey:   "test-private-access", SecretKey: "test-private-secret",
	}); err != nil {
		t.Fatal(err)
	}

	got := createS3()
	var remote domain.InstallationBackup
	if got.code != 0 || json.Unmarshal([]byte(got.stdout), &remote) != nil ||
		remote.Bucket != "backup-bucket" || remote.Endpoint != s3.URL || remote.Region != "test-1" ||
		remote.Release != buildInfo().Version || remote.RecipientFingerprint != kit2.RecipientFingerprint ||
		!strings.HasPrefix(remote.ObjectKey, "installation-backups/"+kit2.InstallationID+"/") ||
		strings.Contains(got.stdout+got.stderr, "test-private-") {
		t.Fatalf("create S3 copy: %+v", got)
	}
	select {
	case obj := <-received:
		if obj.path != "/"+remote.Bucket+"/"+remote.ObjectKey || bytes.Contains(obj.data, []byte("test-private-")) {
			t.Fatalf("unexpected uploaded artifact at %s", obj.path)
		}
		receipt := receiptFor(write("s3.backup", obj.data), externalPath, keyPath)
		if digest := fmt.Sprintf("sha256:%x", sha256.Sum256(obj.data)); receipt.code != 0 || !strings.Contains(receipt.stdout, digest) {
			t.Fatalf("issue S3 receipt: %+v", receipt)
		}
		receiptCLI := func(args ...string) cli {
			return runCLI(t, t.Context(), env, append([]string{"installation-backup"}, args...)...)
		}
		if result := receiptCLI("set-verifier", verifierPublicPath); result.code != 0 {
			t.Fatalf("register verifier: %+v", result)
		}
		if result := receiptCLI("import-receipt", write("manual.json", []byte(manualReceipt.stdout))); result.code != 1 || !strings.Contains(result.stderr, "Recovery Kit recipient") {
			t.Fatalf("import receipt after recipient rotation: %+v", result)
		}
		receiptPath := write("s3.json", []byte(receipt.stdout))
		if result := receiptCLI("import-receipt", receiptPath); result.code != 0 {
			t.Fatalf("import S3 receipt: %+v", result)
		}
		if result := receiptCLI("require-receipt"); result.code != 0 {
			t.Fatalf("current S3 receipt not accepted: %+v", result)
		}
		if result := receiptCLI("receipt-status"); result.code != 0 || !strings.Contains(result.stdout, `"valid": true`) {
			t.Fatalf("current receipt status: %+v", result)
		}
	default:
		t.Fatal("CLI claimed success without sending an object")
	}
}
