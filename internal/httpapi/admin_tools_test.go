package httpapi_test

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/sessioncookie"
	"github.com/pantalan/pantalan/internal/testtotp"
)

// The admin tools: a Project's pgAdmin, served on the Dashboard's second
// port (the seam's tools server), behind the Admin's Dashboard session.
// The fake runtime hands out a recording server as pgAdmin's address.

// fakePgAdmin answers every request as pgAdmin would once it is up, and
// remembers the last request it was sent.
type fakePgAdmin struct {
	mu   sync.Mutex
	last *http.Request
}

// pgAdminAnswers has every container started from now on with a port
// reached at a fake pgAdmin, which it returns.
func (s *seam) pgAdminAnswers() *fakePgAdmin {
	s.t.Helper()
	pg := &fakePgAdmin{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pg.mu.Lock()
		pg.last = r.Clone(r.Context())
		pg.mu.Unlock()
		if r.Header.Get("Upgrade") == "websocket" {
			echo(w) // as pgAdmin's query tool's socket, in miniature
			return
		}
		io.WriteString(w, "tool at "+r.URL.Path)
	}))
	s.t.Cleanup(srv.Close)
	s.runtime.listenAt(srv.Listener.Addr().String())
	return pg
}

// lastRequest is the last request pgAdmin was sent.
func (pg *fakePgAdmin) lastRequest() *http.Request {
	pg.mu.Lock()
	defer pg.mu.Unlock()
	return pg.last
}

// pgAdminPath is where the Project's pgAdmin is served on the tools port.
func pgAdminPath(project string) string { return "/pgadmin/" + project + "/" }

// toolGet sends GET path to the admin tools' port.
func (s *seam) toolGet(path string, opts ...option) response {
	s.t.Helper()
	return s.doAt(s.tools.URL, http.MethodGet, path, "", opts...)
}

// openedPgAdmin waits up to 5s for the Project's pgAdmin to answer on the
// tools port, as the Starting page does, and returns its answer.
func (s *seam) openedPgAdmin(project string, opts ...option) response {
	s.t.Helper()
	return s.openedTool(pgAdminPath(project), opts...)
}

// openedTool waits up to 5s for the admin tool at path to answer on the
// tools port, as the Starting page does, and returns its answer.
func (s *seam) openedTool(path string, opts ...option) response {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.toolGet(path, opts...)
		if got.status == http.StatusOK {
			return got
		}
		if got.status != http.StatusServiceUnavailable || time.Now().After(deadline) {
			s.t.Fatalf("GET %s on the tools port = %d %q, want the Starting page, then the tool", path, got.status, got.body)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOpenPgAdminSendsTheBrowserToTheProjectsPgAdminOnTheToolsPort(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	id, _ := s.runningDatabase("main")

	got := s.get("/api/v1/databases/"+id+"/admin-tool", session)
	if want := s.tools.URL + pgAdminPath(s.project()); got.status != http.StatusSeeOther || got.header.Get("Location") != want {
		t.Errorf("GET admin-tool = %d, Location %q; want 303 to %s", got.status, got.header.Get("Location"), want)
	}
}

func TestOpenPgAdminIsRefusedWhileTheDatabaseIsNotRunning(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	id, _ := s.runningDatabase("main")
	s.databaseAction(id, "stop")

	if got := s.get("/api/v1/databases/"+id+"/admin-tool", session); got.status != http.StatusConflict {
		t.Errorf("GET admin-tool of a stopped Database = %d %q, want 409", got.status, got.body)
	}
}

func TestPgAdminShowsAStartingPageThenSwitchesToPgAdmin(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabase("main")

	first := s.toolGet(pgAdminPath(s.project()), session)
	if first.status != http.StatusServiceUnavailable || !strings.Contains(first.body, "Starting pgAdmin") || !strings.Contains(first.body, `http-equiv="refresh"`) {
		t.Fatalf("first GET of pgAdmin = %d %q, want 503 and a Starting page that reloads itself", first.status, first.body)
	}
	if got := s.openedPgAdmin(s.project(), session); got.body != "tool at "+pgAdminPath(s.project()) {
		t.Errorf("pgAdmin once up = %q, want pgAdmin's answer at the same path", got.body)
	}
}

func TestPgAdminNeedsTheAdminsDashboardSession(t *testing.T) {
	s := newSeam(t)
	token := s.signedIn()
	s.pgAdminAnswers()
	s.runningDatabase("main")
	s.openedPgAdmin(s.project(), withSession(token))
	path := pgAdminPath(s.project())

	for name, opts := range map[string][]option{
		"no credential":                 nil,
		"the Admin Token":               {withToken(adminToken)},
		"the Admin Token and a session": {withToken(adminToken), withSession(token)},
		"an unknown session":            {withSession("not-a-session")},
	} {
		if got := s.toolGet(path, opts...); got.status != http.StatusUnauthorized {
			t.Errorf("GET %s with %s = %d %q, want 401", path, name, got.status, got.body)
		}
	}

	if got := s.do(http.MethodDelete, "/api/v1/sessions/current", "", withSession(token), s.dashboardOrigin()); got.status != http.StatusNoContent {
		t.Fatalf("sign out = %d %q, want 204", got.status, got.body)
	}
	if got := s.toolGet(path, withSession(token)); got.status != http.StatusUnauthorized {
		t.Errorf("GET %s after signing out = %d %q, want 401", path, got.status, got.body)
	}
}

func TestPgAdminNeverSeesTheDashboardsCookieOrSpoofedProxyHeaders(t *testing.T) {
	s := newSeam(t)
	token := s.signedIn()
	pg := s.pgAdminAnswers()
	s.runningDatabase("main")
	s.openedPgAdmin(s.project(), withSession(token))

	s.toolGet(pgAdminPath(s.project())+"browser/", withHeader("Cookie", "pga4_session=abc"), withSession(token),
		withHeader("X-Script-Name", "/evil"), withHeader("X-Scheme", "http"), withHeader("X-Forwarded-Port", "1"))
	r := pg.lastRequest()
	if got := r.Header.Values("Cookie"); len(got) != 1 || got[0] != "pga4_session=abc" {
		t.Errorf("pgAdmin got Cookie %q, want only its own pga4_session=abc", got)
	}
	for _, h := range []string{"Authorization", "X-Script-Name", "X-Scheme", "X-Forwarded-Port"} {
		if v := r.Header.Get(h); v != "" {
			t.Errorf("pgAdmin got %s: %q, want none", h, v)
		}
	}
	if v := r.Header.Get("X-Forwarded-Proto"); v != "https" {
		t.Errorf("pgAdmin got X-Forwarded-Proto %q, want https", v)
	}
	if r.URL.Path != pgAdminPath(s.project())+"browser/" {
		t.Errorf("pgAdmin got path %q, want it unchanged", r.URL.Path)
	}
}

func TestAProjectWithoutAPostgreSQLDatabaseHasNoPgAdmin(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())

	if got := s.toolGet(pgAdminPath(s.project()), session); got.status != http.StatusNotFound {
		t.Errorf("GET pgAdmin of a Project with no Database = %d %q, want 404", got.status, got.body)
	}
	if got := s.toolGet("/", session); got.status != http.StatusNotFound {
		t.Errorf("GET / on the tools port = %d %q, want 404", got.status, got.body)
	}
}

func TestPgAdminAndTheDatabasesShareANetworkNoAppJoins(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	id, _ := s.runningDatabase("main")
	s.openedPgAdmin(s.project(), session)

	tools := "pantalan-" + s.project() + "-databases"
	db, _ := s.runtime.databaseContainer(id)
	if db.network != "pantalan-"+s.project() || db.alsoNetwork != tools || db.alias != "main" {
		t.Errorf("Database on %q and %q as %q, want the Project's network and %s, as main", db.network, db.alsoNetwork, db.alias, tools)
	}
	pg, ok := s.runtime.labelled("pantalan.pgadmin", s.project())
	if !ok || pg.network != tools || pg.alsoNetwork != "" || pg.port == 0 {
		t.Errorf("pgAdmin = %+v (found %v), want it on %s alone, its port published for the proxy", pg, ok, tools)
	}
}

func TestDeletingAProjectRemovesItsPgAdminAndItsDatabasesNetwork(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	id, _ := s.runningDatabase("main")
	s.openedPgAdmin(s.project(), session)

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE database = %d %q", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/projects/"+s.project(), "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE project = %d %q, want 204", got.status, got.body)
	}
	if _, ok := s.runtime.labelled("pantalan.pgadmin", s.project()); ok {
		t.Error("pgAdmin is still there after its Project was deleted")
	}
	for name := range s.runtime.networkList() {
		if strings.Contains(name, s.project()) {
			t.Errorf("network %s is still there after its Project was deleted", name)
		}
	}
}

// echo switches the request's connection to an upgraded one that sends
// back each line it gets.
func echo(w http.ResponseWriter) {
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	rw.Flush()
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		rw.WriteString(line)
		rw.Flush()
	}
}

func TestAuthenticatorRecoveryClosesAnOpenAdminToolsWebSocket(t *testing.T) {
	s := newSeam(t)
	password := s.adminPassword()
	codes := s.enroll("alice", password)
	token := s.signInAs(password)
	s.pgAdminAnswers()
	s.runningDatabase("main")
	s.openedPgAdmin(s.project(), withSession(token))

	conn, err := tls.Dial("tcp", s.tools.Listener.Addr().String(), s.tools.Client().Transport.(*http.Transport).TLSClientConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET %ssocket.io/ HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nCookie: %s\r\n\r\n",
		pgAdminPath(s.project()), s.tools.Listener.Addr(), (&http.Cookie{Name: sessioncookie.Name, Value: token}).String())
	in := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(in, nil); err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade through the tools port = %v, %v; want 101", resp, err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if fmt.Fprint(conn, "ping\n"); !strings.HasPrefix(readLine(in), "ping") {
		t.Fatal("the WebSocket didn't echo")
	}

	pending := s.pending("alice", password, "totp")
	authorized := s.authorize(pending, "recovery", codes[0])
	wantStatus(t, authorized, http.StatusOK)
	setup := decode[httpapi.AuthenticatorSetupResponse](t, authorized)
	verified := s.verify(setup.Challenge, testtotp.Code(t, setup.Secret, s.clock.Now()))
	wantStatus(t, verified, http.StatusOK)
	replacement := decode[httpapi.RecoveryCodesResponse](t, verified)
	wantStatus(t, s.confirm(replacement.Challenge, true), http.StatusNoContent)
	s.clock.advance(time.Minute)
	if _, err := in.ReadString('\n'); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("read a minute after replacement = %v, want the WebSocket closed", err)
	}
}

func readLine(r *bufio.Reader) string {
	line, _ := r.ReadString('\n')
	return line
}

func TestPgAdminUsesOneProjectEntryPointForDatabasesOnDifferentNodes(t *testing.T) {
	s := newSeam(t)
	session := withSession(s.signedIn())
	s.pgAdminAnswers()
	s.runningDatabase("local")
	node, _, _ := s.readyAppNode("node-b")
	s.appNodeID = node
	s.runningDatabase("remote")

	if got := s.openedPgAdmin(s.project(), session); got.body != "tool at "+pgAdminPath(s.project()) {
		t.Errorf("pgAdmin once up = %q, want the Project's tool", got.body)
	}
	if config := s.toolConfig("pantalan.pgadmin"); !strings.Contains(config, "local") || !strings.Contains(config, "remote") {
		t.Errorf("pgAdmin's server list does not include both Databases")
	}
}
