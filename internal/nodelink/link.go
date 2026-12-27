// Package nodelink is the link between Pantalan and an added Node's Node
// agent (ADR 0012), both ends of it. The Node agent dials the Dashboard's
// HTTPS listener, trusts it by its key (dashtls.KeyPin), proves itself
// with its Node's secret and upgrades the connection. Over it Pantalan
// then speaks HTTP/2 to the Node agent, which serves each stream: one
// stream is one connection to the Node's Docker, both ways at once, with
// half-closes passed on, as buildx needs (#282).
package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	// Path is the Node agent's endpoint on the Dashboard listener.
	Path = "/node-agent"
	// protocol is what the Node agent upgrades its connection to.
	protocol = "pantalan-node-agent"
	// HostnameHeader carries the hostname the Node reports.
	HostnameHeader = "Pantalan-Hostname"
	// VersionHeader carries the Node agent's version.
	VersionHeader = "Pantalan-Version"
	// readingPath is where the Node agent answers what it reads of its
	// Node, as a service.NodeAgentReading.
	readingPath = "/reading"
	// removePath is where Pantalan tells the Node agent its Node is
	// removed.
	removePath = "/remove"
	// replacePath is where Pantalan sends the Node agent its binary, to
	// replace itself with; binarySHA256Header carries its SHA-256, hex.
	replacePath        = "/replace"
	binarySHA256Header = "Pantalan-Binary-Sha256"
	// upgradeDockerPath is where Pantalan has the Node agent upgrade its
	// Node's Docker packages.
	upgradeDockerPath = "/upgrade-docker"
	// firewallPath is where Pantalan reads the Node's Firewall (GET), and
	// changes it with a service.FirewallRequest (POST).
	firewallPath      = "/firewall"
	sshStatusPath     = "/ssh"
	sshProtectionPath = "/ssh/protection"
	// domainsPath is where Pantalan sends an App Node the Domains its
	// proxy serves; healthPath where it has it check a container's
	// health; certificatePath where it has it request (POST), read (GET)
	// and forget (DELETE) a Domain's Certificate; signedPath where it has
	// it make a key and CSR (POST), install what Pantalan had signed for
	// it (PUT) and discard it (DELETE), for Cloudflare Origin CA.
	domainsPath     = "/domains"
	healthPath      = "/health"
	healthProbePath = "/health/probe"
	certificatePath = "/certificate"
	signedPath      = "/signed-certificate"
	// trafficPath is where Pantalan takes the Traffic an App Node's proxy
	// counted.
	trafficPath = "/traffic"
	// loopbackPath is where Pantalan connects to a port on the Node's
	// loopback, as to an admin tool there.
	loopbackPath = "/loopback"
	// relayPath is where Pantalan has an App Node relay the Build Node's
	// registry on its loopback, for a pull; registryPath is where that
	// App Node's Node agent passes the pull's requests on to, on the
	// Dashboard listener.
	relayPath    = "/relay-registry"
	registryPath = Path + "/registry"
)

// h2 is HTTP/2 without TLS of its own: the link's TLS is the connection's.
func h2() *http.Protocols {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	return &p
}

// health has each end ping a link that has gone quiet, and drop it when
// the ping goes unanswered, so a link the network lost silently is
// noticed within a minute. Its receive windows cap how fast a stream
// flows: one window per round trip, so 32 MiB lets a build's context and
// image through at 320 MiB/s over 100 ms. Every stream shares the
// connection's window, kept at the client's default of 1 GiB.
func health() *http.HTTP2Config {
	return &http.HTTP2Config{
		SendPingTimeout:               30 * time.Second,
		PingTimeout:                   15 * time.Second,
		MaxReceiveBufferPerStream:     32 << 20,
		MaxReceiveBufferPerConnection: 1 << 30,
	}
}

// Link is Pantalan's end of a Node agent's connection.
type Link struct {
	conn               net.Conn
	cc                 *http.ClientConn
	done               chan struct{}
	once               sync.Once
	httpAccessRevision atomic.Uint64
}

// Endpoint is the Node agents' endpoint on the Dashboard listener: at
// Path it takes a Node agent's connection over as its Node's link, and
// under registryPath it passes an App Node's pull on to the Build Node's
// registry. It takes only a Node's secret, never the Admin Token or a
// session.
type Endpoint struct {
	Nodes *service.NodeService
	// Stopping closes when Pantalan stops; each link is closed then, and
	// its Node agent connects to the next run.
	Stopping <-chan struct{}
	Log      *slog.Logger
	Private  PrivateDial
}

func (e Endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	node, err := e.Nodes.Authenticate(r.Context(), secret)
	if errors.Is(err, domain.ErrNotFound) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err != nil {
		e.Log.Error("authenticate a Node agent", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if r.URL.Path == privatePath {
		e.private(w, r, node)
		return
	}
	if path, ok := strings.CutPrefix(r.URL.Path, registryPath); ok {
		e.registry(w, r, node, path)
		return
	}
	link, err := Upgrade(w, r)
	if err != nil {
		e.Log.Warn("a Node agent's link failed", "node", node.ID, "err", err)
		return
	}
	if err := e.Nodes.Connect(r.Context(), node.ID, secret, r.Header.Get(HostnameHeader), r.Header.Get(VersionHeader), link); err != nil {
		e.Log.Error("connect a Node agent", "node", node.ID, "err", err)
		link.Close()
		return
	}
	go func() {
		select {
		case <-link.Done():
		case <-e.Stopping:
			link.Close() // the Node agent connects to the next run
		}
	}()
}

// Upgrade takes over the connection of r, a Node agent's request the
// caller has authenticated, as a Link. On error Upgrade has answered r,
// or closed its connection.
func Upgrade(w http.ResponseWriter, r *http.Request) (*Link, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), protocol) {
		w.Header().Set("Upgrade", protocol)
		http.Error(w, "upgrade to "+protocol+" required", http.StatusUpgradeRequired)
		return nil, errors.New("not an upgrade to " + protocol)
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	// The Node agent sends nothing more until it has read this, so brw
	// holds none of its bytes.
	brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + protocol + "\r\n\r\n")
	if err := brw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}
	l := &Link{conn: conn, done: make(chan struct{})}
	tr := &http.Transport{
		Protocols: h2(),
		HTTP2:     health(),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return watchedConn{Conn: conn, ended: l.end}, nil
		},
	}
	l.cc, err = tr.NewClientConn(context.Background(), "http", "node-agent:80")
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("start HTTP/2 on the Node agent's link: %w", err)
	}
	return l, nil
}

// Done is closed once the link has dropped or been closed.
func (l *Link) Done() <-chan struct{} { return l.done }

// Close drops the link.
func (l *Link) Close() error {
	l.end()
	return l.cc.Close()
}

func (l *Link) end() {
	l.once.Do(func() {
		l.conn.Close()
		close(l.done)
	})
}

// DialDocker opens a connection to the Node's Docker Engine API. It
// implements CloseWrite, which passes a half-close on to Docker. Ending
// ctx ends the connection, on the Node too.
func (l *Link) DialDocker(ctx context.Context) (io.ReadWriteCloser, error) {
	return l.dial(ctx, "/docker", "the Node's Docker")
}

// DialLoopback opens a connection to port on the Node's loopback, as
// DialDocker does to its Docker.
func (l *Link) DialLoopback(ctx context.Context, port string) (io.ReadWriteCloser, error) {
	return l.dial(ctx, loopbackPath+"?"+url.Values{"port": {port}}.Encode(), "port "+port+" on the Node")
}

// dial opens a connection to what the Node agent connects path to, what.
func (l *Link) dial(ctx context.Context, path, what string) (io.ReadWriteCloser, error) {
	return dialStream(ctx, l.cc, "http://node-agent"+path, what, "", 0)
}

func dialStream(ctx context.Context, transport http.RoundTripper, address, what, secret string, setupTimeout time.Duration) (io.ReadWriteCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	if setupTimeout > 0 {
		timer := time.AfterFunc(setupTimeout, cancel)
		defer timer.Stop()
	}
	pr, pw := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, pr)
	if err != nil {
		cancel()
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		cancel()
		pw.Close()
		return nil, fmt.Errorf("reach %s: %w", what, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		cancel()
		pw.Close()
		return nil, fmt.Errorf("reach %s: %s", what, strings.TrimSpace(string(msg)))
	}
	s := &stream{w: pw, r: resp.Body, cancel: cancel}
	context.AfterFunc(ctx, func() { s.Close() })
	return s, nil
}

// Read asks the Node agent what it reads of its Node now.
func (l *Link) Read(ctx context.Context) (service.NodeAgentReading, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node-agent"+readingPath, nil)
	if err != nil {
		return service.NodeAgentReading{}, err
	}
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		return service.NodeAgentReading{}, fmt.Errorf("read the Node: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return service.NodeAgentReading{}, fmt.Errorf("read the Node: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var r service.NodeAgentReading
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return service.NodeAgentReading{}, fmt.Errorf("read the Node: %w", err)
	}
	return r, nil
}

// Remove tells the Node agent Pantalan has removed its Node: it takes
// itself off the Node once the builds it carries have ended.
func (l *Link) Remove(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node-agent"+removePath, nil)
	if err != nil {
		return err
	}
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("tell the Node agent: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("tell the Node agent: %s", resp.Status)
	}
	return nil
}

// Replace sends the Node agent binary, Pantalan's, of size bytes and
// SHA-256 sum (hex), to replace itself with. Once it answers it has,
// Replace drops the link, so that it restarts into it.
func (l *Link) Replace(ctx context.Context, binary io.Reader, size int64, sum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node-agent"+replacePath, binary)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set(binarySHA256Header, sum)
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("send it Pantalan's binary: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	l.Close()
	return nil
}

// Refresh has the Node agent do its part of a Node refresh, upgrading
// its Node's Docker packages, and returns the version Docker reports
// after.
func (l *Link) Refresh(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node-agent"+upgradeDockerPath, nil)
	if err != nil {
		return "", err
	}
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		return "", fmt.Errorf("reach the Node agent: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", fmt.Errorf("read the Node agent's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(strings.TrimSpace(string(body)))
	}
	return strings.TrimSpace(string(body)), nil
}

func (l *Link) ReadSSHStatus(ctx context.Context) domain.SSHStatus {
	body, err := l.call(ctx, http.MethodGet, sshStatusPath, nil, nil, http.StatusOK)
	if err == nil {
		var status domain.SSHStatus
		if json.Unmarshal(body, &status) == nil {
			return status
		}
	}
	return domain.SSHStatus{State: domain.SSHUnavailable}
}

func (l *Link) SSHProtection(ctx context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	method, path := http.MethodGet, sshProtectionPath
	if action != domain.SSHProtectionRead {
		method, path = http.MethodPost, path+"/"+string(action)
		if action == domain.SSHProtectionUnban {
			path += "/" + ip.String()
		}
	}
	body, err := l.call(ctx, method, path, nil, nil, http.StatusOK)
	if err == nil {
		var status domain.SSHProtection
		if json.Unmarshal(body, &status) == nil {
			return status
		}
	}
	return domain.SSHProtection{State: domain.SSHProtectionUnavailable}
}

func (l *Link) ChangeSSH(ctx context.Context, req service.SSHChangeRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	answer, err := l.call(ctx, http.MethodPost, sshStatusPath, nil, bytes.NewReader(body), http.StatusOK)
	var reply service.SSHChangeReply
	if err != nil || json.Unmarshal(answer, &reply) != nil {
		return fmt.Errorf("%w: SSH sign-in settings unavailable", service.ErrNotConnected)
	}
	return reply.Err()
}

// ReadFirewall has the Node agent read its Node's Firewall.
func (l *Link) ReadFirewall(ctx context.Context) (domain.Firewall, error) {
	body, err := l.call(ctx, http.MethodGet, firewallPath, nil, nil, http.StatusOK)
	if err != nil {
		return domain.Firewall{}, fmt.Errorf("read the Node's Firewall: %w", err)
	}
	var fw domain.Firewall
	if err := json.Unmarshal(body, &fw); err != nil {
		return domain.Firewall{}, fmt.Errorf("read the Node's Firewall: %w", err)
	}
	return fw, nil
}

// OpenPort has the Node agent open p in its Node's Firewall.
func (l *Link) OpenPort(ctx context.Context, p domain.PortRule) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "open", Open: &p})
}

// EditRule has the Node agent make the rule with ID id into p's.
func (l *Link) EditRule(ctx context.Context, id string, p domain.PortRule) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "edit", Edit: id, Open: &p})
}

// CloseRule has the Node agent delete the rule with ID id from its Node's
// Firewall.
func (l *Link) CloseRule(ctx context.Context, id string) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "close", Close: id})
}

// TurnOn has the Node agent turn its Node's Firewall on.
func (l *Link) TurnOn(ctx context.Context) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "on"})
}

// TurnOff has the Node agent turn its Node's Firewall off.
func (l *Link) TurnOff(ctx context.Context) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "off"})
}

func (l *Link) ChangeDockerProtection(ctx context.Context, req domain.DockerProtectionChange) error {
	return l.changeFirewall(ctx, service.FirewallRequest{Do: "docker-protection", DockerProtection: &req})
}

func (l *Link) changeFirewall(ctx context.Context, req service.FirewallRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	answer, err := l.call(ctx, http.MethodPost, firewallPath, nil, bytes.NewReader(body), http.StatusOK)
	if err != nil {
		return fmt.Errorf("change the Node's Firewall: %w", err)
	}
	var r service.FirewallReply
	if err := json.Unmarshal(answer, &r); err != nil {
		return fmt.Errorf("change the Node's Firewall: %w", err)
	}
	return r.Err()
}

// ServeDomains has the App Node's proxy serve table in place of what it
// served before.
func (l *Link) ServeDomains(ctx context.Context, table []service.NodeDomain) error {
	body, err := json.Marshal(table)
	if err != nil {
		return err
	}
	_, err = l.call(ctx, http.MethodPut, domainsPath, nil, strings.NewReader(string(body)), http.StatusNoContent)
	return err
}

func (l *Link) WithdrawAppDomains(ctx context.Context, appID string) error {
	_, err := l.call(ctx, http.MethodDelete, domainsPath, url.Values{"app_id": {appID}}, nil, http.StatusNoContent)
	return err
}

// TakeTraffic takes the Traffic the App Node's proxy counted for each
// App since the last take, which starts it counting again.
func (l *Link) TakeTraffic(ctx context.Context) (map[string]service.Traffic, error) {
	body, err := l.call(ctx, http.MethodPost, trafficPath, nil, nil, http.StatusOK)
	if err != nil {
		return nil, fmt.Errorf("take the Traffic: %w", err)
	}
	var t map[string]service.Traffic
	if err := json.Unmarshal(body, &t); err != nil {
		return nil, fmt.Errorf("take the Traffic: %w", err)
	}
	return t, nil
}

// WaitHealthy runs the replacement's HTTP check on the App Node.
func (l *Link) WaitHealthy(ctx context.Context, probe service.HTTPProbe) error {
	body, err := json.Marshal(probe)
	if err != nil {
		return err
	}
	_, err = l.call(ctx, http.MethodPost, healthProbePath, nil, bytes.NewReader(body), http.StatusNoContent)
	var refused refusal
	if !errors.As(err, &refused) || refused.status != http.StatusNotFound {
		return err
	}
	if probe.Policy.Path != "" || probe.Policy.GraceSeconds != 0 || probe.Policy.Timeout() != 60*time.Second {
		return errors.New("this App Node's agent does not support custom health checks; upgrade the Node agent before deploying")
	}
	_, err = l.call(ctx, http.MethodPost, healthPath, url.Values{"upstream": {probe.Upstream}}, nil, http.StatusNoContent)
	return err
}

// Obtain has the App Node request hostname's Certificate from authority,
// and returns when it expires, or the authority's error.
func (l *Link) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	body, err := l.call(ctx, http.MethodPost, certificatePath, certificateQuery(hostname, authority), nil, http.StatusOK)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, string(body))
}

// Held reads when the Certificate the App Node holds for hostname from
// authority expires; false when it holds none (the Node agent answers
// 404), an error when it can't be asked.
func (l *Link) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool, error) {
	body, err := l.call(ctx, http.MethodGet, certificatePath, certificateQuery(hostname, authority), nil, http.StatusOK)
	if refused := (refusal{}); errors.As(err, &refused) && refused.status == http.StatusNotFound {
		return time.Time{}, false, nil
	} else if err != nil {
		return time.Time{}, false, err
	}
	expires, err := time.Parse(time.RFC3339Nano, string(body))
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read the Node agent's answer: %w", err)
	}
	return expires, true, nil
}

// Request has the App Node make and keep a new key for hostname's
// Certificate from authority, and returns its CSR, in PEM: the key stays
// there.
func (l *Link) Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) ([]byte, error) {
	return l.call(ctx, http.MethodPost, signedPath, certificateQuery(hostname, authority), nil, http.StatusOK)
}

// Install has the App Node keep chain, in PEM, signed for the key of its
// latest Request for hostname, as its Certificate from authority, and
// returns when it expires.
func (l *Link) Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (time.Time, error) {
	body, err := l.call(ctx, http.MethodPut, signedPath, certificateQuery(hostname, authority), bytes.NewReader(chain), http.StatusOK)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, string(body))
}

// Discard has the App Node delete hostname's Certificate from authority
// and its keys, and returns its serial number; "" when it held none.
func (l *Link) Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (string, error) {
	body, err := l.call(ctx, http.MethodDelete, signedPath, certificateQuery(hostname, authority), nil, http.StatusOK)
	return string(body), err
}

// Forget has the App Node delete hostname's Certificates and keys.
func (l *Link) Forget(ctx context.Context, hostname string) error {
	_, err := l.call(ctx, http.MethodDelete, certificatePath, url.Values{"hostname": {hostname}}, nil, http.StatusNoContent)
	return err
}

func certificateQuery(hostname string, authority domain.CertificateAuthority) url.Values {
	return url.Values{"hostname": {hostname}, "authority": {string(authority)}}
}

// callLimit is the most call reads of an answer: the Traffic of many
// Apps is the longest.
const callLimit = 8 << 20

// call sends method path?query with body to the Node agent and returns
// its answer, up to callLimit bytes, an error with its text unless its
// status is want.
func (l *Link) call(ctx context.Context, method, path string, query url.Values, body io.Reader, want int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://node-agent"+path+"?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		// Most likely the link dropped, as it does when Pantalan stops.
		return nil, fmt.Errorf("reach the Node agent: %w (%w)", err, service.ErrNotConnected)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, callLimit))
	if err != nil {
		return nil, fmt.Errorf("read the Node agent's answer: %w", err)
	}
	if resp.StatusCode != want {
		return nil, refusal{status: resp.StatusCode, text: strings.TrimSpace(string(out))}
	}
	return out, nil
}

// refusal is the Node agent's answer with a status other than the one
// wanted: its text says why.
type refusal struct {
	status int
	text   string
}

func (r refusal) Error() string { return r.text }

// stream is one connection to the Node's Docker or loopback, carried by
// one HTTP/2 stream: the request body is what goes there, the response
// body what comes back.
type stream struct {
	w      *io.PipeWriter
	r      io.ReadCloser
	cancel context.CancelFunc
}

func (s *stream) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *stream) Write(p []byte) (int, error) { return s.w.Write(p) }

// CloseWrite tells the other end nothing more is coming, as closing a
// socket's write side does; what it still sends can be read.
func (s *stream) CloseWrite() error { return s.w.Close() }

// Close ends the connection both ways.
func (s *stream) Close() error {
	s.w.Close()
	s.cancel()
	return s.r.Close()
}

// watchedConn calls ended once reading from the connection fails, which
// is how a link that dropped shows itself.
type watchedConn struct {
	net.Conn
	ended func()
}

func (c watchedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.ended()
	}
	return n, err
}
