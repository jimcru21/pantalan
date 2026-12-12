package nodelink

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// Agent is the Node agent's end of the link: it connects out to Pantalan
// and serves what Pantalan asks of its Node.
type Agent struct {
	// Server is the Dashboard listener's host:port.
	Server string
	// Secret is the Node's, which the Node agent proves itself with.
	Secret string
	// KeyPin is the Dashboard certificate's key, as dashtls.KeyPin gives
	// it: the Node agent talks to no server without it.
	KeyPin string
	// ProcRoot is where the Node's hostname is read; usually /proc.
	ProcRoot string
	// DockerSocket is the Node's Docker Engine API unix socket.
	DockerSocket string
	// Host and Docker read the Node for its Usage and Docker version, as
	// the first Node is read; nil means a nodeinfo.Sampler of ProcRoot,
	// which Run runs, and a nodeinfo.Docker on DockerSocket.
	Host   interface{ Snapshot() nodeinfo.Snapshot }
	Docker nodeDocker
	// Now is the Node's clock; nil means time.Now.
	Now func() time.Time
	// Dial opens the TCP connection to Server; nil means net.Dialer's.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Backoff waits out the delay before a reconnect; nil means
	// time.After.
	Backoff func(time.Duration) <-chan time.Time
	// Remove takes the Node agent off its Node once Pantalan has removed
	// the Node; nil means RemoveScript run in a unit of its own, as it
	// stops the Node agent's service.
	Remove func() error
	// UpgradeDocker upgrades Docker's packages on the Node; nil means
	// UpgradeDockerScript run as root.
	UpgradeDocker func(ctx context.Context) error
	Log           *slog.Logger

	summary *minuteSummary

	mu       sync.Mutex
	removing bool           // once Pantalan has removed the Node
	streams  sync.WaitGroup // connections to the Node's Docker
}

// RemoveScript stops the Node agent and removes its service, its binary
// and its file, as root; it leaves Docker. The docs give it for removing
// a Node agent Pantalan couldn't reach.
const RemoveScript = "systemctl disable --now pantalan-agent.service; rm -f /etc/systemd/system/pantalan-agent.service /etc/pantalan/agent.conf /usr/local/bin/pantalan; rmdir /etc/pantalan 2>/dev/null; systemctl daemon-reload"

type nodeDocker interface {
	Summary(ctx context.Context) (nodeinfo.DockerSummary, error)
	Stats(ctx context.Context, apiVersion string, ids []string) map[string]nodeinfo.ContainerStats
}

const (
	firstRetry = time.Second
	maxRetry   = 30 * time.Second
)

// errNotPantalan is a server whose certificate isn't for Pantalan's key.
var errNotPantalan = errors.New("the server's certificate isn't Pantalan's: its key doesn't match the pinned one")

// Run keeps the Node agent connected until ctx ends: when the link drops
// or can't be made, it waits and connects again, longer each time up to
// 30 s, and from the start once it was connected.
func (a *Agent) Run(ctx context.Context) {
	if a.Now == nil {
		a.Now = time.Now
	}
	if a.Host == nil {
		sampler := nodeinfo.NewSampler(nodeinfo.Host{ProcRoot: a.ProcRoot}, a.Log, a.Now)
		go sampler.Run(ctx, nil)
		a.Host = sampler
	}
	if a.Docker == nil {
		a.Docker = nodeinfo.NewDocker(a.DockerSocket, nil, a.Now)
	}
	a.summary = &minuteSummary{nodeDocker: a.Docker, now: a.Now}
	backoff := a.Backoff
	if backoff == nil {
		backoff = time.After
	}
	wait := firstRetry
	for {
		connected, err := a.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			wait = firstRetry
		}
		a.Log.Warn("not connected to Pantalan; retrying", "server", a.Server, "err", err, "in", wait)
		select {
		case <-backoff(wait):
		case <-ctx.Done():
			return
		}
		wait = min(wait*2, maxRetry)
	}
}

// connect makes one link and serves it until it drops. connected reports
// whether Pantalan took the link.
func (a *Agent) connect(ctx context.Context) (connected bool, err error) {
	dial := a.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 30 * time.Second}).DialContext
	}
	raw, err := dial(ctx, "tcp", a.Server)
	if err != nil {
		return false, err
	}
	host, _, _ := net.SplitHostPort(a.Server)
	conn := tls.Client(raw, &tls.Config{
		ServerName: host,
		// Not skipped: VerifyConnection checks the certificate is for
		// Pantalan's key, which the handshake proves the server holds.
		// The chain and names can't be checked: the certificate is
		// self-signed, and the address may be one it doesn't name.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || dashtls.KeyPin(cs.PeerCertificates[0]) != a.KeyPin {
				return errNotPantalan
			}
			return nil
		},
		NextProtos: []string{"http/1.1"}, // an upgrade needs HTTP/1.1
		MinVersion: tls.VersionTLS12,
	})
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	if err := conn.HandshakeContext(ctx); err != nil {
		return false, err
	}

	req, err := http.NewRequest(http.MethodGet, "https://"+a.Server+Path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+a.Secret)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	req.Header.Set(HostnameHeader, a.hostname())
	if err := req.Write(conn); err != nil {
		return false, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return false, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		return false, fmt.Errorf("Pantalan refused the Node agent: %s", resp.Status)
	}
	a.Log.Info("connected to Pantalan", "server", a.Server)

	// One connection, served until it closes.
	ln := &oneConn{conn: bufConn{Conn: conn, r: br}, closed: make(chan struct{})}
	srv := &http.Server{
		Handler:   a.handler(),
		Protocols: h2(),
		HTTP2:     health(),
		ConnState: func(_ net.Conn, st http.ConnState) {
			if st == http.StateClosed {
				ln.Close()
			}
		},
		ErrorLog: slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
	}
	return true, srv.Serve(ln)
}

// hostname is the one the Node reports, read as the host sampler reads it.
func (a *Agent) hostname() string {
	b, _ := os.ReadFile(filepath.Join(a.ProcRoot, "sys", "kernel", "hostname"))
	return strings.TrimSpace(string(b))
}

func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /docker", a.docker)
	mux.HandleFunc("GET "+readingPath, a.reading)
	mux.HandleFunc("POST "+removePath, a.remove)
	mux.HandleFunc("POST "+upgradeDockerPath, a.upgradeDocker)
	return mux
}

// UpgradeDockerScript upgrades the packages the installer installs Docker
// CE with, and only those that are installed, held ones too: Docker the
// Admin installed or pinned themselves is upgraded all the same.
const UpgradeDockerScript = "apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -q -y --only-upgrade --allow-change-held-packages -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin"

// upgradeDocker upgrades the Node's Docker packages and answers the
// version Docker then reports, or why it couldn't.
func (a *Agent) upgradeDocker(w http.ResponseWriter, r *http.Request) {
	upgrade := a.UpgradeDocker
	if upgrade == nil {
		upgrade = upgradeDockerPackages
	}
	// Not cut off when the link drops: a killed apt leaves dpkg half done.
	if err := upgrade(context.WithoutCancel(r.Context())); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.summary.forget()
	summary, err := a.summary.Summary(r.Context())
	if err != nil {
		http.Error(w, "Docker doesn't answer after its upgrade: "+err.Error(), http.StatusBadGateway)
		return
	}
	io.WriteString(w, summary.Info.ServerVersion)
}

// upgradeDockerPackages runs UpgradeDockerScript; its error ends with
// the last lines apt wrote.
func upgradeDockerPackages(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "sh", "-c", UpgradeDockerScript).CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("upgrading Docker's packages failed (%w): %s", err, strings.Join(lines[max(0, len(lines)-3):], " "))
	}
	return nil
}

// remove answers that Pantalan has removed the Node, then takes the Node
// agent off it once the builds it carries have ended on their own. It
// takes no new ones.
func (a *Agent) remove(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	first := !a.removing
	a.removing = true
	a.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
	if !first {
		return
	}
	go func() {
		a.streams.Wait()
		a.Log.Info("Pantalan removed this Node: removing the Node agent")
		remove := a.Remove
		if remove == nil {
			remove = removeService
		}
		if err := remove(); err != nil {
			a.Log.Error("remove the Node agent", "err", err)
		}
	}()
}

// removeService runs RemoveScript in a transient unit: stopping the
// Node agent's service stops every process in it.
func removeService() error {
	out, err := exec.Command("systemd-run", "--collect", "--unit=pantalan-agent-removal", "sh", "-c", RemoveScript).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// reading answers the Node's Usage over the last minute, its Docker's
// version, and the Node as its status is judged.
func (a *Agent) reading(w http.ResponseWriter, r *http.Request) {
	var out service.NodeAgentReading
	now := a.Now()
	if u, ok := (nodeinfo.UsageReader{Host: a.Host, Docker: a.summary}).ReadNode(r.Context(), now.Add(-time.Minute), now); ok {
		out.Usage = &u
	}
	summary, err := a.summary.Summary(r.Context())
	if err == nil {
		out.DockerVersion = summary.Info.ServerVersion
	}
	host := a.Host.Snapshot()
	out.Node = nodeinfo.StatusReading(host, summary, err)
	if latest, ok := host.Latest(); ok && latest.HasCPU {
		out.CPU = new(latest.CPUPercent / 100)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// minuteSummary reads Docker's summary at most once every
// nodeinfo.StatusDockerEvery, as the first Node's status check does:
// each read is several Engine API calls, and Pantalan reads the Node
// every few seconds.
type minuteSummary struct {
	nodeDocker
	now func() time.Time

	mu      sync.Mutex
	readAt  time.Time // zero before the first read
	summary nodeinfo.DockerSummary
	err     error
}

// forget has the next Summary read Docker again.
func (m *minuteSummary) forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readAt = time.Time{}
}

func (m *minuteSummary) Summary(ctx context.Context) (nodeinfo.DockerSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now := m.now(); m.readAt.IsZero() || now.Sub(m.readAt) >= nodeinfo.StatusDockerEvery {
		m.summary, m.err = m.nodeDocker.Summary(ctx)
		m.readAt = now
	}
	return m.summary, m.err
}

// docker connects the stream to the Node's Docker, both ways, until
// Docker ends it or Pantalan does.
func (a *Agent) docker(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	if a.removing {
		a.mu.Unlock()
		http.Error(w, "the Node has been removed", http.StatusGone)
		return
	}
	a.streams.Add(1)
	a.mu.Unlock()
	defer a.streams.Done()
	d, err := (&net.Dialer{}).DialContext(r.Context(), "unix", a.DockerSocket)
	if err != nil {
		http.Error(w, "the Node's Docker can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer d.Close()
	stop := context.AfterFunc(r.Context(), func() { d.Close() })
	defer stop()
	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}
	go func() {
		io.Copy(d, r.Body)
		d.(*net.UnixConn).CloseWrite()
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := d.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if rc.Flush() != nil {
				return
			}
		}
		if err != nil {
			return // Docker is done; ending the response passes that on
		}
	}
}

// bufConn reads what the upgrade's reader already buffered first.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// oneConn is a listener that accepts one connection, then waits until
// it is closed.
type oneConn struct {
	conn   net.Conn
	once   sync.Once
	taken  bool
	closed chan struct{}
	mu     sync.Mutex
}

func (l *oneConn) Accept() (net.Conn, error) {
	l.mu.Lock()
	if !l.taken {
		l.taken = true
		l.mu.Unlock()
		return l.conn, nil
	}
	l.mu.Unlock()
	<-l.closed
	return nil, net.ErrClosed
}

func (l *oneConn) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *oneConn) Addr() net.Addr { return l.conn.LocalAddr() }
