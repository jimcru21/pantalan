package main

import (
	"bufio"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/service"
)

// shortIdleTimeout lowers idleTimeout for one test.
func shortIdleTimeout(t *testing.T) {
	was := idleTimeout
	idleTimeout = 200 * time.Millisecond
	t.Cleanup(func() { idleTimeout = was })
}

// An idle keep-alive connection holds a file descriptor, so the proxy
// closes it after idleTimeout instead of waiting for the next request
// forever.
func TestTheProxyClosesAnIdleKeepAliveConnection(t *testing.T) {
	shortIdleTimeout(t)
	s := startServe(t, serveEnv(t))

	conn, err := net.Dial("tcp", s.addr(t, "proxy"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: nobody.test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.Close {
		t.Fatal("the proxy closed the connection after the request, want it kept alive")
	}

	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read on an idle keep-alive connection = %v, want EOF once the proxy closes it", err)
	}
}

// proxyTo serves the proxy as Pantalan does, routing app.test to app,
// and returns its address.
func proxyTo(t *testing.T, app http.Handler) string {
	upstream := httptest.NewServer(app)
	t.Cleanup(upstream.Close)
	p := proxy.New(slog.New(slog.DiscardHandler), func(string) bool { return false })
	p.SetAppRoutes([]service.NodeDomain{{Hostname: "app.test", AppID: "app", Upstream: upstream.Listener.Addr().String()}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httpServer(p, nil)
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func TestADownloadSlowerThanTheIdleTimeoutIsNotCut(t *testing.T) {
	shortIdleTimeout(t)
	front := proxyTo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "first ")
		w.(http.Flusher).Flush()
		time.Sleep(3 * idleTimeout)
		io.WriteString(w, "last")
	}))

	req, _ := http.NewRequest(http.MethodGet, "http://"+front+"/big.iso", nil)
	req.Host = "app.test"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "first last" {
		t.Errorf("download through the proxy = %q, %v, want %q", body, err, "first last")
	}
}

func TestAWebSocketQuietLongerThanTheIdleTimeoutIsNotCut(t *testing.T) {
	shortIdleTimeout(t)
	front := proxyTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		io.Copy(conn, rw) // echo
	}))

	conn, err := net.Dial("tcp", front)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET /socket HTTP/1.1\r\nHost: app.test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade through the proxy = %v, %v, want 101", resp, err)
	}

	time.Sleep(3 * idleTimeout)
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(conn, "ping")
	got := make([]byte, 4)
	if _, err := io.ReadFull(r, got); err != nil || string(got) != "ping" {
		t.Errorf("echo after a quiet spell = %q, %v, want %q", got, err, "ping")
	}
}
