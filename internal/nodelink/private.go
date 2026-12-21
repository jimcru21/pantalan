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
		if r.Method != http.MethodPost || r.URL.Path != privatePath || r.ProtoMajor != 2 {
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
	return l.dial(ctx, projectStreamPath+"?"+q.Encode(), "the Project bridge")
}

func (a *Agent) projectStream(w http.ResponseWriter, r *http.Request) {
	if a.ProjectBridge == nil {
		http.NotFound(w, r)
		return
	}
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	q := r.URL.Query()
	port, _ := strconv.Atoi(q.Get("port"))
	conn, err := service.DialProjectBridge(r.Context(), a.ProjectBridge, q.Get("project"), q.Get("container"), port)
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
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0711); err != nil && !os.IsExist(err) {
		return err
	}
	path := filepath.Join(dir, privateSocket)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// Docker mounts the traversable child only. The parent stays owner-only.
	if err := os.Chmod(path, 0666); err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{Handler: privateHandler(dial), Protocols: h2(), ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	context.AfterFunc(ctx, func() { srv.Close() })
	go srv.Serve(ln)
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
	return ServePrivateSocket(ctx, dir, func(ctx context.Context, project, endpoint string, port int) (io.ReadWriteCloser, error) {
		return dialStream(ctx, t, privateURL("https://"+a.Server, project, endpoint, port), "private endpoint", a.Secret)
	})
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
	t := &http.Transport{Protocols: h2(), DisableCompression: true, ResponseHeaderTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/relay/"+privateSocket)
		}}
	defer t.CloseIdleConnections()
	address := privateURL("http://unix", project, endpoint, p)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			stream, err := dialStream(ctx, t, address, "private endpoint", "")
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
