package nodelink

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// An added App Node pulls from the Build Node's registry through Pantalan
// (ADR 0019): its Docker asks a port of its loopback, which its Node agent
// opens for the pull (relayRegistry) and passes on to Pantalan's endpoint
// over HTTPS, and that (Endpoint.registry) to the registry through the
// Build Node's link.

// RelayRegistry has the App Node's Node agent listen at addr, a free port
// of its loopback, for a pull, until ctx ends or the link drops.
func (l *Link) RelayRegistry(ctx context.Context) (addr string, err error) {
	s, err := l.dial(ctx, relayPath, "the Node's loopback")
	if err != nil {
		return "", err
	}
	addr, err = bufio.NewReader(s).ReadString('\n')
	if err != nil {
		s.Close()
		return "", fmt.Errorf("read the Node agent's answer: %w", err)
	}
	return strings.TrimSpace(addr), nil
}

// relayRegistry listens on a free port of the Node's loopback, answers
// with its address, and passes each request there on to Pantalan, until
// the stream ends: then the port closes, and every request with it.
func (a *Agent) relayRegistry(w http.ResponseWriter, r *http.Request) {
	if !a.carry(w) {
		return
	}
	defer a.streams.Done()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	pantalan := &http.Transport{DialContext: a.dial, TLSClientConfig: a.tlsConfig(), DisableCompression: true}
	defer pantalan.CloseIdleConnections()
	errorLog := slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn)
	srv := &http.Server{
		Handler: &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(&url.URL{Scheme: "https", Host: a.Server, Path: registryPath})
				pr.Out.Header.Set("Authorization", "Bearer "+a.Secret)
			},
			Transport: pantalan,
			ErrorLog:  errorLog,
		},
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          errorLog,
	}
	defer srv.Close()
	go srv.Serve(ln)
	fmt.Fprintln(w, ln.Addr())
	if http.NewResponseController(w).Flush() != nil {
		return
	}
	<-r.Context().Done()
}

// registry passes r, a request of node's Docker for path, on to the Build
// Node's registry, as part of a pull running there.
func (e Endpoint) registry(w http.ResponseWriter, r *http.Request, node domain.Node, path string) {
	pull, ok := e.Nodes.AuthorizePull(node, r.Method, path)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(pull.Running, cancel)()
	(&httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &url.URL{Scheme: "http", Host: "registry", Path: path, RawQuery: pr.In.URL.RawQuery}
			pr.Out.Host = ""
			pr.Out.Header.Del("Authorization") // the Node's secret stays here
		},
		Transport: &http.Transport{
			DialContext:        func(ctx context.Context, _, _ string) (net.Conn, error) { return pull.Dial(ctx) },
			DisableKeepAlives:  true, // one connection, a stream of the link, for each request
			DisableCompression: true,
		},
		ErrorLog: slog.NewLogLogger(e.Log.Handler(), slog.LevelWarn),
	}).ServeHTTP(w, r.WithContext(ctx))
}
