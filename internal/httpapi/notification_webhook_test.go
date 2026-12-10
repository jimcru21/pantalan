package httpapi_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/webhook"
)

// The Notification Webhook's side of the seam: a fake internet the
// NotificationService's client reaches. Each host a test puts on it with
// webhookAt is a fakeWebhook, served over TLS by one httptest server; any
// other host can't be reached.
type fakeInternet struct {
	srv   *httptest.Server
	mu    sync.Mutex
	hosts map[string]*fakeWebhook
}

func newFakeInternet(t *testing.T) *fakeInternet {
	in := &fakeInternet{hosts: map[string]*fakeWebhook{}}
	in.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.host(r.Host).serve(w, r)
	}))
	t.Cleanup(in.srv.Close)
	return in
}

func (in *fakeInternet) host(hostport string) *fakeWebhook {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.hosts[host]
}

// client is the NotificationService's: every request to a host on the
// fake internet goes to its server. timeout bounds each attempt.
func (in *fakeInternet) client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // the test server's certificate names no host
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if in.host(addr) == nil {
				host, _, _ := net.SplitHostPort(addr)
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			return (&net.Dialer{}).DialContext(ctx, network, in.srv.Listener.Addr().String())
		},
	}}
}

// webhookCall is one request a fakeWebhook got.
type webhookCall struct {
	path, contentType string
	body              any
}

// fakeWebhook answers each request with the next of its statuses (the
// last repeats; none is 204), or, while hang is open, not until it closes.
type fakeWebhook struct {
	mu       sync.Mutex
	statuses []int
	hang     chan struct{}
	calls    chan webhookCall
}

func (f *fakeWebhook) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body any
	if err := json.Unmarshal(raw, &body); err != nil {
		body = string(raw)
	}
	f.calls <- webhookCall{path: r.URL.Path, contentType: r.Header.Get("Content-Type"), body: body}
	f.mu.Lock()
	status, hang := http.StatusNoContent, f.hang
	if len(f.statuses) > 0 {
		status = f.statuses[0]
		if len(f.statuses) > 1 {
			f.statuses = f.statuses[1:]
		}
	}
	f.mu.Unlock()
	if hang != nil {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
		return
	}
	w.WriteHeader(status)
}

// webhookAt puts a webhook on the fake internet at host, answering with
// statuses in turn (see fakeWebhook).
func (s *seam) webhookAt(host string, statuses ...int) *fakeWebhook {
	f := &fakeWebhook{statuses: statuses, calls: make(chan webhookCall, 100)}
	s.internet.mu.Lock()
	s.internet.hosts[host] = f
	s.internet.mu.Unlock()
	return f
}

// hanging makes f answer no request until the test ends.
func (f *fakeWebhook) hanging(t *testing.T) *fakeWebhook {
	f.mu.Lock()
	f.hang = make(chan struct{})
	f.mu.Unlock()
	t.Cleanup(func() { close(f.hang) })
	return f
}

// nextCall waits for f's next request.
func (f *fakeWebhook) nextCall(t *testing.T) webhookCall {
	t.Helper()
	select {
	case c := <-f.calls:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("the webhook got no request within 5s")
		return webhookCall{}
	}
}

// noCall fails if f gets a request soon.
func (f *fakeWebhook) noCall(t *testing.T) {
	t.Helper()
	select {
	case c := <-f.calls:
		t.Fatalf("the webhook got %+v, want no request", c)
	case <-time.After(100 * time.Millisecond):
	}
}

// lockedBuffer is a log the NotificationService writes from its own
// goroutines while a test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// notificationDeps are the NotificationService's, on the seam's store,
// clock and fake internet; its log is s.notifyLog.
func (s *seam) notificationDeps() service.NotificationDeps {
	return service.NotificationDeps{
		Repo:    s.store,
		Now:     s.clock.Now,
		Webhook: webhook.Sender{Client: s.internet.client(webhookTimeout)},
		After:   s.clock.After,
		Log:     slog.New(slog.NewTextHandler(s.notifyLog, nil)),
	}
}

// webhookTimeout bounds each request to a webhook in the seam.
const webhookTimeout = 500 * time.Millisecond

// setWebhook saves url as the Notification Webhook.
func (s *seam) setWebhook(url string) response {
	s.t.Helper()
	body, _ := json.Marshal(map[string]string{"url": url})
	return s.do(http.MethodPut, "/api/v1/notifications/webhook", string(body), withToken(adminToken))
}

func TestEachNotificationIsSentShapedForItsWebhooksHost(t *testing.T) {
	for _, c := range []struct {
		name, url, path string
		want            string
	}{
		{
			name: "discord", url: "https://discord.com/api/webhooks/123/secret-token", path: "/api/webhooks/123/secret-token",
			want: `{"content":"web in default failed to deploy: build: a <b> & c","allowed_mentions":{"parse":[]}}`,
		},
		{
			name: "discordapp", url: "https://discordapp.com/api/webhooks/123/secret-token", path: "/api/webhooks/123/secret-token",
			want: `{"content":"web in default failed to deploy: build: a <b> & c","allowed_mentions":{"parse":[]}}`,
		},
		{
			name: "slack", url: "https://hooks.slack.com/services/T0/B0/secret-token", path: "/services/T0/B0/secret-token",
			want: `{"text":"web in default failed to deploy: build: a &lt;b&gt; &amp; c"}`,
		},
		{
			name: "discord, not a webhook path", url: "https://discord.com/other", path: "/other",
			want: `{"kind":"deployment_failed","subject":{"id":"APP","name":"web","project_id":"PROJECT","project_name":"default"},"message":"web in default failed to deploy: build: a <b> & c","time":"2026-01-02T03:04:05Z"}`,
		},
		{
			name: "anything else", url: "https://chat.example.test/hooks/pantalan?key=secret-token", path: "/hooks/pantalan",
			want: `{"kind":"deployment_failed","subject":{"id":"APP","name":"web","project_id":"PROJECT","project_name":"default"},"message":"web in default failed to deploy: build: a <b> & c","time":"2026-01-02T03:04:05Z"}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSeam(t)
			host := strings.Split(strings.TrimPrefix(c.url, "https://"), "/")[0]
			hook := s.webhookAt(host)
			if got := s.setWebhook(c.url); got.status != http.StatusOK || field(t, got, "host") != host {
				t.Fatalf("PUT webhook = %d %q, want 200 with host %s", got.status, got.body, host)
			}
			app := s.createApp("web")

			s.failDeployment(app, "a <b> & c")

			call := hook.nextCall(t)
			want := strings.NewReplacer("APP", app, "PROJECT", s.project()).Replace(c.want)
			var wantBody any
			if err := json.Unmarshal([]byte(want), &wantBody); err != nil {
				t.Fatal(err)
			}
			if call.path != c.path || call.contentType != "application/json" || !reflect.DeepEqual(call.body, wantBody) {
				t.Errorf("the webhook got %s %s %v, want %s application/json %s", call.path, call.contentType, call.body, c.path, want)
			}
		})
	}
}

func TestTheWebhooksURLIsNeverAnswered(t *testing.T) {
	s := newSeam(t)
	if got := s.get("/api/v1/notifications/webhook", withToken(adminToken)); got.status != http.StatusOK || field(t, got, "host") != "" {
		t.Fatalf("GET webhook with none set = %d %q, want 200 with no host", got.status, got.body)
	}

	put := s.setWebhook("https://discord.com/api/webhooks/123/secret-token")

	got := s.get("/api/v1/notifications/webhook", withToken(adminToken))
	for _, r := range []response{put, got} {
		if r.status != http.StatusOK || field(t, r, "host") != "discord.com" || strings.Contains(r.body, "secret-token") || strings.Contains(r.body, "webhooks") {
			t.Errorf("answer = %d %q, want 200 with host discord.com and no URL", r.status, r.body)
		}
	}
}

// discordHook is a Discord webhook URL whose token a log must never show.
const discordHook = "https://discord.com/api/webhooks/123/secret-token"

// waitForLog waits until the NotificationService has logged want.
func (s *seam) waitForLog(want string) string {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if log := s.notifyLog.String(); strings.Contains(log, want) {
			return log
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("log = %q, want %q within 5s", s.notifyLog.String(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAWebhookThatFailsTwiceGetsTheMessageOnTheThirdTry(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com", 500, 500, 200)
	s.setWebhook(discordHook)

	s.failDeployment(s.createApp("web"), "boom")

	hook.nextCall(t)
	for range 2 {
		s.clock.waitForTimer(t)
		hook.noCall(t) // it waits before trying again
		s.clock.advance(time.Minute)
		hook.nextCall(t)
	}
	hook.noCall(t)
	if log := s.notifyLog.String(); log != "" {
		t.Errorf("log = %q, want nothing", log)
	}
}

func TestAWebhookThatNeverAnswers2xxGets3AttemptsThenALogLineNamingItsHost(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com", 404)
	s.setWebhook(discordHook)

	s.failDeployment(s.createApp("web"), "boom")

	hook.nextCall(t)
	for range 2 {
		s.clock.waitForTimer(t)
		s.clock.advance(time.Minute)
		hook.nextCall(t)
	}
	log := s.waitForLog("notification not sent")
	if !strings.Contains(log, "host=discord.com") || strings.Contains(log, "secret-token") || strings.Contains(log, "webhooks") {
		t.Errorf("log = %q, want discord.com named and nothing of its URL", log)
	}
	s.clock.advance(time.Hour)
	hook.noCall(t)
}

func TestARepeatDroppedByTheHourlyLimitIsNotSent(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com")
	s.setWebhook(discordHook)
	app := s.createApp("web")
	s.failDeployment(app, "first")
	hook.nextCall(t)

	s.failDeployment(app, "second")

	hook.noCall(t)
}

func TestASlowWebhookDoesNotHoldUpTheFailedDeployment(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com").hanging(t)
	s.setWebhook(discordHook)
	app := s.createApp("web")

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.failDeployment(app, "boom")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second): // waiting on it never ends: its retries wait on the clock
		t.Fatal("the failed Deployment waited on the webhook")
	}
	hook.nextCall(t)
	if got := s.get("/api/v1/apps/"+app+"/deployments", withToken(adminToken)); got.status != http.StatusOK || !strings.Contains(got.body, `"failed"`) {
		t.Errorf("deployments = %d %q, want the failed one", got.status, got.body)
	}
}

func TestOnlyAnAbsoluteHTTPOrHTTPSURLIsSaved(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com")
	s.setWebhook(discordHook)
	for _, url := range []string{"ftp://x", "not a url", "/api/webhooks/1/t", "https://"} {
		got := s.setWebhook(url)
		if got.status != http.StatusBadRequest || field(t, got, "field") != "url" {
			t.Errorf("PUT %q = %d %q, want 400 about url", url, got.status, got.body)
		}
	}
	if got := s.get("/api/v1/notifications/webhook", withToken(adminToken)); field(t, got, "host") != "discord.com" {
		t.Errorf("after refusals, GET webhook = %q, want discord.com still", got.body)
	}

	if got := s.setWebhook(""); got.status != http.StatusOK || field(t, got, "host") != "" {
		t.Fatalf("PUT empty = %d %q, want 200 with no host", got.status, got.body)
	}
	if got := s.get("/api/v1/notifications/webhook", withToken(adminToken)); field(t, got, "host") != "" {
		t.Errorf("after turning it off, GET webhook = %q, want no host", got.body)
	}
	s.failDeployment(s.createApp("web"), "boom")
	hook.noCall(t)
}

// testWebhook sends the test message.
func (s *seam) testWebhook() response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/notifications/webhook/test", "", withToken(adminToken))
}

func TestTheTestMessageIsSentLikeANotificationButNotRecorded(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("chat.example.test")
	s.setWebhook("https://chat.example.test/hook")

	if got := s.testWebhook(); got.status != http.StatusNoContent {
		t.Fatalf("POST test = %d %q, want 204", got.status, got.body)
	}

	call := hook.nextCall(t)
	body, _ := call.body.(map[string]any)
	if body["kind"] != "test" || !strings.Contains(body["message"].(string), "test message") || body["time"] != "2026-01-02T03:04:05Z" {
		t.Errorf("the webhook got %v, want a test message, now", call.body)
	}
	if ns := s.listNotifications(); len(ns) != 0 {
		t.Errorf("Notifications = %+v, want none", ns)
	}
}

func TestTheTestMessageSaysWhyItFailed(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*seam)
		want  string
	}{
		{"an error status", func(s *seam) { s.webhookAt("discord.com", 500) }, "discord.com answered 500 Internal Server Error"},
		{"a timeout", func(s *seam) { s.webhookAt("discord.com").hanging(s.t) }, "discord.com didn't answer in time"},
		{"an unreachable host", func(*seam) {}, "can't reach discord.com"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSeam(t)
			c.setup(s)
			s.setWebhook(discordHook)

			got := s.testWebhook()

			if msg, _ := field(t, got, "error").(string); got.status != http.StatusBadGateway || !strings.Contains(msg, c.want) || strings.Contains(msg, "secret-token") {
				t.Errorf("POST test = %d %q, want 502 saying %q and nothing of the URL", got.status, got.body, c.want)
			}
			if ns := s.listNotifications(); len(ns) != 0 {
				t.Errorf("Notifications = %+v, want none", ns)
			}
		})
	}
}

func TestTheTestMessageNeedsAWebhook(t *testing.T) {
	s := newSeam(t)
	if got := s.testWebhook(); got.status != http.StatusBadRequest {
		t.Errorf("POST test with no webhook = %d %q, want 400", got.status, got.body)
	}
}

func TestTheNotificationWebhookNeedsACredential(t *testing.T) {
	s := newSeam(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notifications/webhook"},
		{http.MethodPut, "/api/v1/notifications/webhook"},
		{http.MethodPost, "/api/v1/notifications/webhook/test"},
	} {
		if got := s.do(r.method, r.path, ""); got.status != http.StatusUnauthorized {
			t.Errorf("%s %s with no credential = %d, want 401", r.method, r.path, got.status)
		}
	}
}

func TestALongNotificationIsCutToFitADiscordMessage(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("discord.com")
	s.setWebhook(discordHook)

	s.failDeployment(s.createApp("web"), strings.Repeat("é", 3000))

	content := hook.nextCall(t).body.(map[string]any)["content"].(string)
	if n := len([]rune(content)); n != 2000 || !strings.HasSuffix(content, "é…") {
		t.Errorf("content is %d characters ending %q, want 2000 ending in an ellipsis", n, content[len(content)-8:])
	}
}
