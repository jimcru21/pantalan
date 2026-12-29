package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotateAdminTokenOnRunningService(t *testing.T) {
	env := append(serveEnv(t), "INVOCATION_ID=test")
	world := tokenRotationWorld(t)
	clock := newFakeClock()
	world.Clock = clock.Now
	const otherSettings = "# Pantalan settings\nPANTALAN_WEBHOOK_SECRET='hook\nPANTALAN_ADMIN_TOKEN=part of the hook'\nPANTALAN_FIREWALL=off\n"
	if err := os.WriteFile(world.installedEnv, []byte(otherSettings+"PANTALAN_ADMIN_TOKEN=obsolete\n  PANTALAN_ADMIN_TOKEN='test-token'\n"), 0o640); err != nil {
		t.Fatal(err)
	}

	s := startServeOn(t, env, world)
	b := newBrowser(t, s)
	pw := createServedAdmin(t, s, "alice")
	b.enroll(s, "alice", pw)
	if got := b.login("alice", pw); got.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-in before rotation = %d, want 204", got.StatusCode)
	}
	checkBearer(t, newBrowser(t, s), "test-token", "/api/v1/apps", http.StatusOK)

	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"admin", "rotate-token"}, nil, Stdio{Out: &out, Err: &stderr}, world)
	if code != 0 {
		t.Fatalf("rotate-token exit code = %d, stderr %q", code, stderr.String())
	}
	token := strings.TrimSuffix(out.String(), "\n")
	if value, err := hex.DecodeString(token); err != nil || len(value) != 32 || !strings.HasSuffix(out.String(), "\n") {
		t.Fatal("rotate-token did not print exactly one 256-bit hex token")
	}
	checkBearer(t, newBrowser(t, s), "test-token", "/api/v1/apps", http.StatusUnauthorized)
	checkBearer(t, newBrowser(t, s), token, "/api/v1/apps", http.StatusOK)
	checkBearer(t, newBrowser(t, s), token, "/", http.StatusUnauthorized)
	if strings.Contains(stderr.String(), token) || strings.Contains(s.stdout.String(), token) || strings.Contains(stderr.String(), "test-token") {
		t.Fatal("rotation leaked a token outside CLI stdout")
	}
	if !b.signedInStill() {
		t.Fatal("rotation signed out an existing Dashboard session")
	}
	clock.advance(time.Minute)
	next := newBrowser(t, s)
	next.secret = b.secret
	if got := next.login("alice", pw); got.StatusCode != http.StatusNoContent {
		t.Fatalf("the existing password and authenticator did not work after rotation: sign-in = %d", got.StatusCode)
	}

	data, err := os.ReadFile(world.installedEnv)
	if err != nil {
		t.Fatal(err)
	}
	event, settings, _ := strings.Cut(string(data), "\n")
	if !strings.HasPrefix(event, "# Pantalan Admin Token rotation: ") || strings.Contains(event, token) ||
		settings != otherSettings+"PANTALAN_ADMIN_TOKEN="+token+"\n" {
		t.Fatal("the installed configuration did not preserve the unrelated settings and a secret-free rotation event")
	}
	if info, err := os.Stat(world.installedEnv); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatal("rotation did not preserve the service-readable restricted settings mode")
	}
	s.stop()
	if s.wait(t) != 0 {
		t.Fatal("the first service did not shut down cleanly")
	}
	restarted := startServeOn(t, env, world)
	checkBearer(t, newBrowser(t, restarted), "test-token", "/api/v1/apps", http.StatusUnauthorized)
	checkBearer(t, newBrowser(t, restarted), token, "/api/v1/apps", http.StatusOK)
}

func TestRotateAdminTokenRefusesUnpersistableReplacement(t *testing.T) {
	world := tokenRotationWorld(t)
	const old = "PANTALAN_ADMIN_TOKEN=test-token\n"
	contents := old + "#" + strings.Repeat("x", 65535-len(old))
	if err := os.WriteFile(world.installedEnv, []byte(contents), 0o640); err != nil {
		t.Fatal(err)
	}
	s := startServeOn(t, append(serveEnv(t), "INVOCATION_ID=test"), world)
	b := newBrowser(t, s)
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusOK)

	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"admin", "rotate-token"}, nil, Stdio{Out: &out, Err: &stderr}, world)
	if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "size") || strings.Contains(stderr.String(), "test-token") {
		t.Fatal("rotation did not report the size failure without disclosing a token")
	}
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusOK)
	if after, err := os.ReadFile(world.installedEnv); err != nil || string(after) != contents {
		t.Fatal("failed rotation modified persisted settings")
	}
}

func TestRotateAdminTokenReportsWriteFailureWithoutChangingLiveCredential(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to the read-only settings directory fixture")
	}
	world := tokenRotationWorld(t)
	if err := os.WriteFile(world.installedEnv, []byte("PANTALAN_ADMIN_TOKEN=test-token\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s := startServeOn(t, append(serveEnv(t), "INVOCATION_ID=test"), world)
	b := newBrowser(t, s)
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusOK)
	dir := filepath.Dir(world.installedEnv)
	if err := os.Chmod(dir, 0o550); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o750) })

	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"admin", "rotate-token"}, nil, Stdio{Out: &out, Err: &stderr}, world)
	if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "permission denied") || strings.Contains(stderr.String(), "test-token") {
		t.Fatal("rotation did not report the write failure without disclosing a token")
	}
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusOK)
}

func TestRotateAdminTokenReportsFailedDeliveryAndCanBeRetried(t *testing.T) {
	world := tokenRotationWorld(t)
	if err := os.WriteFile(world.installedEnv, []byte("PANTALAN_ADMIN_TOKEN=test-token\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s := startServeOn(t, append(serveEnv(t), "INVOCATION_ID=test"), world)
	b := newBrowser(t, s)
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusOK)

	var stderr bytes.Buffer
	code := run(t.Context(), []string{"admin", "rotate-token"}, nil, Stdio{Out: closedCLIOutput{}, Err: &stderr}, world)
	if code != 1 || !strings.Contains(stderr.String(), "replacement is active") || !strings.Contains(stderr.String(), "rotate again") {
		t.Fatal("rotation did not report failed delivery and recovery instructions")
	}
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusUnauthorized)

	var out bytes.Buffer
	code = run(t.Context(), []string{"admin", "rotate-token"}, nil, Stdio{Out: &out, Err: &stderr}, world)
	if code != 0 {
		t.Fatal("retry after failed delivery did not succeed")
	}
	token := strings.TrimSuffix(out.String(), "\n")
	checkBearer(t, b, token, "/api/v1/apps", http.StatusOK)
	// A missing credential source must not silently revive the startup token.
	if err := os.Remove(world.installedEnv); err != nil {
		t.Fatal(err)
	}
	checkBearer(t, b, token, "/api/v1/apps", http.StatusUnauthorized)
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusUnauthorized)
}

type closedCLIOutput struct{}

func (closedCLIOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func tokenRotationWorld(t *testing.T) World {
	t.Helper()
	world := testWorld(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	world.installedEnv = filepath.Join(dir, "pantalan.env")
	world.lockTokenRotation = func() (func(), error) { return func() {}, nil }
	return world
}

func checkBearer(t *testing.T, b *browser, token, path string, status int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, b.base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if got := b.do(req); got.StatusCode != status {
		t.Errorf("GET %s with bearer = %d, want %d", path, got.StatusCode, status)
	}
}
