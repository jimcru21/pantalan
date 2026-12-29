package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestAdminNotificationsFromCLIWhileServiceIsDown(t *testing.T) {
	env := append(serveEnv(t), "INVOCATION_ID=test")
	world := tokenRotationWorld(t)
	settings := "PANTALAN_ADMIN_TOKEN=test-token\nPANTALAN_DATA_DIR=" + lookupIn(env)("PANTALAN_DATA_DIR") + "\n"
	if err := os.WriteFile(world.installedEnv, []byte(settings), 0o640); err != nil {
		t.Fatal(err)
	}
	calls := make(chan string, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		calls <- string(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(hook.Close)
	s := startServeOn(t, env, world)
	pw := createServedAdmin(t, s, "alice")
	resp := adminNotificationRequest(t, s, "test-token", http.MethodPut, "/api/v1/notifications/webhook", `{"url":"`+hook.URL+`/private-webhook"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set webhook = %d", resp.StatusCode)
	}
	s.stop()
	if s.wait(t) != 0 {
		t.Fatal("service did not stop cleanly")
	}

	cli := func(args ...string) (int, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"admin"}, args...), env, Stdio{Out: &out, Err: &stderr}, world)
		return code, strings.TrimSpace(out.String())
	}
	credential := func(sub string) string {
		t.Helper()
		code, secret := cli(sub)
		if code != 0 || secret == "" {
			t.Fatalf("admin %s exit = %d, want success with a credential", sub, code)
		}
		return secret
	}
	newPassword := credential("reset-password")
	enrollment := credential("reset-mfa")
	firstToken := credential("rotate-token")
	if err := os.Chmod(world.installedEnv, 0o660); err != nil {
		t.Fatal(err)
	}
	if code, out := cli("rotate-token"); code != 1 || out != "" {
		t.Fatal("rotation with unsafe settings permissions was not refused")
	}
	if err := os.Chmod(world.installedEnv, 0o640); err != nil {
		t.Fatal(err)
	}
	latestToken := credential("rotate-token")

	s = startServeOn(t, env, world)
	b := newBrowser(t, s)
	checkBearer(t, b, "test-token", "/api/v1/apps", http.StatusUnauthorized)
	checkBearer(t, b, firstToken, "/api/v1/apps", http.StatusUnauthorized)
	checkBearer(t, b, latestToken, "/api/v1/apps", http.StatusOK)
	want := map[string]int{"Password reset.": 1, "Authenticator reset.": 1, "Admin Token rotated.": 2}
	check := func(body string) {
		t.Helper()
		for _, secret := range []string{pw, newPassword, enrollment, firstToken, latestToken, "test-token", "private-webhook"} {
			if strings.Contains(body, secret) {
				t.Fatal("notification included credential or authorization material")
			}
		}
	}
	delivered := map[string]int{}
	deadline := time.After(5 * time.Second)
	for received := 0; received < 4; {
		select {
		case body := <-calls:
			var n domain.Notification
			if err := json.Unmarshal([]byte(body), &n); err != nil {
				t.Fatalf("invalid webhook payload: %v", err)
			}
			if n.Kind == domain.NotificationAdminSecurity {
				check(body)
				delivered[n.Message]++
				received++
			}
		case <-deadline:
			t.Fatalf("missing webhook deliveries; got %v, want %v", delivered, want)
		}
	}
	for message, count := range want {
		if delivered[message] != count {
			t.Errorf("webhook deliveries = %v, want %v", delivered, want)
		}
	}
	read := func(s *running) []domain.Notification {
		t.Helper()
		resp := adminNotificationRequest(t, s, latestToken, http.MethodGet, "/api/v1/notifications", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("read notifications: status %d", resp.StatusCode)
		}
		check(resp.body)
		var ns []domain.Notification
		if err := json.Unmarshal([]byte(resp.body), &ns); err != nil {
			t.Fatal(err)
		}
		var security []domain.Notification
		for _, n := range ns {
			if n.Kind == domain.NotificationAdminSecurity {
				security = append(security, n)
			}
		}
		return security
	}
	stored := map[string]int{}
	for _, n := range read(s) {
		stored[n.Message]++
	}
	for message, count := range want {
		if stored[message] != count {
			t.Errorf("stored Notifications = %v, want %v", stored, want)
		}
	}
	s.stop()
	if s.wait(t) != 0 {
		t.Fatal("service did not stop cleanly after delivery")
	}
	s = startServeOn(t, env, world)
	if ns := read(s); len(ns) != 4 {
		t.Fatalf("restart kept %d notifications, want 4", len(ns))
	}
	var cleared string
	for _, n := range read(s) {
		if n.Message == "Admin Token rotated." {
			cleared = n.ID
			break
		}
	}
	response := adminNotificationRequest(t, s, latestToken, http.MethodPost, "/api/v1/notifications/clear", `{"ids":["`+cleared+`"]}`)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("clear rotation notification: status %d", response.StatusCode)
	}
	s.stop()
	if s.wait(t) != 0 {
		t.Fatal("service did not stop cleanly before journal replay")
	}

	// Lose the advisory receipt, then restart with the same durable journal.
	receipt := filepath.Join(dataDir(t, env), "admin-token-notification.receipt")
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	s = startServeOn(t, env, world)
	deadline = time.After(5 * time.Second)
	ticks := time.NewTicker(10 * time.Millisecond)
	defer ticks.Stop()
	for {
		if _, err := os.Stat(receipt); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("daemon did not acknowledge the replayed journal")
		case <-ticks.C:
		}
	}
	if ns := read(s); len(ns) != 3 {
		t.Fatalf("journal replay after clear kept %d notifications, want 3", len(ns))
	}
	latestToken = credential("rotate-token")
	settingsAfter, err := os.ReadFile(world.installedEnv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(settingsAfter), "# Pantalan Admin Token rotation: ") != 1 {
		t.Fatal("rotation did not compact the acknowledged journal")
	}
	select {
	case body := <-calls:
		check(body)
	case <-time.After(5 * time.Second):
		t.Fatal("compacting the journal dropped the new rotation notification")
	}
}

func adminNotificationRequest(t *testing.T, s *running, token, method, path, body string) page {
	t.Helper()
	b := newBrowser(t, s)
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return b.do(req)
}
