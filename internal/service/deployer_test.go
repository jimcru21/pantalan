package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestDeploySwitchesTrafficAndRetiresPrevious(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "web")

	first, err := h.deploy(app.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	second, err := h.deploy(app.ID)
	if err != nil {
		t.Fatalf("second deploy: %v", err)
	}

	if second.Status != domain.DeploymentLive {
		t.Errorf("second status = %s, want live", second.Status)
	}
	if got := h.router.routes[app.Name+".example.test"]; got != second.Upstream {
		t.Errorf("route = %q, want %q", got, second.Upstream)
	}
	if got := h.get(t, first.ID).Status; got != domain.DeploymentSuperseded {
		t.Errorf("first status = %s, want superseded", got)
	}
	if !slices.Contains(h.runtime.removed, first.ContainerID) {
		t.Errorf("first container %s was not removed (removed: %v)", first.ContainerID, h.runtime.removed)
	}
}

func TestFailedHealthCheckKeepsCurrentDeploymentLive(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "web")

	first, err := h.deploy(app.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	h.health.unhealthy["127.0.0.1:9002"] = true // the second container's upstream

	second, err := h.deploy(app.ID)
	if err == nil {
		t.Fatal("second deploy succeeded, want health check failure")
	}

	if second.Status != domain.DeploymentFailed {
		t.Errorf("second status = %s, want failed", second.Status)
	}
	if got := h.router.routes[app.Name+".example.test"]; got != first.Upstream {
		t.Errorf("route = %q, want it to stay on %q", got, first.Upstream)
	}
	if got := h.get(t, first.ID).Status; got != domain.DeploymentLive {
		t.Errorf("first status = %s, want live", got)
	}
	if !slices.Contains(h.runtime.removed, second.ContainerID) {
		t.Errorf("unhealthy container %s was not removed", second.ContainerID)
	}
}

func TestAMoveDockerRefusesNeverWritesTheApp(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "web")
	if _, err := h.deploy(app.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	h.runtime.connectErr = errors.New("endpoint with name web already exists")
	moved := app
	moved.ProjectID = "elsewhere"

	saved := false
	err := h.deployer.Reconnect(context.Background(), app, moved, func() error { saved = true; return nil })

	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("Reconnect = %v, want a conflict", err)
	}
	if saved {
		t.Error("the App was saved although Docker refused the move")
	}
}

func TestStartRejectsFlagLikeRef(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "web")

	_, err := h.deployer.Start(context.Background(), app.ID, "--upload-pack=evil", false)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

// harness drives the Deployer with fakes at the Node's edge and the real
// SQLite store. The store, data dir and runtime (standing in for Docker)
// outlive a restart; the deployer, router and scheduler are rebuilt by it.
type harness struct {
	store     *sqlite.Store
	dataDir   string
	apps      *service.AppService
	deployer  *service.Deployer
	runtime   *fakeRuntime
	health    *fakeHealth
	router    *fakeRouter
	scheduler *fakeScheduler
	builder   service.Builder // fakeBuilder{} when nil
	serving   *service.Serving
	certs     *service.CertificateService
	dns       *service.DNSService
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		store:   openStore(t),
		dataDir: t.TempDir(),
		runtime: &fakeRuntime{containers: map[string]fakeContainer{}},
		health:  &fakeHealth{unhealthy: map[string]bool{}},
	}
	h.wire()
	h.apps = service.NewAppService(h.store, h.store, service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, nil), h.deployer, h.serving, h.certs, h.dns, func(ctx context.Context, _ string) (int, int64, error) { return h.runtime.NodeTotals(ctx) })
	return h
}

// noCertificates is certificate authorities that refuse every request.
type noCertificates struct{}

func (noCertificates) Obtain(context.Context, string, domain.CertificateAuthority) (time.Time, error) {
	return time.Time{}, errors.New("no certificate authority here")
}

func (noCertificates) Held(context.Context, string, domain.CertificateAuthority) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (noCertificates) Forget(context.Context, string) error { return nil }

func (noCertificates) Request(context.Context, string, domain.CertificateAuthority) ([]byte, error) {
	return nil, errors.New("no certificate authority here")
}

func (noCertificates) Install(context.Context, string, domain.CertificateAuthority, []byte) (time.Time, error) {
	return time.Time{}, errors.New("no certificate authority here")
}

func (noCertificates) Discard(context.Context, string, domain.CertificateAuthority) (string, error) {
	return "", nil
}

// appNodes is the lookup of the only App Node here, the first one.
func (h *harness) appNodes() *service.AppNodes {
	nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, service.NewTurns(time.Now, time.After))
	return service.NewAppNodes(service.AppNodeDeps{Nodes: nodes, Docker: service.NodeDocker{Runtime: h.runtime}, Health: h.health, Router: h.router, Certificates: noCertificates{}})
}

func (h *harness) wire() {
	h.router = &fakeRouter{routes: map[string]string{}}
	h.scheduler = &fakeScheduler{}
	var builder service.Builder = fakeBuilder{}
	if h.builder != nil {
		builder = h.builder
	}
	h.serving = service.NewServing(service.ServingDeps{Apps: h.store, Deployments: h.store, AppNodes: h.appNodes(), Log: slog.New(slog.DiscardHandler)})
	h.certs = service.NewCertificateService(service.CertificateDeps{Apps: h.store, AppNodes: h.appNodes(), Serving: h.serving, Log: slog.New(slog.DiscardHandler)})
	h.dns = service.NewDNSService(service.DNSDeps{Apps: h.store, Connections: h.store, AppNodes: h.appNodes(), Serving: h.serving, Log: slog.New(slog.DiscardHandler)})
	h.serving.Follow(h.certs, h.dns)
	h.deployer = service.NewDeployer(service.DeployerDeps{
		Apps:        h.store,
		Deployments: h.store,
		Source:      fakeSource{},
		Builders:    map[domain.BuildType]service.Builder{domain.BuildDockerfile: builder},
		Runtime:     h.runtime,
		AppNodes:    h.appNodes(),
		Projects:    h.store,
		Turns:       service.NewTurns(time.Now, time.After),
		Serving:     h.serving,
		Scheduler:   h.scheduler,
		DataDir:     h.dataDir,
		Log:         slog.New(slog.DiscardHandler),
	})
}

// restart simulates the service starting again on the same data dir and
// Docker: a fresh deployer, empty routes and queue, then startup recovery.
func (h *harness) restart(t *testing.T) {
	t.Helper()
	h.wire()
	if err := h.deployer.Recover(context.Background()); err != nil {
		t.Fatalf("recover: %v", err)
	}
}

// seed stores a deployment as a previous run of the service left it.
func (h *harness) seed(t *testing.T, dep domain.Deployment) domain.Deployment {
	t.Helper()
	dep.ID = domain.NewID()
	if err := h.store.SaveDeployment(context.Background(), dep); err != nil {
		t.Fatalf("seed deployment: %v", err)
	}
	return dep
}

// openStore opens the real SQLite store in a temp data dir.
func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	store, err := sqlite.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func (h *harness) createApp(t *testing.T, name string) domain.App {
	t.Helper()
	project, err := service.NewProjectService(h.store, h.store, h.store, h.appNodes(), nil).Create(context.Background(), name)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	app, err := h.apps.Create(context.Background(), domain.App{
		ProjectID: project.ID,
		Name:      name,
		RepoURL:   "https://example.test/acme/" + name + ".git",
		Port:      8080,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	if app, err = h.apps.AddDomain(context.Background(), app.ID, name+".example.test", "", "", nil); err != nil {
		t.Fatalf("add domain: %v", err)
	}
	return app
}

// deploy queues and runs a deployment synchronously, returning its stored
// state and the error from running it.
func (h *harness) deploy(appID string) (domain.Deployment, error) {
	ctx := context.Background()
	dep, err := h.deployer.Start(ctx, appID, "", false)
	if err != nil {
		return domain.Deployment{}, err
	}
	runErr := h.deployer.Run(ctx, dep.ID)
	stored, err := h.store.GetDeployment(ctx, dep.ID)
	if err != nil {
		return domain.Deployment{}, err
	}
	return stored, runErr
}

func (h *harness) get(t *testing.T, id string) domain.Deployment {
	t.Helper()
	dep, err := h.store.GetDeployment(context.Background(), id)
	if err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	return dep
}

type fakeSource struct{}

func (fakeSource) Fetch(_ context.Context, _, ref, _, _ string) (string, error) {
	return "commit-of-" + ref, nil
}

type fakeBuilder struct{}

func (fakeBuilder) Build(context.Context, service.BuildRequest) error { return nil }

// fakeRuntime stands in for Docker: it remembers the containers it runs, so
// a test can change a published port or check what is still running.
type fakeRuntime struct {
	started    int
	containers map[string]fakeContainer // by ID
	removed    []string                 // IDs or names passed to Remove
	exposed    []int                    // the ports every image exposes
	connectErr error                    // what every Connect fails with
}

type fakeContainer struct {
	name     string
	upstream string
	port     int // 0 for a planted container: any port
	env      map[string]string
	mounts   []service.Mount
}

func (r *fakeRuntime) Start(_ context.Context, spec service.ContainerSpec) (service.Container, error) {
	r.started++
	ctr := service.Container{
		ID:       fmt.Sprintf("ctr-%d", r.started),
		Upstream: fmt.Sprintf("127.0.0.1:%d", 9000+r.started),
	}
	r.containers[ctr.ID] = fakeContainer{name: spec.Name, upstream: ctr.Upstream, port: spec.Port, env: spec.Env, mounts: spec.Mounts}
	return ctr, nil
}

func (r *fakeRuntime) ExposedPorts(context.Context, string) ([]int, error) { return r.exposed, nil }

// Remove accepts an ID or a name, as docker rm does.
func (r *fakeRuntime) Remove(_ context.Context, idOrName string) error {
	r.removed = append(r.removed, idOrName)
	for id, c := range r.containers {
		if id == idOrName || c.name == idOrName {
			delete(r.containers, id)
			return nil
		}
	}
	return fmt.Errorf("no such container: %s", idOrName)
}

func (r *fakeRuntime) Upstream(_ context.Context, id string, port int) (string, error) {
	c, ok := r.containers[id]
	if !ok {
		return "", fmt.Errorf("no such container: %s", id)
	}
	if c.port != 0 && c.port != port {
		return "", fmt.Errorf("container %s publishes no %d/tcp", id, port)
	}
	return c.upstream, nil
}

// Deleting an App is tested at the HTTP seam (internal/httpapi).
func (*fakeRuntime) RemoveLabelled(context.Context, string, string) error { return nil }
func (*fakeRuntime) RemoveImages(context.Context, string) error           { return nil }
func (*fakeRuntime) Pull(context.Context, string, service.RegistryLogin, string, io.Writer) (string, error) {
	return "", errors.New("the service tests pull no images")
}

// Project networks are tested at the HTTP seam too.
func (*fakeRuntime) EnsureNetwork(context.Context, string, map[string]string) error { return nil }
func (*fakeRuntime) RemoveNetwork(context.Context, string) error                    { return nil }
func (r *fakeRuntime) SetNetworkAlias(context.Context, string, string, string) error {
	return r.connectErr
}
func (r *fakeRuntime) Connect(context.Context, string, string, string) error { return r.connectErr }
func (*fakeRuntime) Disconnect(context.Context, string, string) error        { return nil }

// Databases are tested at the HTTP seam too.
func (*fakeRuntime) Exec(context.Context, string, []string) (int, string, error) {
	return 1, "", errors.New("the service tests run no Databases")
}

func (*fakeRuntime) ExecStream(context.Context, string, []string, io.Reader, io.Writer) (int, string, error) {
	return 1, "", errors.New("the service tests run no Databases")
}
func (*fakeRuntime) Logs(context.Context, string, int) (string, error)  { return "", nil }
func (*fakeRuntime) Stop(context.Context, string) error                 { return nil }
func (*fakeRuntime) Resume(context.Context, string) error               { return nil }
func (*fakeRuntime) RemoveVolume(context.Context, string) error         { return nil }
func (*fakeRuntime) NodeTotals(context.Context) (int, int64, error)     { return 0, 0, nil }
func (*fakeRuntime) SaveImage(context.Context, string, io.Writer) error { return nil }

func (*fakeRuntime) LoadImage(context.Context, io.Reader) error { return nil }
func (*fakeRuntime) RemoveImage(context.Context, string) error  { return nil }

func (*fakeRuntime) OutOfMemoryKills(ctx context.Context, _ string, _ func(string, time.Time)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (*fakeRuntime) VolumeSize(context.Context, string) (int64, error) { return 0, nil }

func (*fakeRuntime) ContainerImageID(context.Context, string) (string, error) {
	return "", errors.New("fake runtime has no local image ID")
}

func (*fakeRuntime) ContainerStatus(context.Context, string) (string, error) {
	return "", domain.ErrNotFound
}

func (r *fakeRuntime) Running(_ context.Context, id string) (bool, error) {
	_, ok := r.containers[id]
	return ok, nil
}

// run plants a container as an earlier run of the service left it.
func (r *fakeRuntime) run(id, name, upstream string) {
	r.containers[id] = fakeContainer{name: name, upstream: upstream}
}

// running reports whether a container with this name exists.
func (r *fakeRuntime) running(name string) bool {
	for _, c := range r.containers {
		if c.name == name {
			return true
		}
	}
	return false
}

type fakeHealth struct{ unhealthy map[string]bool }

func (h *fakeHealth) Wait(_ context.Context, probe service.HTTPProbe) error {
	if h.unhealthy[probe.Upstream+probe.Policy.Path] {
		return errors.New("connection refused")
	}
	return nil
}

type fakeRouter struct{ routes map[string]string }

func (r *fakeRouter) SetAppRoutes(table []service.NodeDomain) {
	for host, target := range r.routes {
		if target != "dashboard" {
			delete(r.routes, host)
		}
	}
	for _, d := range table {
		switch {
		case d.Upstream != "":
			r.routes[d.Hostname] = d.Upstream
		case d.RedirectTo != "":
			r.routes[d.Hostname] = "redirect:" + d.RedirectTo
		}
	}
}
func (r *fakeRouter) RemoveRoute(host string)               { delete(r.routes, host) }
func (r *fakeRouter) ServeDashboard(host string)            { r.routes[host] = "dashboard" }
func (*fakeRouter) TakeTraffic() map[string]service.Traffic { return nil }

// fakeScheduler records jobs; tests call Deployer.Run themselves.
type fakeScheduler struct{ enqueued []string }

func (s *fakeScheduler) Enqueue(id string) error {
	s.enqueued = append(s.enqueued, id)
	return nil
}
