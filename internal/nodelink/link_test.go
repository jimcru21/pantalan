package nodelink_test

import (
	"context"
	"crypto/x509"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

// A build sends its context over the link and gets its image back: the
// link's receive windows, not the round trip, should cap how fast that
// flows.
func TestAStreamOverALinkWithARoundTripOf100msIsntCappedByASmallWindow(t *testing.T) {
	const size = 50 << 20
	const oneWay = 50 * time.Millisecond
	dir, err := os.MkdirTemp("", "nl") // short enough for a unix socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "docker.sock")
	docker, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docker.Close() })
	go func() { // a Docker that reads all it is sent, then answers how much
		c, err := docker.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		n, _ := io.Copy(io.Discard, c)
		if n == size {
			io.WriteString(c, "ok")
		}
	}()

	links := make(chan *nodelink.Link, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l, err := nodelink.Upgrade(w, r); err == nil {
			links <- l
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(t.Context())
	agent := &nodelink.Agent{
		Server:       srv.Listener.Addr().String(),
		Secret:       "secret",
		Trusts:       func(c *x509.Certificate) bool { return c.Equal(srv.Certificate()) },
		ProcRoot:     t.TempDir(),
		DockerSocket: sock,
		Node:         noReader{},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			near, far := net.Pipe()
			go delay(c, far, oneWay)
			go delay(far, c, oneWay)
			return near, nil
		},
		Backoff: func(time.Duration) <-chan time.Time { return nil },
		Log:     slog.New(slog.DiscardHandler),
	}
	done := make(chan struct{})
	go func() { defer close(done); agent.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	var link *nodelink.Link
	select {
	case link = <-links:
	case <-time.After(5 * time.Second):
		t.Fatal("the Node agent never connected")
	}
	t.Cleanup(func() { link.Close() })

	start := time.Now()
	s, err := link.DialDocker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := io.Copy(s, io.LimitReader(zeros{}, size)); err != nil {
		t.Fatal(err)
	}
	s.(interface{ CloseWrite() error }).CloseWrite()
	got, err := io.ReadAll(s)
	elapsed := time.Since(start)
	if err != nil || string(got) != "ok" {
		t.Fatalf("Docker answered %q, %v; want ok, having got all %d bytes", got, err, size)
	}
	// A 1 MB window lets 1 MB through per 100 ms round trip: 5 s for 50 MB.
	if elapsed > 2500*time.Millisecond {
		t.Errorf("50 MB took %v over a link with a 100 ms round trip, want well under the 5 s a 1 MB window takes", elapsed)
	}
}

// delay copies src to dst, each read arriving d after it was read, as a
// network with that latency would deliver it.
func delay(dst io.WriteCloser, src io.Reader, d time.Duration) {
	type chunk struct {
		b   []byte
		due time.Time
	}
	q := make(chan chunk, 1<<14)
	go func() {
		defer dst.Close()
		for c := range q {
			time.Sleep(time.Until(c.due))
			if _, err := dst.Write(c.b); err != nil {
				return
			}
		}
	}()
	defer close(q)
	for {
		b := make([]byte, 32<<10)
		n, err := src.Read(b)
		if n > 0 {
			q <- chunk{b[:n], time.Now().Add(d)}
		}
		if err != nil {
			return
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type noReader struct{}

func (noReader) Read(context.Context) service.NodeAgentReading { return service.NodeAgentReading{} }
func (noReader) DockerVersion(context.Context) (string, error) { return "", nil }
