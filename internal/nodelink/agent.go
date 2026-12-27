package nodelink

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Agent is the Node agent's end of the link: it connects out to Pantalan
// and serves what Pantalan asks of its Node.
type Agent struct {
	// Server is the Dashboard listener's host:port.
	Server string
	// Secret is the Node's, which the Node agent proves itself with.
	Secret string
	// Trusts reports whether a certificate is the Dashboard's, by its key
	// (dashtls.KeyPin): the Node agent talks to no server it doesn't trust.
	Trusts func(*x509.Certificate) bool
	// ProcRoot is where the Node's hostname is read; usually /proc.
	ProcRoot string
	// DockerSocket is the Node's Docker Engine API unix socket.
	DockerSocket   string
	ProjectStream  service.ProjectStream
	VolumeCapturer service.VolumeCaptureNode
	VolumeSets     func(context.Context, service.VolumeSetRequest, io.Reader) (service.VolumeSetReply, error)
	// Node reads the Node for Pantalan (nodeinfo.AgentReader).
	Node NodeReader
	// Dial opens the TCP connection to Server; nil means net.Dialer's.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Backoff waits out the delay before a reconnect; nil means
	// time.After.
	Backoff func(time.Duration) <-chan time.Time
	// Remove takes the Node agent off its Node once Pantalan has removed
	// the Node; nil means RemoveScript run in a unit of its own, as it
	// stops the Node agent's service.
	Remove func() error
	// Version is the Node agent's, which it reports when it connects.
	Version string
	// Executable is the Node agent's own binary, which it overwrites with
	// Pantalan's when their versions differ; "" means os.Executable's.
	Executable string
	// Restart starts the Node agent again from the binary it replaced
	// itself with, once its link has dropped; nil means exec'ing it in
	// this process's place. Run returns once Restart has.
	Restart func()
	// UpgradeDocker upgrades Docker's packages on the Node; nil means
	// UpgradeDockerScript run as root.
	UpgradeDocker func(ctx context.Context) error
	// Firewall is the Node's, which the Node agent, as root, reads and
	// changes itself.
	Firewall      service.Firewall
	SSHStatus     service.SSHSignIn
	SSHProtection service.SSHProtection
	// Proxy, Certificates and Health serve an App Node's Domains: Proxy
	// routes them as Pantalan says, Certificates gets theirs and keeps
	// them on the Node (ADR 0006), and Health checks a container before
	// it goes live. Nil on a Build Node, which serves none. NoHTTPS is
	// why the Node's HTTPS listener isn't up, nil when it is.
	Proxy        service.Router
	Certificates service.Certificates
	Health       service.HealthChecker
	NoHTTPS      error
	Log          *slog.Logger

	mu               sync.Mutex
	removing         bool           // once Pantalan has removed the Node
	replaced         string         // the binary it swapped in, once it has
	streams          sync.WaitGroup // connections to the Node's Docker and loopback, registry relays and changes to the Firewall
	changing         sync.RWMutex   // read-locked by each change to the Firewall, which a restart waits for
	accessMu         sync.Mutex
	accessConnection uint64
	domains
}

// DataDir is where an App Node's Node agent keeps its Domains'
// Certificates and keys.
const DataDir = "/var/lib/pantalan-agent"

// RemoveScript stops the Node agent and settles pending SSH sign-in changes
// before deleting the recovery binary. It leaves Docker.
const RemoveScript = `set -e
if [ -e /etc/systemd/system/pantalan-agent.service ]; then
	systemctl disable --now pantalan-agent.service
fi
if [ -e /var/lib/pantalan-ssh/change.json ] && [ -e /usr/local/bin/pantalan ]; then
	/usr/local/bin/pantalan ssh-recover remove
fi
if [ -e /var/lib/pantalan-docker-protection/state.json ] && [ -e /usr/local/bin/pantalan ]; then
	/usr/local/bin/pantalan firewall docker-disable
	rm -f /var/lib/pantalan-docker-protection/state.json /var/lib/pantalan-docker-protection/lock
	rmdir /var/lib/pantalan-docker-protection
fi
rm -f /etc/systemd/system/pantalan-agent.service /etc/pantalan/agent.conf /usr/local/bin/pantalan
rm -rf ` + DataDir + `
rmdir /etc/pantalan 2>/dev/null || :
systemctl daemon-reload`

// NodeReader reads the Node agent's Node.
type NodeReader interface {
	// Read is what it answers Pantalan's reading with.
	Read(ctx context.Context) service.NodeAgentReading
	// DockerVersion reads Docker's version now, as it is after an upgrade.
	DockerVersion(ctx context.Context) (string, error)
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
	backoff := a.Backoff
	if backoff == nil {
		backoff = time.After
	}
	restore, _ := a.SSHProtection.(interface{ RestoreSSHBans(context.Context) })
	var stopRestore context.CancelFunc
	online := func() {
		if stopRestore != nil {
			stopRestore()
			stopRestore = nil
		}
	}
	defer online()
	startRestore := func() context.CancelFunc {
		offline, cancel := context.WithCancel(ctx)
		go restore.RestoreSSHBans(offline)
		return cancel
	}
	wait := firstRetry
	for {
		if restore != nil && stopRestore == nil {
			stopRestore = startRestore()
		}
		connected, err := a.connect(ctx, online)
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		replaced := a.replaced
		a.mu.Unlock()
		if replaced != "" {
			a.changing.Lock() // for good: this process is done
			a.Log.Info("restarting into Pantalan's binary", "binary", replaced)
			if a.Restart != nil {
				a.Restart()
				return
			}
			restartInPlace(replaced, a.Log)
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
func (a *Agent) connect(ctx context.Context, online func()) (connected bool, err error) {
	raw, err := a.dial(ctx, "tcp", a.Server)
	if err != nil {
		return false, err
	}
	conn := tls.Client(raw, a.tlsConfig())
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
	req.Header.Set(VersionHeader, a.Version)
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
	a.Log.Info("connected to Pantalan", "server", a.Server, "version", a.Version)
	online()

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

// dial opens a TCP connection to Pantalan.
func (a *Agent) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if a.Dial != nil {
		return a.Dial(ctx, network, addr)
	}
	return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, addr)
}

// tlsConfig is how the Node agent talks to Pantalan, and to no other
// server.
func (a *Agent) tlsConfig() *tls.Config {
	host, _, _ := net.SplitHostPort(a.Server)
	return &tls.Config{
		ServerName: host,
		// Not skipped: VerifyConnection checks the certificate is for
		// Pantalan's key, which the handshake proves the server holds.
		// The chain and names can't be checked: the certificate is
		// self-signed, and the address may be one it doesn't name.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !a.Trusts(cs.PeerCertificates[0]) {
				return errNotPantalan
			}
			return nil
		},
		NextProtos: []string{"http/1.1"}, // an upgrade needs HTTP/1.1
		MinVersion: tls.VersionTLS12,
	}
}

// hostname is the one the Node reports, read as the host sampler reads it.
func (a *Agent) hostname() string {
	b, _ := os.ReadFile(filepath.Join(a.ProcRoot, "sys", "kernel", "hostname"))
	return strings.TrimSpace(string(b))
}

func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /docker", a.docker)
	mux.HandleFunc("POST "+loopbackPath, a.loopback)
	mux.HandleFunc("POST "+projectStreamPath, a.projectStream)
	mux.HandleFunc("POST "+volumeCapturePath, a.volumeCapture)
	mux.HandleFunc("GET "+volumeCapturePath, a.volumeCaptureArtifact)
	mux.HandleFunc("DELETE "+volumeCapturePath, a.volumeCaptureArtifact)
	mux.HandleFunc("POST "+volumeSetPath, a.volumeSet)
	mux.HandleFunc("POST "+relayPath, a.relayRegistry)
	mux.HandleFunc("GET "+readingPath, a.reading)
	mux.HandleFunc("POST "+removePath, a.remove)
	mux.HandleFunc("POST "+replacePath, a.replace)
	mux.HandleFunc("POST "+upgradeDockerPath, a.upgradeDocker)
	mux.HandleFunc("GET "+sshProtectionPath, a.sshProtection(domain.SSHProtectionRead))
	mux.HandleFunc("POST "+sshBansPath, a.syncSSHBans)
	mux.HandleFunc("POST "+sshProtectionPath+"/enable", a.sshProtection(domain.SSHProtectionEnable))
	mux.HandleFunc("POST "+sshProtectionPath+"/disable", a.sshProtection(domain.SSHProtectionDisable))
	mux.HandleFunc("POST "+sshProtectionPath+"/unban/{ip}", a.sshProtection(domain.SSHProtectionUnban))
	mux.HandleFunc("GET "+firewallPath, a.readFirewall)
	mux.HandleFunc("GET "+sshStatusPath, a.readSSHStatus)
	mux.HandleFunc("POST "+sshStatusPath, a.changeSSH)
	mux.HandleFunc("POST "+firewallPath, a.changeFirewall)
	mux.HandleFunc("PUT "+domainsPath, a.serveDomains)
	mux.HandleFunc("DELETE "+domainsPath, a.withdrawAppDomains)
	mux.HandleFunc("POST "+appBansPath, a.syncAppBans)
	mux.HandleFunc("POST "+healthPath, a.checkHealth)
	mux.HandleFunc("POST "+healthProbePath, a.checkHealthProbe)
	mux.HandleFunc("POST "+certificatePath, a.obtain)
	mux.HandleFunc("GET "+certificatePath, a.held)
	mux.HandleFunc("DELETE "+certificatePath, a.forget)
	mux.HandleFunc("POST "+signedPath, a.request)
	mux.HandleFunc("PUT "+signedPath, a.install)
	mux.HandleFunc("DELETE "+signedPath, a.discard)
	mux.HandleFunc("POST "+trafficPath, a.takeTraffic)
	mux.HandleFunc("GET "+httpAccessPath, a.readHTTPAccessLog)
	mux.HandleFunc("PUT "+httpAccessPath, a.httpAccessSync())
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
	version, err := a.Node.DockerVersion(r.Context())
	if err != nil {
		http.Error(w, "Docker doesn't answer after its upgrade: "+err.Error(), http.StatusBadGateway)
		return
	}
	io.WriteString(w, version)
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
// agent off it once the builds it carries, and a change to the Firewall,
// have ended on their own. It takes no new ones.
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

// replace swaps the binary in the request in for the Node agent's own,
// once it has checked it arrived whole: its SHA-256 is the one Pantalan
// sent. Pantalan then drops the link, and Run restarts into it. A binary
// that fails the check is deleted, and the Node agent runs on as it was.
func (a *Agent) replace(w http.ResponseWriter, r *http.Request) {
	exe, err := a.swapIn(r.Body, r.Header.Get(binarySHA256Header))
	if err != nil {
		a.Log.Error("replace the Node agent with Pantalan's binary", "err", err)
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	a.mu.Lock()
	a.replaced = exe
	a.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// swapIn writes body beside the Node agent's binary and, if its SHA-256
// is want, renames it over the binary, whose path it returns.
func (a *Agent) swapIn(body io.Reader, want string) (string, error) {
	exe := a.Executable
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", err
		}
	}
	next := exe + ".new"
	f, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), body)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if got := hex.EncodeToString(h.Sum(nil)); err == nil && got != want {
		err = fmt.Errorf("the binary didn't arrive whole: its SHA-256 is %s, not %s", got, want)
	}
	if err == nil {
		err = os.Rename(next, exe)
	}
	if err != nil {
		os.Remove(next)
		return "", err
	}
	return exe, nil
}

// restartInPlace execs exe in this process's place. If it can't, it
// exits, and systemd starts the Node agent again, from exe.
func restartInPlace(exe string, log *slog.Logger) {
	err := syscall.Exec(exe, os.Args, os.Environ())
	log.Error("restart into Pantalan's binary; exiting for systemd to", "err", err)
	os.Exit(1)
}

// reading answers the Node's Usage over the last minute, its Docker's
// version, and the Node as its status is judged.
func (a *Agent) reading(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a.Node.Read(r.Context()))
}

func (a *Agent) readSSHStatus(w http.ResponseWriter, r *http.Request) {
	if a.SSHStatus == nil {
		http.Error(w, "SSH sign-in settings unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a.SSHStatus.ReadSSHStatus(r.Context()))
}

func (a *Agent) sshProtection(action domain.SSHProtectionAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var ip netip.Addr
		if action == domain.SSHProtectionUnban {
			var err error
			ip, err = netip.ParseAddr(r.PathValue("ip"))
			if err != nil || ip.Zone() != "" {
				http.Error(w, "an IPv4 or IPv6 address is required", http.StatusBadRequest)
				return
			}
		}
		status := domain.SSHProtection{State: domain.SSHProtectionUnavailable}
		if a.SSHProtection != nil {
			status = a.SSHProtection.SSHProtection(r.Context(), action, ip)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(status)
	}
}

func (a *Agent) changeSSH(w http.ResponseWriter, r *http.Request) {
	if a.SSHStatus == nil {
		http.Error(w, "SSH sign-in settings unavailable", http.StatusServiceUnavailable)
		return
	}
	var req service.SSHChangeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Validate() != nil {
		http.Error(w, "invalid SSH sign-in change", http.StatusBadRequest)
		return
	}
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	a.changing.RLock()
	defer a.changing.RUnlock()
	var reply service.SSHChangeReply
	if err := a.SSHStatus.ChangeSSH(r.Context(), req); err != nil {
		reply.Error = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(reply)
}

// readFirewall answers the Node's Firewall, or why it can't be read.
func (a *Agent) readFirewall(w http.ResponseWriter, r *http.Request) {
	fw, err := a.Firewall.ReadFirewall(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(fw)
}

// The Node agent neither goes nor restarts while the Firewall is changing,
// even if the initiating link drops.
func (a *Agent) changeFirewall(w http.ResponseWriter, r *http.Request) {
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	a.changing.RLock()
	defer a.changing.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	if err := service.AnswerFirewall(r.Context(), a.Firewall, r.Body, w); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// docker connects the stream to the Node's Docker, both ways, until
// Docker ends it or Pantalan does.
func (a *Agent) docker(w http.ResponseWriter, r *http.Request) {
	a.bridge(w, r, "unix", a.DockerSocket, "the Node's Docker")
}

// loopback connects the stream to the port asked for on the Node's
// loopback, as docker does to its Docker; nothing off the Node is
// reached.
func (a *Agent) loopback(w http.ResponseWriter, r *http.Request) {
	port := r.URL.Query().Get("port")
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		http.Error(w, "no port: "+port, http.StatusBadRequest)
		return
	}
	a.bridge(w, r, "tcp", net.JoinHostPort("127.0.0.1", port), "port "+port)
}

// carry counts a stream in a.streams, unless the Node has been removed:
// it then answers w so, and returns false.
func (a *Agent) carry(w http.ResponseWriter) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.removing {
		http.Error(w, "the Node has been removed", http.StatusGone)
		return false
	}
	a.streams.Add(1)
	return true
}

// bridge connects the stream to addr on network, what, both ways, until
// it ends the stream or Pantalan does.
func (a *Agent) bridge(w http.ResponseWriter, r *http.Request, network, addr, what string) {
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	d, err := (&net.Dialer{}).DialContext(r.Context(), network, addr)
	if err != nil {
		http.Error(w, what+" can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	serveStream(w, r, d)
}

func serveStream(w http.ResponseWriter, r *http.Request, d io.ReadWriteCloser) {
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
		closeWrite(d)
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
			return // it is done; ending the response passes that on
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
