// Package sshclient is the SSH port's adapter (service.SSH): Pantalan
// signs in to a server it adds as a Node, for its setup only.
package sshclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/pantalan/pantalan/internal/service"
)

// dialTimeout bounds connecting and signing in.
const dialTimeout = 30 * time.Second

// Client signs in with an ed25519 key.
type Client struct{}

// NewKey makes an ed25519 private key with no passphrase.
func (Client) NewKey() ([]byte, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(key, "pantalan")
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(block), nil
}

func (Client) PublicKey(key []byte) (string, error) {
	signer, err := ssh.ParsePrivateKey(key)
	if _, ok := err.(*ssh.PassphraseMissingError); ok {
		return "", service.ErrSSHKeyPassphrase
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " pantalan", nil
}

// Dial accepts whatever host key the server has: setup writes its
// fingerprint to the setup log, and nothing is remembered, since SSH
// isn't used again.
func (Client) Dial(ctx context.Context, addr, user string, key []byte) (service.SSHSession, error) {
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, err
	}
	var hostKey string
	cfg := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			hostKey = ssh.FingerprintSHA256(k)
			return nil
		},
		Timeout: dialTimeout,
	}
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(dialTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, service.ErrSSHKeyRefused
		}
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return &session{client: ssh.NewClient(c, chans, reqs), hostKey: hostKey}, nil
}

type session struct {
	client  *ssh.Client
	hostKey string
}

func (s *session) HostKey() string { return s.hostKey }
func (s *session) Close() error    { return s.client.Close() }

func (s *session) Run(ctx context.Context, cmd string, stdin io.Reader, out io.Writer) error {
	sess, err := s.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	w := &lockedWriter{w: out} // stdout and stderr are copied at once
	sess.Stdin, sess.Stdout, sess.Stderr = stdin, w, w
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// Closing only the session can block for good: a stdin write
		// stuck on a full TCP buffer holds the connection's write lock.
		s.client.Close()
		<-done // so nothing is written to out once Run has returned
		return ctx.Err()
	}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
