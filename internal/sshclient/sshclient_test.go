package sshclient_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/pantalan/pantalan/internal/sshclient"
)

// zeros is a stdin that never ends.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// stallingConn stops reading the connection once stop is called, as a
// server whose network drops large packets does: the client's writes
// fill the TCP buffers and block.
type stallingConn struct {
	net.Conn
	once    sync.Once
	stopped chan struct{}
	closed  chan struct{}
}

func (c *stallingConn) stop() { c.once.Do(func() { close(c.stopped) }) }

func (c *stallingConn) Read(p []byte) (int, error) {
	select {
	case <-c.stopped:
		<-c.closed
		return 0, io.EOF
	default:
		return c.Conn.Read(p)
	}
}

// stallingServer is an SSH server that accepts any key and stops reading
// its connection once it has accepted an exec. Its small receive buffer
// has the client's write to the connection block before the channel's
// 2 MiB window runs out, which is the hang Run must get out of.
func stallingServer(t *testing.T) string {
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	lc := net.ListenConfig{Control: func(_, _ string, rc syscall.RawConn) error {
		return rc.Control(func(fd uintptr) { syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4096) })
	}}
	l, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); l.Close() })
	go func() {
		nc, err := l.Accept()
		if err != nil {
			return
		}
		conn := &stallingConn{Conn: nc, stopped: make(chan struct{}), closed: done}
		defer conn.Close()
		_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for nch := range chans {
			_, chReqs, err := nch.Accept() // its data is never read
			if err != nil {
				return
			}
			go func() {
				for req := range chReqs {
					req.Reply(req.Type == "exec", nil)
					if req.Type == "exec" {
						conn.stop()
					}
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestRunReturnsOnceItsContextEndsWhileTheServerStopsReading(t *testing.T) {
	var c sshclient.Client
	key, err := c.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := c.Dial(context.Background(), stallingServer(t), "root", key)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ran := make(chan error, 1)
	go func() { ran <- conn.Run(ctx, "cat > /dev/null", zeros{}, io.Discard) }()
	select {
	case err := <-ran:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Run = %v, want %v", err, context.DeadlineExceeded)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't return 8s after its context ended")
	}
}
