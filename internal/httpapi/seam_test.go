package httpapi_test

import (
	"context"
	"database/sql"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pantalan/pantalan/deploy"
	"github.com/pantalan/pantalan/internal/adminmfa"
	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/pantalan"
	"github.com/pantalan/pantalan/internal/proxy"
	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sessioncookie"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"github.com/pantalan/pantalan/internal/webhook"
)

// The HTTP seam: Pantalan as pantalan.Start wires it, its handlers served
// over TLS by httptest, on the real services and workers and a real
// SQLite store in a temp dir. Fakes stand in only at the edges
// (fakes_test.go). Tests drive it with HTTP requests and assert only on
// the status, headers and body of the response; the services and fakes
// are for setting a scene up.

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

	clock     *fakeClock
	mfaSecret string // what the test's authenticator app knows
	hasher    *fakeHasher
	hashWait  *fakeTimer // AdminService's wait for a hash slot
	// The services of the Pantalan running now, for setting a scene up.
	admins        *service.AdminService
	apps          *service.AppService
	notifications *service.NotificationService
	deployer      *service.Deployer
	certificates  *service.CertificateService
	nodes         *service.NodeService
	// internet is where the NotificationService's client sends to the
	// Notification Webhook, and notifyLog what the services log, from
	// warnings up.
	internet  *fakeInternet
	notifyLog *lockedBuffer
	// edges are what Pantalan runs on, and handler and toolsHandler the
	// handlers serving now: a simulated restart starts it again on the
	// same edges (restart).
	edges                 pantalan.Edges
	handler, toolsHandler atomic.Pointer[http.Handler]
	stop                  func() // stops Pantalan, and returns once it has stopped
	cancel                func() // stops Pantalan without waiting
	// Each tick runs its worker: the daily maintenance, the daily
	// Backups', the admin tools' idle and the Node status checks (see
	// tick). usageTicks record the Usage of the minute each names (see
	// usageMinute).
	// releaseTicks run the daily check for a newer Release.
	dailyTicks, backupTicks, idleTicks, nodeTicks, usageTicks, refreshTicks, releaseTicks chan time.Time

	upgradePollTicks        chan time.Time
	installationBackupTicks chan time.Time

	runtime *fakeRuntime
	// appNodes are the added App Nodes' Docker, by Node ID (appNode), and
	// appNodeAPIs and appNodeEvents what reads it for their containers'
	// Usage and Crashes (appNodeDocker, appNodeEventsOf).
	appNodes      map[string]*fakeRuntime
	appNodeAPIs   map[string]*fakeDocker
	appNodeEvents map[string]*fakeEvents
	appNodesMu    sync.Mutex
	builder       *fakeBuilder
	// nodeBuilder builds on the Build Node, through the socket Pantalan
	// serves its Docker on.
	nodeBuilder *fakeBuilder
	// pinned are the Build Node's containers pinned in Pantalan's code.
	pinned *fakePinned
	router *fakeRouter
	// proxy is the real proxy, in memory, when the seam runs on it
	// (withProxy) instead of router.
	proxy  *proxy.Proxy
	certs  *fakeCertificates
	health *fakeHealth
	// timedSettle makes the settle period of a Deployment of an App with
	// no serving Domain run on clock; while false, it passes at once.
	timedSettle bool
	scheduler   *fakeScheduler
	host        *fakeHost
	publicIP    *fakePublicIP
	docker      *fakeDocker
	events      *fakeEvents
	github      *fakeGitHub
	cloudflare  *fakeCloudflare
	source      *fakeSource
	upgrader    *fakeUpgradeRunner
	// ufw is the first Node's.
	ufw *fakeUFW
	// ssh reaches the servers Pantalan adds as Nodes.
	ssh *fakeSSH
	// ownBinary is Pantalan's own binary.
	ownBinary     *fakeOwnBinary
	dataDir       string // the Deployer's: Deployment Logs and build checkouts
	storeDir      string // the SQLite file's
	backupDir     string // where the DatabaseService keeps Backups
	registryRelay string
	// store is the services' own, for a scene no service can set up in
	// one step (records gone behind a running Deployment's back).
	store *sqlite.Store
	// deploymentReads is the store the services run on, counting their
	// reads of Deployments.
	deploymentReads *countedDeployments
	// projectID is the Project createApp puts Apps in (see project).
	projectID string
	appNodeID string
}

// The built frontend the seam's Dashboard serves: what `vite build`
// writes to web/dist, in miniature. go test runs without Node, so the
// real web/dist holds only its placeholder.
const (
	indexHTML = `<!doctype html><html><head><script type="module" crossorigin src="/assets/index-B1x2y3z4.js"></script>` +
		`<link rel="stylesheet" crossorigin href="/assets/index-C5d6e7f8.css"></head><body><div id="root"></div></body></html>`
	bundleJS  = `console.log("the Dashboard");`
	bundleCSS = `body{margin:0}`
	// The JS's brotli copy: the server sends it as it is, so any bytes do.
	bundleJSBrotli = "\x1b\x1d\x00brotli of the Dashboard"
)

func builtFrontend() fs.FS {
	return fstest.MapFS{
		".gitkeep":                    {Data: []byte("placeholder\n")},
		"index.html":                  {Data: []byte(indexHTML)},
		"assets/index-B1x2y3z4.js":    {Data: []byte(bundleJS)},
		"assets/index-B1x2y3z4.js.br": {Data: []byte(bundleJSBrotli)},
		"assets/index-C5d6e7f8.css":   {Data: []byte(bundleCSS)},
	}
}

// seamOption changes the scene before the handler is built.
type seamOption func(*seamConfig)

type seamConfig struct {
	frontend        fs.FS  // the Dashboard's built SPA
	webhookSecret   string // the Node's PANTALAN_WEBHOOK_SECRET
	noHTTPS         error  // why the HTTPS listener isn't up; nil when it is
	proxy           bool   // run on the real proxy, not the fake router
	version         string // the running binary's version
	noUpgradeUnit   bool   // an install without the root runner's units
	backupUpload    service.BackupUploader
	catalogReleases service.CatalogReleases

	installationBackupCapture func(*seam) service.InstallationBackupCapture
	// noFirewallHelper is an install without the Firewall's root helper.
	noFirewallHelper bool
	sshProtection    service.SSHProtection
	sshStatus        service.SSHSignIn
	buildLimit       time.Duration // how long a Deployment may build; 0 is an hour
	privateSocket    func(*service.PrivateApps) error
	privateRelays    func(node, project string, desired []service.PrivateRelay)
	registry         string // the Build Node's registry address on its loopback
}

// withBuildLimit fails a Deployment still building after limit.
func withBuildLimit(limit time.Duration) seamOption {
	return func(c *seamConfig) { c.buildLimit = limit }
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

// withProxy runs the Node on the real proxy, in memory, with no
// Certificates, instead of the fake router: requests go through it with
// throughProxy. A restart puts the fake router back.
func withProxy() seamOption {
	return func(c *seamConfig) { c.proxy = true }
}

// withVersion runs Pantalan as a binary of version v ("(devel)" for a
// development build) instead of pantalanVersion.
func withVersion(v string) seamOption {
	return func(c *seamConfig) { c.version = v }
}

func withBuildNodeRegistry(registry string) seamOption {
	return func(c *seamConfig) { c.registry = registry }
}

// withoutUpgradeUnit runs Pantalan as installed before the installer set
// up the root runner's units.
func withoutUpgradeUnit() seamOption {
	return func(c *seamConfig) { c.noUpgradeUnit = true }
}

func (s *seam) execStoreSQL() func(string) {
	s.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.storeDir, sqlite.FileName))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		if err := db.Close(); err != nil {
			s.t.Error(err)
		}
	})
	return func(statement string) {
		s.t.Helper()
		if _, err := db.ExecContext(s.t.Context(), statement); err != nil {
			s.t.Fatal(err)
		}
	}
}

// nodeWebhookSecret is the Node's webhook secret unless a test sets another.
const nodeWebhookSecret = "test-secret"

func newSeam(t *testing.T, opts ...seamOption) *seam {
	t.Helper()
	cfg := seamConfig{frontend: builtFrontend(), webhookSecret: nodeWebhookSecret, version: pantalanVersion}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.registry == "" {
		cfg.registry = fakeRegistry(t)
	}
	storeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(storeDir, sqlite.FileName), migratedStore(t), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(t.Context(), storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	s := &seam{
		t:            t,
		clock:        newFakeClock(),
		hasher:       &fakeHasher{},
		hashWait:     newFakeTimer(),
		runtime:      newFakeRuntime(),
		dataDir:      t.TempDir(),
		storeDir:     storeDir,
		backupDir:    t.TempDir(),
		router:       newFakeRouter(),
		certs:        newFakeCertificates(t),
		health:       &fakeHealth{},
		scheduler:    &fakeScheduler{},
		host:         &fakeHost{},
		publicIP:     &fakePublicIP{},
		ufw:          newFakeUFW(),
		events:       &fakeEvents{},
		github:       newFakeGitHub(),
		cloudflare:   newFakeCloudflare(),
		source:       newFakeSource(),
		store:        store,
		dailyTicks:   make(chan time.Time),
		backupTicks:  make(chan time.Time),
		idleTicks:    make(chan time.Time),
		nodeTicks:    make(chan time.Time),
		usageTicks:   make(chan time.Time),
		refreshTicks: make(chan time.Time),
		releaseTicks: make(chan time.Time),
		stop:         func() {},
		cancel:       func() {},
	}
	t.Cleanup(func() { s.store.Close() })
	s.deploymentReads = &countedDeployments{Store: store}
	s.upgrader = &fakeUpgradeRunner{available: !cfg.noUpgradeUnit, now: s.clock.Now}
	s.upgradePollTicks = make(chan time.Time)
	s.ssh = newFakeSSH(s)
	s.ownBinary = &fakeOwnBinary{content: fakeBinary}
	s.builder = &fakeBuilder{docker: s.runtime}
	buildNodeSocket := filepath.Join(shortDir(t), "build-node", "docker.sock")
	s.nodeBuilder = &fakeBuilder{docker: s.runtime, via: buildNodeSocket}
	s.pinned = &fakePinned{}
	s.docker = &fakeDocker{clock: s.clock}
	s.cloudflare.now = s.clock.Now
	// Docker reports each container Pantalan stops or removes as it dies.
	s.runtime.onDie = func(id string, attrs map[string]string) {
		s.events.send(dockerEvent("die", id, attrs, s.clock.Now()))
	}
	s.internet, s.notifyLog = newFakeInternet(t), &lockedBuffer{}
	// The admin tools' port: its address is part of the Dashboard's
	// answers, so it is known before either serves.
	s.tools = httptest.NewUnstartedServer(nil)
	s.edges = pantalan.Edges{
		Store:                  s.deploymentReads,
		Source:                 s.source,
		Builders:               map[domain.BuildType]service.Builder{domain.BuildDockerfile: s.builder, domain.BuildRailpack: s.builder},
		BuildNodeBuilders:      map[domain.BuildType]service.Builder{domain.BuildDockerfile: s.nodeBuilder, domain.BuildRailpack: s.nodeBuilder},
		BuildNodeSocket:        buildNodeSocket,
		PinnedContainers:       s.pinned,
		BuildNodeRegistry:      cfg.registry,
		BuildNodeRegistryRelay: "127.0.0.1:0",
		Runtime:                s.runtime,
		Health:                 s.health,
		Router:                 s.router,
		Certificates:           s.certs,
		GitHub:                 s.github,
		Releases:               s.github,
		CatalogReleases:        cfg.catalogReleases,
		Cloudflare:             s.cloudflare,
		UpgradeRunner:          s.upgrader,
		Firewall:               firstNodeFirewall(t, s.ufw, s.docker, !cfg.noFirewallHelper),
		SSHProtection:          cfg.sshProtection,
		SSHStatus:              cfg.sshStatus,
		Webhook:                webhook.Sender{Client: s.internet.client(webhookTimeout)},
		Hasher:                 s.hasher,
		AdminSeeds:             adminmfa.Key{Dir: s.dataDir},
		Containers:             s.runtime,
		Docker:                 s.docker,
		LocalImages:            s.docker,
		LinkedImages:           docker.OpenLinkedImageDocker,
		PublicIP:               s.publicIP,
		NodeStatus:             &nodeinfo.StatusReader{Host: s.host, Docker: s.docker, Now: s.clock.Now},
		Usage:                  nodeinfo.UsageReader{Docker: s.docker, Host: s.host},
		Queue:                  s.scheduler,
		Sampler:                s.host,
		Events:                 s.events,
		Log:                    slog.New(slog.NewTextHandler(s.notifyLog, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Now:                    s.clock.Now,
		DataDir:                s.dataDir,
		BackupDir:              s.backupDir,
		BackupUpload:           cfg.backupUpload,
		Files:                  cfg.frontend,
		Hostname:               "node",
		AdminToken:             func() string { return adminToken },
		WebhookSecret:          cfg.webhookSecret,
		AdminToolsPort:         strconv.Itoa(s.tools.Listener.Addr().(*net.TCPAddr).Port),
		NoHTTPS:                cfg.noHTTPS,
		SSH:                    s.ssh,
		Version:                cfg.version,
		Binary:                 s.ownBinary.open,
		PrepareNode:            deploy.PrepareNode,
		NodeAgents: func(nodes *service.NodeService, private *service.PrivateApps, stopping <-chan struct{}) http.Handler {
			e := nodelink.Endpoint{Nodes: nodes, Stopping: stopping, Log: slog.New(slog.NewTextHandler(s.notifyLog, &slog.HandlerOptions{Level: slog.LevelWarn}))}
			if private != nil {
				e.Private = private.Dial
			}
			return e
		},
		DashboardKey:     func() string { return dashtls.KeyPin(s.srv.Certificate()) },
		DashboardPort:    "8443",
		DailyTicks:       s.dailyTicks,
		BackupTicks:      s.backupTicks,
		IdleTicks:        s.idleTicks,
		NodeTicks:        s.nodeTicks,
		UsageTicks:       s.usageTicks,
		RefreshTicks:     s.refreshTicks,
		ReleaseTicks:     s.releaseTicks,
		UpgradePollTicks: s.upgradePollTicks,
		After:            s.clock.After,
		SettleAfter:      s.settleAfter,
		BuildLimit:       cfg.buildLimit,
		HashAfter:        s.hashWait.After,
	}
	if cfg.installationBackupCapture != nil {
		s.installationBackupTicks = make(chan time.Time)
		s.edges.InstallationBackupTicks = s.installationBackupTicks
		s.edges.InstallationBackupCapture = cfg.installationBackupCapture(s)
		s.edges.InstallationBackupVerifier = installationArtifactState
	}
	privateRelaysOn := func(node string) func(context.Context, string, []service.PrivateRelay) error {
		if cfg.privateSocket == nil {
			return nil
		}
		return func(_ context.Context, project string, desired []service.PrivateRelay) error {
			if cfg.privateRelays != nil {
				cfg.privateRelays(node, project, desired)
			}
			return nil
		}
	}
	s.edges.PrivateRelays, s.edges.PrivateSocket = privateRelaysOn(domain.FirstNodeID), cfg.privateSocket
	s.edges.AppNodeSockets = shortDir(t)
	s.edges.AppNodeDocker = func(id, socket string) pantalan.AppNodeDocker {
		r := s.appNode(id)
		r.mu.Lock()
		r.via = socket
		r.mu.Unlock()
		return pantalan.AppNodeDocker{Runtime: r, Containers: r, Usage: nodeinfo.UsageReader{Docker: s.appNodeDocker(id)}, Events: s.appNodeEventsOf(id), PrivateRelays: privateRelaysOn(id)}
	}
	if cfg.proxy {
		s.proxy = proxy.New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		s.edges.Router = s.proxy
	}
	t.Cleanup(func() { s.stop() }) // before the store closes
	s.start()
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }))
	t.Cleanup(s.srv.Close)
	s.tools.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.toolsHandler.Load()).ServeHTTP(w, r) })
	s.tools.StartTLS()
	t.Cleanup(s.tools.Close)
	s.client = s.srv.Client()
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s
}

// inProcessGET keeps the handler in the test's virtual-time bubble.
func (s *seam) inProcessGET(ctx context.Context, path string) response {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+adminToken)
	(*s.handler.Load()).ServeHTTP(w, r)
	return response{status: w.Code, body: w.Body.String()}
}

// appNode is the Docker of the added App Node with ID id: a fakeRuntime
// that runs each container through the socket Pantalan serves that
// Node's Docker on, so through its Node agent's link.
func (s *seam) appNode(id string) *fakeRuntime {
	s.appNodesMu.Lock()
	defer s.appNodesMu.Unlock()
	if s.appNodes == nil {
		s.appNodes = map[string]*fakeRuntime{}
	}
	r, ok := s.appNodes[id]
	if !ok {
		r = newFakeRuntime()
		// Its Docker reports each container Pantalan stops or removes as
		// it dies, as the first Node's does.
		r.onDie = func(ctr string, attrs map[string]string) {
			s.appNodeEventsOf(id).send(dockerEvent("die", ctr, attrs, s.clock.Now()))
		}
		s.appNodes[id] = r
	}
	return r
}

// appNodeDocker is the Engine API of the added App Node with ID id, as
// its containers' Usage is read from.
func (s *seam) appNodeDocker(id string) *fakeDocker {
	s.appNodesMu.Lock()
	defer s.appNodesMu.Unlock()
	if s.appNodeAPIs == nil {
		s.appNodeAPIs = map[string]*fakeDocker{}
	}
	d, ok := s.appNodeAPIs[id]
	if !ok {
		d = &fakeDocker{clock: s.clock}
		s.appNodeAPIs[id] = d
	}
	return d
}

// appNodeEventsOf is the event stream of the added App Node with ID id's
// Docker.
func (s *seam) appNodeEventsOf(id string) *fakeEvents {
	s.appNodesMu.Lock()
	defer s.appNodesMu.Unlock()
	if s.appNodeEvents == nil {
		s.appNodeEvents = map[string]*fakeEvents{}
	}
	e, ok := s.appNodeEvents[id]
	if !ok {
		e = &fakeEvents{}
		s.appNodeEvents[id] = e
	}
	return e
}

// start starts Pantalan on s.edges and serves its handlers. It returns
// once the workers' checks at the start have ended, so they see none of
// the scene a test sets up after, and both out-of-memory watches watch,
// so a kill after it is heard.
func (s *seam) start() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(s.t.Context())
	running, err := pantalan.Start(ctx, s.edges)
	if err != nil {
		cancel()
		s.t.Fatalf("start: %v", err)
	}
	s.stop, s.cancel = func() { cancel(); running.Wait() }, cancel
	s.registryRelay = running.BuildNodeRegistryRelay
	s.admins, s.apps, s.notifications, s.deployer, s.certificates, s.nodes = running.Admins, running.Apps, running.Notifications, running.Deployer, running.Certificates, running.Nodes
	handler, tools := running.Handler(), running.AdminToolsHandler()
	s.handler.Store(&handler)
	s.toolsHandler.Store(&tools)
	if s.edges.RecoveryMode {
		return
	}
	// Each takes a tick only once its check at the start has ended.
	for _, ticks := range []chan time.Time{s.backupTicks, s.idleTicks, s.nodeTicks} {
		ticks <- time.Time{}
	}
	for !s.runtime.watchingOutOfMemory(domain.AppLabel) || !s.runtime.watchingOutOfMemory(domain.DatabaseLabel) {
		time.Sleep(time.Millisecond)
	}
}

// restart simulates a restart of Pantalan: it stops, and starts again on
// the same store, runtime, certificate files and clock, its handlers
// served on the same servers. The proxy's route table is in memory, so
// it starts empty.
func (s *seam) restart() {
	s.t.Helper()
	s.stop()
	s.startAfterRestart()
}

func (s *seam) restartWithReopenedStore() {
	s.t.Helper()
	s.stop()
	if err := s.store.Close(); err != nil {
		s.t.Fatal(err)
	}
	store, err := sqlite.Open(s.t.Context(), s.storeDir)
	if err != nil {
		s.t.Fatal(err)
	}
	s.store = store
	// A new wrapper: a Node connection's work can outlive the stopped server
	// for a moment, and still reads through the old one.
	s.deploymentReads = &countedDeployments{Store: store}
	s.edges.Store = s.deploymentReads
	s.startAfterRestart()
}

func (s *seam) startAfterRestart() {
	s.t.Helper()
	if s.proxy != nil {
		s.proxy = proxy.New(slog.New(slog.DiscardHandler), func(string) bool { return false })
		s.edges.Router = s.proxy
	} else {
		s.router = newFakeRouter()
		s.edges.Router = s.router
	}
	s.start()
}

// killAndRestart simulates Pantalan killed and started again: the one
// before is stopped but not waited for, so what it would wait for, such
// as a scheduled Backup's dump, is cut off as a kill cuts it off. It is
// waited for when the test ends.
func (s *seam) killAndRestart() {
	s.t.Helper()
	s.cancel()
	s.t.Cleanup(s.stop)
	for s.runtime.watchingOutOfMemory(domain.AppLabel) || s.runtime.watchingOutOfMemory(domain.DatabaseLabel) {
		time.Sleep(time.Millisecond)
	}
	s.start()
}

// tick sends a tick to a worker, and returns once the check it runs has
// ended: ticks are taken only between checks, so a second one waits for
// the first to end.
func tick(ticks chan<- time.Time) {
	ticks <- time.Unix(1, 0)
	ticks <- time.Time{}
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
	return s.signInAs(s.adminPassword())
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

// migratedStore is an empty store's file with the schema current, which
// each seam starts from a copy of: running every migration for every test
// took over half of this package's time under the race detector.
func migratedStore(t *testing.T) []byte {
	t.Helper()
	content, err := migrateOnce()
	if err != nil {
		t.Fatalf("migrate the store the seams start from: %v", err)
	}
	return content
}

var migrateOnce = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "pantalan-seam-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	store, err := sqlite.Open(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	// Closing it moves the WAL into the file.
	if err := store.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, sqlite.FileName))
})
