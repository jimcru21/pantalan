package httpapi

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sessioncookie"
)

// openAdminTool sends the browser to the Database's admin tool on the
// Dashboard's second port, at the host the browser reached the Dashboard
// by. The Dashboard's "Open pgAdmin" and "Open phpMyAdmin" link here, in
// a new tab.
func (h *handler) openAdminTool(w http.ResponseWriter, r *http.Request) {
	db, err := h.deps.Databases.Get(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		h.writeError(w, err)
		return
	case !service.HasAdminTool(db.Engine):
		h.writeError(w, fmt.Errorf("%w: a Redis Database has no admin tool", domain.ErrConflict))
		return
	case db.State != domain.DatabaseRunning:
		h.writeError(w, service.ErrDatabaseNotRunning)
		return
	case h.deps.AdminToolsPort == "":
		h.writeError(w, fmt.Errorf("%w: the admin tools' port isn't open on this Node; the service's log says why", domain.ErrConflict))
		return
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host // no port: the browser's default
	}
	host = net.JoinHostPort(strings.Trim(host, "[]"), h.deps.AdminToolsPort)
	http.Redirect(w, r, "https://"+host+service.AdminToolPath(db.Engine, db.ProjectID), http.StatusSeeOther)
}

// NewAdminToolsHandler serves the Projects' admin tools on the
// Dashboard's second port: a separate origin, so a script-injection bug
// in a tool can't act as the Admin on the Dashboard. Every request needs
// the Admin's Dashboard session, the browser's cookie for this host; the
// Admin Token is refused, as the tools are interactive only.
func NewAdminToolsHandler(deps Deps) http.Handler {
	if deps.After == nil {
		deps.After = time.After
	}
	h := &handler{deps: deps}
	mux := http.NewServeMux()
	for _, engine := range []domain.Engine{domain.EnginePostgreSQL, domain.EngineMariaDB} {
		mux.HandleFunc(service.AdminToolPath(engine, "{project}"), h.adminTool(engine))
	}
	return logRequests(deps.Log, requireSession(deps.Sessions, deps.Log, mux))
}

// requireSession lets through only a request with a live session cookie
// and no Authorization header.
func requireSession(sessions Sessions, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := sessioncookie.Token(r)
		if r.Header.Get("Authorization") != "" || token == "" {
			http.Error(w, "Sign in to the Dashboard first: the admin tools take its session alone.", http.StatusUnauthorized)
			return
		}
		switch err := sessions.Authenticate(r.Context(), token); {
		case err == nil:
			next.ServeHTTP(w, r)
		case errors.Is(err, service.ErrNoSession):
			http.Error(w, "Your Dashboard session has ended: sign in again.", http.StatusUnauthorized)
		default:
			log.Error("authenticate session", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
	})
}

// adminTool proxies to the Project's admin tool for engine, with its
// path unchanged (the tool serves under it), or shows the Starting page
// while it isn't answering yet.
func (h *handler) adminTool(engine domain.Engine) http.HandlerFunc {
	name := service.AdminToolName(engine)
	return func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		dial, err := h.deps.AdminTools.Open(r.Context(), project, engine)
		switch {
		case errors.Is(err, service.ErrToolStarting):
			starting(w, name)
			return
		case errors.Is(err, domain.ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		target := &url.URL{Scheme: "http", Host: "admin-tool"} // dial says where
		proxy := &httputil.ReverseProxy{
			// shortcut: a connection per request, none kept idle; pool them per tool if that bites.
			Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true},
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.SetXForwarded()
				pr.Out.Host = pr.In.Host
				// pgAdmin trusts these from its proxy; only Pantalan sets them.
				for _, k := range []string{"X-Script-Name", "X-Scheme", "X-Forwarded-Port", "X-Forwarded-Prefix"} {
					pr.Out.Header.Del(k)
				}
				withoutSessionCookie(pr.Out)
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				if r.Context().Err() != nil {
					return // the browser gave up on it, not the tool
				}
				// Not listening yet, or Docker restarted it on another port.
				h.deps.AdminTools.Forget(project, engine)
				starting(w, name)
			},
		}
		// A WebSocket (pgAdmin's query tool) outlives the session check
		// above: the proxy closes it once the session has ended, within
		// sessionRecheck, as a log stream does.
		ctx, cancel := h.streamContext(r)
		defer cancel()
		proxy.ServeHTTP(w, r.WithContext(ctx))
	}
}

// withoutSessionCookie removes the Dashboard's session cookie from r,
// keeping the tool's own cookies.
func withoutSessionCookie(r *http.Request) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != sessioncookie.Name {
			r.AddCookie(c)
		}
	}
}

// startingPage reloads itself every two seconds until the tool answers
// in its place.
const startingPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta http-equiv="refresh" content="2">
<title>Starting TOOL…</title></head>
<body><h1>Starting TOOL…</h1>
<p>This page switches to TOOL as soon as it answers. A first start can take about a minute.</p></body></html>
`

func starting(w http.ResponseWriter, tool string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "2")
	w.WriteHeader(http.StatusServiceUnavailable)
	io.WriteString(w, strings.ReplaceAll(startingPage, "TOOL", tool))
}
