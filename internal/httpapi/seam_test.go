package httpapi_test

import (
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/pantalan/pantalan/internal/dashboard"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sessioncookie"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// The HTTP seam: httpapi.NewHandler with the Dashboard mounted, served
// over TLS by httptest, on the real services and a real SQLite store in a
// temp dir. Fakes stand in only at the edges (fakes_test.go). Tests drive
// it with HTTP requests and assert only on the status, headers and body
// of the response; the services and fakes are for setting a scene up.

// adminToken is the Admin Token the seam's handler is configured with.
const adminToken = "test-token"

type seam struct {
	t   *testing.T
	srv *httptest.Server
	// tools is the Dashboard's second port, serving the admin tools.
	tools *httptest.Server
	// client follows no redirects and keeps no cookies, so a test sees
	// every 303 and sends exactly the credentials it means to.
	client *http.Client

	clock    *fakeClock
	hasher   *fakeHasher
	hashWait *fakeTimer // AdminService's wait for a hash slot
	admins   *service.AdminService
	apps     *service.AppService
	// adminTools runs the Projects' admin tools.
	adminTools *service.AdminToolService
	// notifications is the services' NotificationService (see
	// restartNotifications).
	notifications *service.NotificationService
	// internet is where the NotificationService's client sends to the
	// Notification Webhook, and notifyLog what it logs.
	internet  *fakeInternet
	notifyLog *lockedBuffer
	// databases is the handler's DatabaseService (see restartDatabases).
	databases *service.DatabaseService
	// deps are what the handlers are built from, and handler and
	// toolsHandler the ones serving now: a simulated restart builds them
	// again around its new services (serve).
	deps                  httpapi.Deps
	handler, toolsHandler atomic.Pointer[http.Handler]

	deployer *service.Deployer
	runtime  *fakeRuntime
	builder  *fakeBuilder
	router   *fakeRouter
	certs    *fakeCertificates
	// certificates is the services' Certificate status, for a simulated
	// restart (see restartCertificates).
	certificates *service.CertificateService
	noHTTPS      error // see withoutHTTPS
	health       *fakeHealth
	// timedSettle makes the settle period of a Deployment of an App with
	// no serving Domain run on clock; while false, it passes at once.
	timedSettle bool
	scheduler   *fakeScheduler
	host        *fakeHost
	publicIP    *fakePublicIP
	docker      *fakeDocker
	events      *fakeEvents
	github      *fakeGitHub
	source      *fakeSource
	stopping    chan struct{} // close it to shut the service down
	dataDir     string        // the Deployer's: Deployment Logs and build checkouts
	backupDir   string        // where the DatabaseService keeps Backups
	// store is the services' own, for a scene no service can set up in
	// one step (records gone behind a running Deployment's back).
	store *sqlite.Store
	// deploymentReads counts the Deployer's reads of Deployments.
	deploymentReads *countedDeployments
	// projectID is the Project createApp puts Apps in (see project).
	projectID string
}

// The built frontend the seam's Dashboard serves: what `vite build`
// writes to web/dist, in miniature. go test runs without Node, so the
// real web/dist holds only its placeholder.
const (
	indexHTML = `<!doctype html><html><head><script type="module" crossorigin src="/assets/index-B1x2y3z4.js"></script>` +
		`<link rel="stylesheet" crossorigin href="/assets/index-C5d6e7f8.css"></head><body><div id="root"></div></body></html>`
	bundleJS  = `console.log("the Dashboard");`
	bundleCSS = `body{margin:0}`
)

func builtFrontend() fs.FS {
	return fstest.MapFS{
		".gitkeep":                  {Data: []byte("placeholder\n")},
		"index.html":                {Data: []byte(indexHTML)},
		"assets/index-B1x2y3z4.js":  {Data: []byte(bundleJS)},
		"assets/index-C5d6e7f8.css": {Data: []byte(bundleCSS)},
	}
}

// seamOption changes the scene before the handler is built.
type seamOption func(*seamConfig)

type seamConfig struct {
	frontend      fs.FS  // the Dashboard's built SPA
	webhookSecret string // the Node's PANTALAN_WEBHOOK_SECRET
	noHTTPS       error  // why the HTTPS listener isn't up; nil when it is
}

// withFrontend serves files as the built SPA instead of builtFrontend.
func withFrontend(files fs.FS) seamOption {
	return func(c *seamConfig) { c.frontend = files }
}

// withNodeWebhookSecret configures the Node's webhook secret ("" for
// none) instead of nodeWebhookSecret.
func withNodeWebhookSecret(secret string) seamOption {
	return func(c *seamConfig) { c.webhookSecret = secret }
}

// withoutHTTPS runs the Node with its HTTPS listener down, for err.
func withoutHTTPS(err error) seamOption {
	return func(c *seamConfig) { c.noHTTPS = err }
}

// nodeWebhookSecret is the Node's webhook secret unless a test sets another.
const nodeWebhookSecret = "test-secret"

func newSeam(t *testing.T, opts ...seamOption) *seam {
	t.Helper()
	cfg := seamConfig{frontend: builtFrontend(), webhookSecret: nodeWebhookSecret}
	for _, opt := range opts {
		opt(&cfg)
	}
	store, err := sqlite.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	log := slog.New(slog.DiscardHandler)

	s := &seam{
		t:         t,
		clock:     newFakeClock(),
		hasher:    &fakeHasher{},
		hashWait:  newFakeTimer(),
		runtime:   newFakeRuntime(),
		dataDir:   t.TempDir(),
		router:    newFakeRouter(),
		certs:     newFakeCertificates(t),
		health:    &fakeHealth{},
		scheduler: &fakeScheduler{},
		host:      &fakeHost{},
		publicIP:  &fakePublicIP{},
		events:    &fakeEvents{},
		github:    newFakeGitHub(),
		source:    newFakeSource(),
		stopping:  make(chan struct{}),
		store:     store,
	}
	s.deploymentReads = &countedDeployments{Store: store}
	s.builder = &fakeBuilder{docker: s.runtime}
	s.docker = &fakeDocker{clock: s.clock}
	s.admins = service.NewAdminService(service.AdminDeps{
		Credentials: store,
		Hasher:      s.hasher,
		Now:         s.clock.Now,
		After:       s.hashWait.After,
	})
	github := service.NewGitHubService(service.GitHubDeps{
		Connections: store,
		GitHub:      s.github,
		Hostname:    "node",
		Now:         s.clock.Now,
	})
	s.internet, s.notifyLog = newFakeInternet(t), &lockedBuffer{}
	s.notifications = service.NewNotificationService(s.notificationDeps())
	s.certificates = service.NewCertificateService(service.CertificateDeps{Apps: store, Certificates: s.certs, Log: log, Now: s.clock.Now, After: s.clock.After, NoHTTPS: cfg.noHTTPS, Projects: store, Notifications: s.notifications})
	s.noHTTPS = cfg.noHTTPS
	s.deployer = service.NewDeployer(service.DeployerDeps{
		Apps:          store,
		Deployments:   s.deploymentReads,
		Source:        s.source,
		GitHub:        github,
		Builders:      map[domain.BuildType]service.Builder{domain.BuildDockerfile: s.builder, domain.BuildRailpack: s.builder},
		Runtime:       s.runtime,
		Health:        s.health,
		Router:        s.router,
		Certificates:  s.certificates,
		Scheduler:     s.scheduler,
		Projects:      store,
		Notifications: s.notifications,
		DataDir:       s.dataDir,
		Log:           log,
		After:         s.settleAfter,
	})
	s.apps = service.NewAppService(store, store, s.deployer, s.certificates, s.runtime.NodeTotals)
	s.backupDir = t.TempDir()
	s.adminTools = service.NewAdminToolService(service.AdminToolDeps{Databases: store, Runtime: s.runtime, Log: log, Now: s.clock.Now})
	s.databases = service.NewDatabaseService(service.DatabaseDeps{Databases: store, Apps: store, Runtime: s.runtime, Containers: s.runtime, AdminTools: s.adminTools, BackupDir: s.backupDir, Projects: store, Notifications: s.notifications, Log: log, Now: s.clock.Now, After: s.clock.After})
	dash := dashboard.New(dashboard.Deps{
		Sessions: s.admins,
		Files:    cfg.frontend,
		Log:      log,
	})
	// The admin tools' port: its address is part of the Dashboard's
	// answers, so it is known before either serves.
	s.tools = httptest.NewUnstartedServer(nil)
	deps := httpapi.Deps{
		Apps:           s.apps,
		Projects:       service.NewProjectService(store, store, store, s.runtime),
		Databases:      s.databases,
		GitHub:         github,
		Notifications:  s.notifications,
		Deployer:       s.deployer,
		AppLogs:        service.NewAppLogs(service.AppLogDeps{Apps: store, Deployments: store, Containers: s.runtime}),
		Sessions:       s.admins,
		Hostname:       "node",
		Host:           s.host,
		PublicIP:       s.publicIP,
		Docker:         s.docker,
		Events:         s.events,
		Now:            s.clock.Now,
		After:          s.clock.After,
		Stopping:       s.stopping,
		AdminToken:     adminToken,
		WebhookSecret:  cfg.webhookSecret,
		Dashboard:      dash,
		AdminTools:     s.adminTools,
		AdminToolsPort: strconv.Itoa(s.tools.Listener.Addr().(*net.TCPAddr).Port),
		Log:            log,
	}
	s.deps = deps
	s.serve()
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }))
	t.Cleanup(s.srv.Close)
	s.tools.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.toolsHandler.Load()).ServeHTTP(w, r) })
	s.tools.StartTLS()
	t.Cleanup(s.tools.Close)
	s.client = s.srv.Client()
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s
}

// restartCertificates simulates a restart of what holds the Domains'
// Certificate status: a new CertificateService, on the same store and the
// same certificate files, recovers, and the handler's AppService reads it.
// The Deployer keeps the one before, so delete no App after it.
func (s *seam) restartCertificates() {
	s.t.Helper()
	s.certificates = service.NewCertificateService(service.CertificateDeps{Apps: s.store, Certificates: s.certs, Log: slog.New(slog.DiscardHandler), Now: s.clock.Now, After: s.clock.After, NoHTTPS: s.noHTTPS, Projects: s.store, Notifications: s.notifications})
	if err := s.certificates.Recover(s.t.Context()); err != nil {
		s.t.Fatalf("recover certificates: %v", err)
	}
	*s.apps = *service.NewAppService(s.store, s.store, s.deployer, s.certificates, s.runtime.NodeTotals)
}

// serve builds the handlers from s.deps and serves them.
func (s *seam) serve() {
	handler, tools := httpapi.NewHandler(s.deps), httpapi.NewAdminToolsHandler(s.deps)
	s.handler.Store(&handler)
	s.toolsHandler.Store(&tools)
}

// restartDatabases simulates a restart of what runs the Databases: a new
// DatabaseService, on the same store and runtime, recovers, and the
// handlers serve it. The one before runs on, as nothing a test can see.
func (s *seam) restartDatabases() {
	s.t.Helper()
	s.databases = service.NewDatabaseService(service.DatabaseDeps{Databases: s.store, Apps: s.store, Runtime: s.runtime, Containers: s.runtime, AdminTools: s.adminTools, BackupDir: s.backupDir, Projects: s.store, Notifications: s.notifications, Log: slog.New(slog.DiscardHandler), Now: s.clock.Now, After: s.clock.After})
	if err := s.databases.Recover(s.t.Context()); err != nil {
		s.t.Fatalf("recover databases: %v", err)
	}
	s.deps.Databases = s.databases
	s.serve()
}

// restartAdminTools simulates a restart of what runs the admin tools: a
// new AdminToolService, on the same store and runtime, which the
// handlers serve. The DatabaseService still tells the one before of
// changes, so change no Database after it.
func (s *seam) restartAdminTools() {
	s.adminTools = service.NewAdminToolService(service.AdminToolDeps{Databases: s.store, Runtime: s.runtime, Log: slog.New(slog.DiscardHandler), Now: s.clock.Now})
	s.deps.AdminTools = s.adminTools
	s.serve()
}

// response is what a test may look at: status, headers and body.
type response struct {
	status int
	header http.Header
	body   string
}

// option changes a request before it is sent: a credential or a header.
type option func(*http.Request)

// withToken sends token as the bearer credential.
func withToken(token string) option {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// withSession sends token as the session cookie, as the browser does.
func withSession(token string) option {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessioncookie.Name, Value: token}) }
}

func withHeader(name, value string) option {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

// withQuery adds name=value to the request's query string.
func withQuery(name, value string) option {
	return func(r *http.Request) {
		q := r.URL.Query()
		q.Add(name, value)
		r.URL.RawQuery = q.Encode()
	}
}

// do sends method path with body (JSON when it isn't empty) and reads the
// whole response.
func (s *seam) do(method, path, body string, opts ...option) response {
	s.t.Helper()
	return s.doAt(s.srv.URL, method, path, body, opts...)
}

// doAt is do on the server at base: the Dashboard's, or the tools'.
func (s *seam) doAt(base, method, path, body string, opts ...option) response {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), method, base+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, opt := range opts {
		opt(req)
	}
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	return response{status: res.StatusCode, header: res.Header, body: string(data)}
}

func (s *seam) get(path string, opts ...option) response {
	s.t.Helper()
	return s.do(http.MethodGet, path, "", opts...)
}

// adminPassword creates the Admin "alice", as `pantalan admin create`
// does, and returns the generated password.
func (s *seam) adminPassword() string {
	s.t.Helper()
	_, pw, err := s.admins.Create(s.t.Context(), "alice")
	if err != nil {
		s.t.Fatalf("create admin: %v", err)
	}
	return pw
}

// signedIn creates the Admin, signs them in and returns the session
// token a browser would hold in its cookie.
func (s *seam) signedIn() string {
	s.t.Helper()
	token, err := s.admins.SignIn(s.t.Context(), "alice", s.adminPassword())
	if err != nil {
		s.t.Fatalf("sign in: %v", err)
	}
	return token
}

// runQueued runs every Deployment queued so far to its end, as the
// queue's workers would.
func (s *seam) runQueued() {
	s.t.Helper()
	for _, id := range s.scheduler.take() {
		_ = s.deployer.Run(s.t.Context(), id) // a failed Deployment is stored as failed
	}
}

// runQueuedInBackground is runQueued on its own goroutine, for a test
// that watches a Deployment while it runs; done closes when it's over.
func (s *seam) runQueuedInBackground() (done <-chan struct{}) {
	ids := s.scheduler.take()
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		for _, id := range ids {
			_ = s.deployer.Run(s.t.Context(), id)
		}
	}()
	// Before the store closes: cleanups run last registered first.
	s.t.Cleanup(func() { <-ch })
	return ch
}
