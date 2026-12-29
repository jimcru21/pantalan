package nodelink

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	privatePath       = "/node-agent/private"
	projectStreamPath = "/project-stream"
	privateSocket     = "stream.sock"
	RelaySocketDir    = DataDir + "/private-relay/socket"
)

// PrivateDial connects a Project relay to its authorized live workload.
type PrivateDial func(ctx context.Context, source, project, endpoint string, port int) (io.ReadWriteCloser, error)

type privateDial func(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error)

func privateURL(server, project, endpoint string, port int) string {
	return server + privatePath + "?" + url.Values{"project": {project}, "endpoint": {endpoint}, "port": {strconv.Itoa(port)}}.Encode()
}

func privateHandler(dial privateDial) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != privatePath || r.ProtoMajor != 2 {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodOptions:
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPost:
		default:
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		project, endpoint := q.Get("project"), q.Get("endpoint")
		port, err := strconv.Atoi(q.Get("port"))
		if err != nil || port < 1 || port > 65535 || project == "" || endpoint == "" {
			http.Error(w, "invalid private endpoint", http.StatusBadRequest)
			return
		}
		conn, err := dial(r.Context(), project, endpoint, port)
		if err != nil {
			http.Error(w, "private endpoint unavailable", http.StatusBadGateway)
			return
		}
		serveStream(w, r, conn)
	}
}

func (e Endpoint) private(w http.ResponseWriter, r *http.Request, n domain.Node) {
	if e.Private == nil || n.Role != domain.NodeRoleApp || n.State != domain.NodeReady {
		http.NotFound(w, r)
		return
	}
	done, err := e.Nodes.LinkDone(n.ID)
	if err != nil {
		http.Error(w, "App Node not connected", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	privateHandler(func(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error) {
		return e.Private(ctx, n.ID, project, endpoint, port)
	})(w, r.WithContext(ctx))
}

func (l *Link) StreamProject(ctx context.Context, project, container string, port int) (io.ReadWriteCloser, error) {
	q := url.Values{"project": {project}, "container": {container}, "port": {strconv.Itoa(port)}}
	stream, err := dialStream(ctx, l.cc, "http://node-agent"+projectStreamPath+"?"+q.Encode(), "the Project bridge", "", 10*time.Second)
	if err != nil && l.cc.Err() != nil {
		return nil, fmt.Errorf("%w: %w", service.ErrNotConnected, err)
	}
	return stream, err
}

func (a *Agent) projectStream(w http.ResponseWriter, r *http.Request) {
	if a.ProjectStream == nil {
		http.NotFound(w, r)
		return
	}
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	q := r.URL.Query()
	port, _ := strconv.Atoi(q.Get("port"))
	conn, err := a.ProjectStream(r.Context(), q.Get("project"), q.Get("container"), port)
	if err != nil {
		http.Error(w, "the Project endpoint can't be reached", http.StatusBadGateway)
		return
	}
	serveStream(w, r, conn)
}

// ServePrivateSocket starts the Unix-only relay for helpers inside Docker.
// Mount the dedicated directory, not the socket inode: helpers keep working
// when Pantalan or the Node agent recreates the socket during a restart.
func ServePrivateSocket(ctx context.Context, dir string, dial func(context.Context, string, string, int) (io.ReadWriteCloser, error)) error {
	return servePrivateSocket(ctx, dir, privateHandler(dial))
}

func servePrivateSocket(ctx context.Context, dir string, handler http.Handler) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o711); err != nil && !os.IsExist(err) {
		return err
	}
	path := filepath.Join(dir, privateSocket)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Bind through the directory descriptor so long data paths still fit
	// sockaddr_un; Docker mounts the real directory at /relay.
	mount, err := os.Open(dir)
	if err != nil {
		return err
	}
	ln, err := net.Listen("unix", fmt.Sprintf("/proc/self/fd/%d/%s", mount.Fd(), privateSocket))
	if err != nil {
		mount.Close()
		return err
	}
	// Docker mounts the traversable child only. The parent stays owner-only.
	if err := os.Chmod(path, 0o666); err != nil {
		ln.Close()
		mount.Close()
		return err
	}
	srv := &http.Server{
		Handler: handler, Protocols: h2(), ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		stop := context.AfterFunc(ctx, func() { srv.Close() })
		defer stop()
		defer mount.Close()
		srv.Serve(ln)
	}()
	return nil
}

// ServePrivateRelays carries the local Unix socket to the Dashboard over
// HTTPS using the same pinned certificate and Node secret as the Node link.
func (a *Agent) ServePrivateRelays(ctx context.Context, dir string) error {
	tls := a.tlsConfig()
	tls.NextProtos = nil
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	t := &http.Transport{DialContext: a.dial, TLSClientConfig: tls, Protocols: protocols, DisableCompression: true, ResponseHeaderTimeout: 10 * time.Second}
	context.AfterFunc(ctx, t.CloseIdleConnections)
	stream := privateHandler(func(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error) {
		return dialStream(ctx, t, privateURL("https://"+a.Server, project, endpoint, port), "private endpoint", a.Secret, 0)
	})
	return servePrivateSocket(ctx, dir, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions && r.URL.Path == privatePath && r.ProtoMajor == 2 {
			if err := probePrivate(r.Context(), t, "https://"+a.Server, a.Secret); err != nil {
				http.Error(w, "private relay cannot reach the Dashboard", http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		stream.ServeHTTP(w, r)
	}))
}

func probePrivate(ctx context.Context, t http.RoundTripper, server, secret string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, server+privatePath, nil)
	if err != nil {
		return err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	res, err := t.RoundTrip(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("private relay probe: %s", res.Status)
	}
	return nil
}

func relayTransport() *http.Transport {
	return &http.Transport{
		Protocols: h2(), DisableCompression: true, ResponseHeaderTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/relay/"+privateSocket)
		},
	}
}

// CheckPrivateRelay runs inside the existing helper, without access to any
// additional network or credentials. With no endpoint it only checks the link.
func CheckPrivateRelay(ctx context.Context, project, endpoint, port string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if project == "" {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", "127.0.0.1:"+port)
		if err == nil {
			conn.Close()
		}
		return err
	}
	t := relayTransport()
	defer t.CloseIdleConnections()
	if endpoint == "" {
		return probePrivate(ctx, t, "http://unix", "")
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return err
	}
	conn, err := dialStream(ctx, t, privateURL("http://unix", project, endpoint, p), "private endpoint", "", 0)
	if err != nil {
		return err
	}
	return conn.Close()
}

// RunPrivateRelay is the process inside a single Project's bridge. A TCP
// client can provide bytes, never the address or Project used to dial.
func RunPrivateRelay(ctx context.Context, project, endpoint, port string) error {
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("invalid private relay port %q", port)
	}
	ln, err := net.Listen("tcp4", ":"+port)
	if err != nil {
		return err
	}
	defer ln.Close()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	t := relayTransport()
	defer t.CloseIdleConnections()
	address := privateURL("http://unix", project, endpoint, p)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			stream, err := dialStream(ctx, t, address, "private endpoint", "", 0)
			if err != nil {
				return
			}
			defer stream.Close()
			go func() {
				io.Copy(stream, conn)
				closeWrite(stream)
			}()
			io.Copy(conn, stream)
		}()
	}
}

func closeWrite(conn io.ReadWriteCloser) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}
