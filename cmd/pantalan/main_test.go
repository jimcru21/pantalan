package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/installationstate"
)

// cli is one in-process invocation of the pantalan entrypoint.
type cli struct {
	code           int
	stdout, stderr string
}

// testWorld is an outside world whose Node lives in a temp dir.
func testWorld(t *testing.T) World {
	t.Helper()
	dir := t.TempDir()
	return World{ProcRoot: filepath.Join(dir, "proc"), DockerSocket: filepath.Join(dir, "docker.sock")}
}

func runCLI(t *testing.T, ctx context.Context, env []string, args ...string) cli {
	t.Helper()
	// A command that unexpectedly starts serving is stopped instead of
	// hanging the test.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, args, env, Stdio{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, testWorld(t))
	return cli{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestVersionPrintsOnlyTheBuildInfoVersion(t *testing.T) {
	got := runCLI(t, t.Context(), nil, "version")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}
	// Test binaries, like `go run`, carry no VCS stamp.
	if got.stdout != "(devel)\n" {
		t.Errorf("stdout = %q, want %q", got.stdout, "(devel)\n")
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}
}

// syncBuffer is a bytes.Buffer that a running serve can write to while the
// test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// running is a `pantalan serve` running in a goroutine.
type running struct {
	env    []string // the environment serve was started with
	now    func() time.Time
	stdout *syncBuffer
	stop   context.CancelFunc
	done   chan struct{}
	code   int // valid once done is closed
}

// wait waits for serve to exit and returns its exit code.
func (s *running) wait(t *testing.T) int {
	t.Helper()
	select {
	case <-s.done:
		return s.code
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not stop")
		return 0
	}
}

func startServe(t *testing.T, env []string) *running {
	t.Helper()
	return startServeOn(t, env, testWorld(t))
}

// fakeClock is a Node clock that moves only when the test says so.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// startServeAt runs serve with the Node's clock under the test's control.
func startServeAt(t *testing.T, env []string, clock *fakeClock) *running {
	t.Helper()
	world := testWorld(t)
	world.Clock = clock.Now
	return startServeOn(t, env, world)
}

func startServeOn(t *testing.T, env []string, world World) *running {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	s := &running{env: env, now: world.now, stdout: &syncBuffer{}, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.code = run(ctx, []string{"serve"}, env, Stdio{In: strings.NewReader(""), Out: s.stdout, Err: s.stdout}, world)
	}()
	t.Cleanup(func() {
		stop()
		<-s.done
	})
	return s
}

// addr waits for serve to log that the named server is listening and
// returns its address.
func (s *running) addr(t *testing.T, server string) string {
	t.Helper()
	re := regexp.MustCompile(`msg=listening server=` + server + ` addr=(\S+)`)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(s.stdout.String()); m != nil {
			return m[1]
		}
		select {
		case <-s.done:
			t.Fatalf("serve exited with %d before listening; output:\n%s", s.code, s.stdout)
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("serve never listened as %s; output:\n%s", server, s.stdout)
	return ""
}

func serveEnv(t *testing.T) []string {
	return []string{
		"PANTALAN_ADMIN_TOKEN=test-token",
		"PANTALAN_DASHBOARD_ADDR=127.0.0.1:0",
		"PANTALAN_ADMIN_TOOLS_ADDR=127.0.0.1:0",
		"PANTALAN_PROXY_ADDR=127.0.0.1:0",
		"PANTALAN_PROXY_TLS_ADDR=127.0.0.1:0",
		"PANTALAN_DATA_DIR=" + t.TempDir(),
	}
}

func TestServeRunsTheServiceUntilStopped(t *testing.T) {
	env := serveEnv(t)
	s := startServe(t, env)
	dashboard := s.addr(t, "dashboard")

	req, _ := http.NewRequest(http.MethodGet, "https://"+dashboard+"/api/v1/apps", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := pinnedClient(t, env).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /api/v1/apps = %d %q, want 200", resp.StatusCode, body)
	}

	s.stop()
	if code := s.wait(t); code != 0 {
		t.Errorf("exit code after stop = %d, want 0; output:\n%s", code, s.stdout)
	}
}

// The admin tools have a port of their own, on the Dashboard's
// certificate, which takes the Dashboard's session and not the Admin Token.
func TestServeServesTheAdminToolsOnTheirOwnPort(t *testing.T) {
	env := serveEnv(t)
	s := startServe(t, env)
	tools := s.addr(t, "admin-tools")

	req, _ := http.NewRequest(http.MethodGet, "https://"+tools+"/pgadmin/p1/", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := pinnedClient(t, env).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET pgAdmin on the admin tools' port with the Admin Token = %d, want 401", resp.StatusCode)
	}
}

func TestServeLogsVersionRevisionAndGoVersionAtStartup(t *testing.T) {
	s := startServe(t, serveEnv(t))
	s.addr(t, "dashboard")

	// Test binaries carry no VCS stamp, so the revision is empty here.
	want := regexp.MustCompile(`msg=starting version=\(devel\) revision="" go=go1\.\d+`)
	if !want.MatchString(s.stdout.String()) {
		t.Errorf("startup log does not match %s; output:\n%s", want, s.stdout)
	}
}

func TestServeFailsClosedBeforeOpeningDatabaseInRecoveryMode(t *testing.T) {
	for _, marker := range []string{"pending", "unknown", "broken symlink", "directory"} {
		t.Run(marker, func(t *testing.T) {
			env := serveEnv(t)
			dir := dataDir(t, env)
			path := filepath.Join(dir, "recovery-mode")
			var err error
			switch marker {
			case "pending":
				release, lockErr := installationstate.Lock(t.Context(), dir)
				if lockErr != nil {
					t.Fatal(lockErr)
				}
				err = installationstate.StageRecovery(dir, [16]byte{1})
				release()
			case "unknown":
				err = os.WriteFile(path, []byte("pantalan-recovery-v99\n"), 0o600)
			case "broken symlink":
				err = os.Symlink(filepath.Join(dir, "missing"), path)
			case "directory":
				err = os.Mkdir(path, 0o700)
			}
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			for range 2 {
				got := runCLI(t, ctx, env, "serve")
				if got.code != 1 || !strings.Contains(got.stdout+got.stderr, "Recovery Mode") {
					t.Fatalf("serve = %d, stdout %q, stderr %q; want Recovery Mode refusal", got.code, got.stdout, got.stderr)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "recovery-mode" {
				t.Fatalf("data directory changed during refused startup: %v", entries)
			}
		})
	}
}

func TestServeDoesNotOpenDatabaseDuringInstallationCapture(t *testing.T) {
	env := serveEnv(t)
	dir := dataDir(t, env)
	release, err := installationstate.Lock(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	got := runCLI(t, ctx, env, "serve")
	if got.code != 1 || !strings.Contains(got.stdout+got.stderr, "context deadline exceeded") {
		t.Fatalf("serve = %d, stdout %q, stderr %q; want lock wait to time out", got.code, got.stdout, got.stderr)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("data directory changed during capture: entries %v, error %v", entries, err)
	}
}

func TestServeAsRootRefusesAMissingDataDir(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root; the non-root path is a no-op covered by every other serve test")
	}
	missing := filepath.Join(t.TempDir(), "absent")
	env := append(serveEnv(t), "PANTALAN_DATA_DIR="+missing)

	got := runCLI(t, t.Context(), env, "serve")

	if got.code != 1 {
		t.Errorf("exit code = %d, want 1", got.code)
	}
	if !strings.Contains(got.stderr, "does not exist") {
		t.Errorf("stderr = %q, want it to name the missing data directory", got.stderr)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("serve as root created the data directory")
	}
}

func TestBareOrUnknownCommandPrintsUsageAndExits2(t *testing.T) {
	for name, args := range map[string][]string{
		"bare":    nil,
		"unknown": {"srve"},
	} {
		t.Run(name, func(t *testing.T) {
			got := runCLI(t, t.Context(), nil, args...)

			if got.code != 2 {
				t.Errorf("exit code = %d, want 2", got.code)
			}
			if !strings.Contains(got.stderr, "Usage: pantalan") {
				t.Errorf("stderr = %q, want usage", got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want empty", got.stdout)
			}
		})
	}
}
