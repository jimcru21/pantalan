package httpapi_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// The fakes below stand in for the Node's edges only: git, the builder,
// Docker, the health check, the proxy, the certificate authorities, the queue, the password hasher and
// the clock. Everything between them and the HTTP handler is real. Each
// fake is safe for concurrent use, since the handler runs on the test
// server's goroutines.

// fakeClock is the clock the services read; tests move it with advance.
// Its After channels fire only when advance reaches them.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []clockTimer
}

type clockTimer struct {
	at time.Time
	c  chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	pending := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(c.now) {
			pending = append(pending, t)
			continue
		}
		t.c <- c.now
	}
	c.timers = pending
}

// After fires once advance has moved the clock d past now.
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, clockTimer{at: c.now.Add(d), c: ch})
	return ch
}

// waitForTimer waits until something waits on After, so a test moves the
// clock only once the timer it means to fire is set.
func (c *fakeClock) waitForTimer(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		n := len(c.timers)
		c.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waited on the clock within 5s")
		}
		time.Sleep(time.Millisecond)
	}
}

// fakeHasher keeps the password in the "hash", so signing in costs nothing.
// The real Argon2id hasher takes 64 MiB and most of a second per call.
// hold makes every Verify wait, so a test can keep the hash slots busy.
type fakeHasher struct {
	mu      sync.Mutex
	release chan struct{} // while non-nil, Verify waits for it to close
	waiting chan struct{} // gets a value as each held Verify starts waiting
}

const fakeHashPrefix = "fake$"

func (*fakeHasher) Hash(pw string) (string, error) { return fakeHashPrefix + pw, nil }

func (h *fakeHasher) Verify(pw, hash string) (bool, error) {
	h.mu.Lock()
	release, waiting := h.release, h.waiting
	h.mu.Unlock()
	if release != nil {
		waiting <- struct{}{}
		<-release
	}
	stored, ok := strings.CutPrefix(hash, fakeHashPrefix)
	if !ok {
		return false, errors.New("not a fake hash")
	}
	return stored == pw, nil
}

func (*fakeHasher) NeedsRehash(string) bool { return false }

// hold makes every Verify from now on wait until the returned func is
// called. Each one sends on waiting as it starts to wait.
func (h *fakeHasher) hold() (waiting <-chan struct{}, release func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.release, h.waiting = make(chan struct{}), make(chan struct{}, 16)
	ch := h.release
	return h.waiting, sync.OnceFunc(func() {
		h.mu.Lock()
		h.release = nil
		h.mu.Unlock()
		close(ch)
	})
}

// fakeTimer is AdminService's wait for a hash slot. Its waits run out
// only when a test calls expire, and from then on at once.
type fakeTimer struct {
	mu      sync.Mutex
	expired chan time.Time
}

func newFakeTimer() *fakeTimer { return &fakeTimer{expired: make(chan time.Time)} }

func (t *fakeTimer) After(time.Duration) <-chan time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.expired
}

func (t *fakeTimer) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	close(t.expired)
}

// unfetchableRef is the one ref fakeSource can't fetch.
const unfetchableRef = "no-such-ref"

// fakeSource "checks out" any ref as the commit "commit-of-<ref>", and a
// commit ("commit-of-...") as itself. A private repo needs a token.
type fakeSource struct {
	mu       sync.Mutex
	privates map[string]bool // repo URLs, lowercase, without ".git"
	token    string          // the last fetch's
	repo     string          // the last fetch's
}

func newFakeSource() *fakeSource { return &fakeSource{privates: map[string]bool{}} }

// private makes repoURL readable only with a token.
func (f *fakeSource) private(repoURL string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.privates[repoURL] = true
}

func (f *fakeSource) lastToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token
}

func (f *fakeSource) lastRepo() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.repo
}

func (f *fakeSource) Fetch(_ context.Context, repoURL, ref, _, token string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token, f.repo = token, repoURL
	switch {
	case f.privates[strings.TrimSuffix(strings.ToLower(repoURL), ".git")] && token == "":
		return "", errors.New("could not read Username for 'https://github.com': terminal prompts disabled")
	case ref == unfetchableRef:
		return "", errors.New("couldn't find remote ref " + ref)
	case strings.HasPrefix(ref, "commit-of-"):
		return ref, nil
	}
	return "commit-of-" + ref, nil
}

// fakeBuilder builds every image at once, into docker's images:
// successfully, until a test calls fail. Each build writes its output (see writes) to the
// Deployment Log, and while a test holds builds, waits for it mid-build.
// A fakeBuilder via a socket builds as buildx does on the Build Node: it
// talks to the Node's Docker at that socket for the whole build, and
// fails as buildx does when that Docker can't be reached.
type fakeBuilder struct {
	via    string
	mu     sync.Mutex
	reason string // non-empty: every build fails with it
	output string // what every build writes to its log
	held   *heldBuilds
	docker *fakeRuntime
	builds []service.BuildRequest // every request, in order
}

func (b *fakeBuilder) Build(ctx context.Context, req service.BuildRequest) error {
	b.mu.Lock()
	reason, output, held := b.reason, b.output, b.held
	b.builds = append(b.builds, req)
	b.mu.Unlock()
	var node *net.UnixConn
	if b.via != "" {
		c, err := (&net.Dialer{}).DialContext(ctx, "unix", b.via)
		if err != nil {
			return fmt.Errorf("ERROR: failed to build: error during connect: %w", err)
		}
		node = c.(*net.UnixConn)
		defer node.Close()
		// As killing buildx does: the Node's Docker hears the build end.
		stop := context.AfterFunc(ctx, func() { node.Close() })
		defer stop()
		io.WriteString(node, "build "+req.Image+"\n")
	}
	if _, err := io.WriteString(req.Logs, output); err != nil {
		return err
	}
	if held != nil {
		held.logs <- req.Logs
		select {
		case <-held.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if node != nil {
		node.CloseWrite()
		if got, _ := io.ReadAll(node); string(got) != "build "+req.Image+"\nbye\n" {
			return errors.New("ERROR: failed to build: error during connect: EOF")
		}
	}
	if reason != "" {
		return errors.New(reason)
	}
	if b.via == "" { // on the Build Node, it is pushed to the registry fakeRegistry stands in for
		b.docker.addImage(req.Image)
	}
	return nil
}

// requests are the build requests received so far.
func (b *fakeBuilder) requests() []service.BuildRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.builds)
}

// writes makes every build from now on write output to its log.
func (b *fakeBuilder) writes(output string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.output = output
}

// hold makes every build from now on wait, mid-build, until the test
// calls finish on what it returns, so its Deployment stays building.
func (b *fakeBuilder) hold() *heldBuilds {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.held = &heldBuilds{logs: make(chan io.Writer, 16), release: make(chan struct{})}
	return b.held
}

// heldBuilds are the builds a test holds.
type heldBuilds struct {
	logs    chan io.Writer // each held build's log, as it starts to wait
	release chan struct{}
	once    sync.Once
}

// started waits for the next held build and returns its Deployment Log,
// for the test to write to as the build would.
func (h *heldBuilds) started(t *testing.T) io.Writer {
	t.Helper()
	select {
	case w := <-h.logs:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("no build started within 5s")
		return nil
	}
}

// finish lets every held build end.
func (h *heldBuilds) finish() { h.once.Do(func() { close(h.release) }) }

// fail makes every build from now on fail with reason.
func (b *fakeBuilder) fail(reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reason = reason
}

// fakeRuntime stands in for Docker: it remembers the containers it runs
// and the images fakeBuilder builds.
type fakeRuntime struct {
	mu         sync.Mutex
	started    int
	stops      map[string]int               // how many times Stop stopped each container, by ID
	containers map[string]fakeContainer     // by ID
	imageSet   map[string]string            // immutable ID by "repository:tag"
	exposed    []int                        // the ports every image exposes
	output     fakeOutput                   // what they write (app_log_fakes_test.go)
	networks   map[string]map[string]string // labels by network name
	networkErr error                        // non-nil: EnsureNetwork fails with it
	removeErr  error                        // non-nil: RemoveNetwork fails with it
	connectErr map[string]error             // by network: Connect to it fails with that
	pulled     []fakePull                   // every pull, in order
	pullReason string                       // non-empty: every pull fails with it
	heldPulls  *heldBuilds
	crashes    bool // containers started from now on exit at once
	// crashOutput is what each container that crashes writes first.
	crashOutput string
	// execCode and execOutput are what every Exec in a running
	// container answers.
	execCode       int
	execOutput     string
	restoreMarkers map[string]string
	// volumes are the named volumes, each with what a test wrote to it.
	volumes map[string]string
	// volumeErr, when set, is what every RemoveVolume fails with.
	volumeErr error
	// streamCode, streamStdout and streamStderr are what every
	// ExecStream in a running container answers (streamAnswers).
	streamCode                 int
	streamStdout, streamStderr string
	// onStop, when set, runs after each Stop, outside the lock.
	onStop         func()
	beforeStart    func(context.Context) error
	afterCreate    func(context.Context) error
	upstreamLookup func(string, int) error
	// onDie, when set, hears of each running container Stop, Remove or
	// RemoveLabelled ends, with its attributes and exit code, as Docker's
	// event stream reports its die; outside the lock.
	onDie       func(id string, attrs map[string]string)
	heldStreams *heldBuilds
	heldExecs   *heldBuilds
	// restoreCode and restoreStderr are what every ExecStream given a
	// stdin answers (restoreAnswers); restored is each one's stdin.
	restoreCode   int
	restoreStderr string
	restored      []string
	// nodeCPUs and nodeMemory are the Node's totals, roomy unless a
	// test sets them with nodeHas.
	nodeCPUs   int
	nodeMemory int64
	// oomReports are how each OutOfMemoryKills, while it runs, hears of
	// a kill, by the label key it follows.
	oomReports map[string]func(value string, at time.Time)
	// listen, when set, is where containers started with a port are
	// reached (listenAt).
	listen string
	// via, when set, is the socket an added App Node's Docker is served
	// on: each container is run through it, so through the Node agent's
	// link, and fails to start as docker run does when that Docker can't
	// be reached.
	via string
}

// digestOf is the digest a pull of ref resolves: its own for a
// digest-pinned ref.
func (*fakeRuntime) digestOf(ref string) string {
	if _, digest, ok := strings.Cut(ref, "@"); ok {
		return digest
	}
	sum := sha256.Sum256([]byte(ref))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Pull writes the pull to the Deployment Log, then, unless failPulls says
// otherwise, has the image as tag and returns digestOf(ref).
// While a test holds pulls (holdPulls), each waits mid-pull.
func (r *fakeRuntime) Pull(ctx context.Context, ref string, login service.RegistryLogin, tag string, logs io.Writer) (string, error) {
	r.mu.Lock()
	r.pulled = append(r.pulled, fakePull{ref: ref, login: login})
	reason, held := r.pullReason, r.heldPulls
	r.mu.Unlock()
	fmt.Fprintf(logs, "%s: Pulling from registry\n", ref)
	if held != nil {
		held.logs <- logs
		select {
		case <-held.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if reason != "" {
		fmt.Fprintln(logs, reason)
		return "", errors.New(reason)
	}
	// The Build Node's registry, relayed on Pantalan's Node's loopback,
	// is asked for the image through the relay.
	image := ref
	if host := domain.ImageRegistry(ref); strings.HasPrefix(host, "127.0.0.1:") {
		image = strings.TrimPrefix(ref, host+"/")
		if err := pullManifest(ctx, host, image); err != nil {
			fmt.Fprintln(logs, err)
			return "", err
		}
	}
	r.addImageID(tag, r.digestOf(image))
	return r.digestOf(ref), nil
}

// pullManifest asks the registry at host for image's manifest.
func pullManifest(ctx context.Context, host, image string) error {
	name, tag, pinned := strings.Cut(image, "@")
	if !pinned {
		name, tag, _ = strings.Cut(image, ":")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/v2/"+name+"/manifests/"+tag, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("manifest unknown: %s", resp.Status)
	}
	return nil
}

// holdPulls makes every pull from now on wait until the test calls
// finish on what it returns, so its Deployment stays building.
func (r *fakeRuntime) holdPulls() *heldBuilds {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heldPulls = &heldBuilds{logs: make(chan io.Writer, 16), release: make(chan struct{})}
	return r.heldPulls
}

// failPulls makes every pull from now on fail with reason, as the
// registry would say it.
func (r *fakeRuntime) failPulls(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pullReason = reason
}

// fakePull is one pull: the image reference and the login it was given.
type fakePull struct {
	ref   string
	login service.RegistryLogin
}

// pulls are the image references pulled so far.
func (r *fakeRuntime) pulls() []string {
	var refs []string
	for _, p := range r.pullsWithLogins() {
		refs = append(refs, p.ref)
	}
	return refs
}

// pullsWithLogins are the pulls so far, with the login each was given.
func (r *fakeRuntime) pullsWithLogins() []fakePull {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.pulled)
}

type fakeContainer struct {
	id, name, upstream string
	image, imageID     string
	port               int // published; 0 for none
	network, alias     string
	alsoNetwork        string // a second network, where it answers to alias too
	env                map[string]string
	labels             map[string]string
	mounts             []service.Mount
	stopTimeout        time.Duration
	cpus               float64
	memory, shm        int64
	args               []string
	exited             bool // it stopped, on its own or by Stop
	created            bool
}

func (r *fakeRuntime) addImage(image string) {
	r.addImageID(image, r.digestOf(image))
}

func (r *fakeRuntime) addImageID(ref, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.imageSet[ref] = id
}

func (r *fakeRuntime) localImageID(ref string) string {
	if id := r.imageSet[ref]; id != "" {
		return id
	}
	if strings.HasPrefix(ref, "sha256:") {
		for _, id := range r.imageSet {
			if id == ref {
				return id
			}
		}
		for _, c := range r.containers {
			if c.imageID == ref {
				return ref
			}
		}
	}
	return ""
}

func (r *fakeRuntime) ImageID(_ context.Context, ref string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id := r.localImageID(ref); id != "" {
		return id, nil
	}
	return "", domain.ErrNotFound
}

// images lists the images Docker has, sorted.
func (r *fakeRuntime) images() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.imageSet))
}

// containersOf lists the IDs of the containers labelled with the App.
func (r *fakeRuntime) containersOf(appID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, c := range r.containers {
		if c.labels[domain.AppLabel] == appID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (r *fakeRuntime) RemoveLabelled(_ context.Context, key, value string) error {
	r.mu.Lock()
	var died []fakeContainer
	for id, c := range r.containers {
		if v, ok := c.labels[key]; ok && v == value {
			if !c.exited {
				died = append(died, c)
			}
			delete(r.containers, id)
		}
	}
	r.output.changed()
	r.mu.Unlock()
	r.died(died, "137")
	return nil
}

// died reports the die of each of containers, with exitCode, to onDie.
func (r *fakeRuntime) died(containers []fakeContainer, exitCode string) {
	r.mu.Lock()
	onDie := r.onDie
	r.mu.Unlock()
	if onDie == nil {
		return
	}
	for _, c := range containers {
		attrs := c.attributes()
		attrs["exitCode"] = exitCode
		onDie(c.id, attrs)
	}
}

func (r *fakeRuntime) RemoveImages(_ context.Context, repository string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for image := range r.imageSet {
		if strings.HasPrefix(image, repository+":") {
			delete(r.imageSet, image)
		}
	}
	return nil
}

// exposes makes every image from now on expose ports.
func (r *fakeRuntime) exposes(ports ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exposed = ports
}

func (r *fakeRuntime) ExposedPorts(context.Context, string) ([]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.exposed, nil
}

// envOf is the env the container with ID id was started with.
func (r *fakeRuntime) envOf(id string) map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.containers[id].env
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		containers: map[string]fakeContainer{}, imageSet: map[string]string{}, networks: map[string]map[string]string{}, volumes: map[string]string{},
		streamStdout: fakePGDump, nodeCPUs: 8, nodeMemory: 16 << 30,
	}
}

func (r *fakeRuntime) EnsureNetwork(_ context.Context, name string, labels map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.networkErr != nil {
		return r.networkErr
	}
	if _, ok := r.networks[name]; !ok {
		r.networks[name] = maps.Clone(labels)
	}
	return nil
}

// RemoveNetwork succeeds when there is no such network, as the real one does.
func (r *fakeRuntime) RemoveNetwork(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.removeErr != nil {
		return r.removeErr
	}
	delete(r.networks, name)
	return nil
}

// failNetworks makes every EnsureNetwork from now on fail with err.
func (r *fakeRuntime) failNetworks(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.networkErr = err
}

// refuseNetworkRemoval makes every RemoveNetwork from now on fail with
// err; nil lets them succeed again.
func (r *fakeRuntime) refuseNetworkRemoval(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeErr = err
}

// networkList is a copy of the networks Docker has, with their labels.
func (r *fakeRuntime) networkList() map[string]map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.networks)
}

// Disconnect fails, as docker network disconnect does, when the
// container isn't on the network.
func (r *fakeRuntime) SetNetworkAlias(ctx context.Context, network, id, alias string) error {
	r.mu.Lock()
	found, ok := r.find(id)
	extra := r.containers[found].alsoNetwork == network && r.containers[found].alias == alias
	r.mu.Unlock()
	if ok {
		id = found
		if extra {
			return nil
		}
	}
	if current, name := r.networkOf(id); current == network {
		if name == alias {
			return nil
		}
		if err := r.Disconnect(ctx, network, id); err != nil {
			return err
		}
	}
	return r.Connect(ctx, network, id, alias)
}

func (r *fakeRuntime) Disconnect(_ context.Context, network, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.containers[id]
	if !ok || c.network != network {
		return fmt.Errorf("container %s is not connected to network %s", id, network)
	}
	c.network, c.alias = "", ""
	r.containers[id] = c
	return nil
}

// Connect fails with what refuseConnect set for the network, or when the
// network or the container is missing.
func (r *fakeRuntime) Connect(_ context.Context, network, id, alias string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.containers[id]
	_, exists := r.networks[network]
	switch {
	case r.connectErr[network] != nil:
		return r.connectErr[network]
	case !ok || !exists:
		return fmt.Errorf("no such container %s or network %s", id, network)
	}
	if network == c.network+"-databases" {
		c.alsoNetwork = network
	} else {
		c.network = network
	}
	c.alias = alias
	r.containers[id] = c
	return nil
}

// refuseConnect makes every Connect to network from now on fail with err.
func (r *fakeRuntime) refuseConnect(network string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connectErr = map[string]error{network: err}
}

// networkOf is the network the container with ID id joined, and its alias there.
func (r *fakeRuntime) networkOf(id string) (network, alias string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.containers[id].network, r.containers[id].alias
}

func (r *fakeRuntime) Start(ctx context.Context, spec service.ContainerSpec) (service.Container, error) {
	r.mu.Lock()
	via, beforeStart, afterCreate := r.via, r.beforeStart, r.afterCreate
	r.beforeStart, r.afterCreate = nil, nil
	r.mu.Unlock()
	if beforeStart != nil {
		if err := beforeStart(ctx); err != nil {
			return service.Container{}, err
		}
	}
	if via != "" {
		if err := throughLink(ctx, via, "run "+spec.Image+"\n"); err != nil {
			return service.Container{}, fmt.Errorf("docker: error during connect: %w", err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	joins := []string{spec.Network}
	if spec.AlsoNetwork != "" {
		joins = append(joins, spec.AlsoNetwork)
	}
	for _, n := range joins {
		if _, ok := r.networks[n]; !ok {
			return service.Container{}, fmt.Errorf("network %s not found", n) // as docker run says
		}
	}
	imageID := r.localImageID(spec.Image)
	if imageID == "" {
		if strings.HasPrefix(spec.Image, "sha256:") {
			return service.Container{}, domain.ErrNotFound
		}
		imageID = r.digestOf(spec.Image)
	}
	r.started++
	ctr := service.Container{ID: fmt.Sprintf("ctr-%d", r.started)}
	switch {
	case spec.Port != 0 && r.listen != "":
		ctr.Upstream = r.listen
	case spec.Port != 0:
		ctr.Upstream = fmt.Sprintf("127.0.0.1:%d", 9000+r.started)
	}
	r.containers[ctr.ID] = fakeContainer{
		id: ctr.ID, name: spec.Name, upstream: ctr.Upstream, image: spec.Image, imageID: imageID, port: spec.Port, network: spec.Network, alias: spec.Alias, alsoNetwork: spec.AlsoNetwork,
		env: spec.Env, labels: spec.Labels, mounts: spec.Mounts, stopTimeout: spec.StopTimeout, exited: r.crashes,
		cpus: spec.CPUs, memory: spec.Memory, shm: spec.ShmSize, args: spec.Args,
	}
	for _, m := range spec.Mounts {
		if _, ok := r.volumes[m.Volume]; !ok {
			r.volumes[m.Volume] = ""
		}
	}
	if afterCreate != nil {
		c := r.containers[ctr.ID]
		c.created, c.exited, c.alsoNetwork = true, true, ""
		r.containers[ctr.ID] = c
		r.mu.Unlock()
		err := afterCreate(ctx)
		r.mu.Lock()
		if err != nil {
			return service.Container{}, err
		}
		c.created, c.exited, c.alsoNetwork = false, false, spec.AlsoNetwork
		r.containers[ctr.ID] = c
	}
	if r.crashes && r.crashOutput != "" {
		r.mu.Unlock()
		r.printErr(ctr.ID, r.crashOutput)
		r.mu.Lock()
	}
	return ctr, nil
}

// throughLink sends msg to the fakeNodeDocker at socket and checks it
// echoes it back.
func throughLink(ctx context.Context, socket, msg string) error {
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer c.Close()
	io.WriteString(c, msg)
	c.(*net.UnixConn).CloseWrite()
	if got, _ := io.ReadAll(c); string(got) != msg+"bye\n" {
		return errors.New("EOF")
	}
	return nil
}

// SaveImage writes image, as the tar archive docker save would, to w.
func (r *fakeRuntime) SaveImage(_ context.Context, image string, w io.Writer) error {
	r.mu.Lock()
	id := r.imageSet[image]
	r.mu.Unlock()
	if id == "" {
		return fmt.Errorf("reference does not exist: %s", image)
	}
	_, err := io.WriteString(w, "image "+image+" "+id+"\n")
	return err
}

func (r *fakeRuntime) RemoveImage(_ context.Context, image string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.imageSet, image)
	return nil
}

// LoadImage has each image an archive SaveImage wrote holds.
func (r *fakeRuntime) LoadImage(_ context.Context, archive io.Reader) error {
	b, err := io.ReadAll(archive)
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(b)) {
		image, ok := strings.CutPrefix(strings.TrimSpace(line), "image ")
		tag, id, hasID := strings.Cut(image, " ")
		if !ok || !hasID {
			return fmt.Errorf("unexpected EOF")
		}
		r.addImageID(tag, id)
	}
	return nil
}

// crash makes every container started from now on exit at once.
func (r *fakeRuntime) crash() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.crashes = true
}

// crashSaying makes every container started from now on write output to
// stderr and exit at once.
func (r *fakeRuntime) crashSaying(output string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.crashes, r.crashOutput = true, output
}

// stopCrashing lets containers started from now on run.
func (r *fakeRuntime) stopCrashing() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.crashes, r.crashOutput = false, ""
}

// execAnswers makes every Exec from now on exit with code, writing output.
func (r *fakeRuntime) execAnswers(code int, output string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.execCode, r.execOutput = code, output
}

// find is the ID of the container with ID or name idOrName, as Docker
// takes either. The runtime's mutex must be held.
func (r *fakeRuntime) find(idOrName string) (string, bool) {
	for id, c := range r.containers {
		if id == idOrName || c.name == idOrName {
			return id, true
		}
	}
	return "", false
}

// Running answers whether the container is still running.
func (r *fakeRuntime) Running(_ context.Context, idOrName string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	if !ok {
		return false, fmt.Errorf("%w: no such container: %s", domain.ErrNotFound, idOrName)
	}
	return !r.containers[id].exited, nil
}

func (r *fakeRuntime) ContainerImageID(_ context.Context, idOrName string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	if !ok {
		return "", domain.ErrNotFound
	}
	return r.containers[id].imageID, nil
}

func (r *fakeRuntime) ContainerGeneration(_ context.Context, idOrName string) (string, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	if !ok {
		return "", "", domain.ErrNotFound
	}
	return id, "fake-start", nil
}

func (r *fakeRuntime) ContainerStatus(_ context.Context, idOrName string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	switch {
	case !ok:
		return "", domain.ErrNotFound
	case r.containers[id].created:
		return "created", nil
	case r.containers[id].exited:
		return "exited", nil
	default:
		return "running", nil
	}
}

// holdExecs makes every Exec from now on wait until the test calls finish
// on what it returns.
func (r *fakeRuntime) holdExecs() *heldBuilds {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heldExecs = &heldBuilds{logs: make(chan io.Writer, 16), release: make(chan struct{})}
	return r.heldExecs
}

// Exec answers as execAnswers says in a running container, and as
// Docker does in any other.
func (r *fakeRuntime) Exec(ctx context.Context, idOrName string, cmd []string) (int, string, error) {
	if len(cmd) >= 5 {
		r.mu.Lock()
		switch cmd[3] {
		case "pantalan-restore-arm":
			if r.restoreMarkers == nil {
				r.restoreMarkers = map[string]string{}
			}
			r.restoreMarkers[cmd[4]] = "armed"
			r.mu.Unlock()
			return 0, "", nil
		case "pantalan-restore-probe":
			status := r.restoreMarkers[cmd[4]]
			if status == "armed" {
				status = "cancelled"
				r.restoreMarkers[cmd[4]] = status
			}
			if status == "" {
				status = "missing"
			}
			r.mu.Unlock()
			return 0, status, nil
		}
		r.mu.Unlock()
	}
	r.mu.Lock()
	held := r.heldExecs
	r.mu.Unlock()
	if held != nil {
		held.logs <- io.Discard
		select {
		case <-held.release:
		case <-ctx.Done():
			return -1, "", ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	switch {
	case !ok:
		return 1, "Error response from daemon: No such container: " + idOrName, nil
	case r.containers[id].exited:
		return 1, "Error response from daemon: container " + id + " is not running", nil
	}
	return r.execCode, r.execOutput, nil
}

// streamAnswers makes every ExecStream from now on write stdout to its
// writer and exit with code, having written stderr.
func (r *fakeRuntime) streamAnswers(code int, stdout, stderr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.streamCode, r.streamStdout, r.streamStderr = code, stdout, stderr
}

// restoreAnswers makes every ExecStream given a stdin, a restore, from
// now on exit with code, having written stderr.
func (r *fakeRuntime) restoreAnswers(code int, stderr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.restoreCode, r.restoreStderr = code, stderr
}

// restoredInputs is what each restore was fed, in order.
func (r *fakeRuntime) restoredInputs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.restored)
}

// holdStreams makes every ExecStream from now on wait, having written
// nothing, until the test calls finish on what it returns.
func (r *fakeRuntime) holdStreams() *heldBuilds {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heldStreams = &heldBuilds{logs: make(chan io.Writer, 16), release: make(chan struct{})}
	return r.heldStreams
}

// ExecStream answers as streamAnswers says in a running container, or
// as restoreAnswers says given a stdin, and as Docker does in any other.
func (r *fakeRuntime) ExecStream(ctx context.Context, idOrName string, cmd []string, stdin io.Reader, stdout io.Writer) (int, string, error) {
	r.mu.Lock()
	id, ok := r.find(idOrName)
	exited := ok && r.containers[id].exited
	code, out, stderr, held := r.streamCode, r.streamStdout, r.streamStderr, r.heldStreams
	var op string
	if ok && !exited && len(cmd) >= 5 && cmd[3] == "pantalan-restore-run" {
		op = cmd[4]
		if r.restoreMarkers[op] != "armed" {
			r.mu.Unlock()
			return 1, "", nil
		}
		r.restoreMarkers[op] = "running"
	}
	r.mu.Unlock()
	switch {
	case !ok:
		return 1, "Error response from daemon: No such container: " + idOrName, nil
	case exited:
		return 1, "Error response from daemon: container " + id + " is not running", nil
	}
	if held != nil {
		held.logs <- stdout
		select {
		case <-held.release:
		case <-ctx.Done():
			return -1, "", nil
		}
	}
	if stdin != nil {
		in, err := io.ReadAll(stdin)
		if err != nil {
			return 0, "", err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.restored = append(r.restored, string(in))
		if op != "" {
			r.restoreMarkers[op] = "finished:" + strconv.Itoa(r.restoreCode)
		}
		return r.restoreCode, r.restoreStderr, nil
	}
	if _, err := io.WriteString(stdout, out); err != nil {
		return 0, "", err
	}
	return code, stderr, nil
}

// Logs is the container's last tail lines, stdout and stderr together.
func (r *fakeRuntime) Logs(_ context.Context, idOrName string, tail int) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	if !ok {
		return "", fmt.Errorf("no such container: %s", idOrName)
	}
	lines := r.output.lines[id]
	var b strings.Builder
	for _, l := range lines[max(0, len(lines)-tail):] {
		b.WriteString(l.Text)
	}
	return b.String(), nil
}

// listenAt has every container started from now on with a port reached
// at addr.
func (r *fakeRuntime) listenAt(addr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listen = addr
}

// attributesOf is what Docker's events say of the container with ID
// id: its labels and its name.
func (r *fakeRuntime) attributesOf(id string) (map[string]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.containers[id]
	if !ok {
		return nil, false
	}
	return c.attributes(), true
}

func (c fakeContainer) attributes() map[string]string {
	attrs := maps.Clone(c.labels)
	if attrs == nil {
		attrs = map[string]string{}
	}
	attrs["name"] = c.name
	return attrs
}

// labelled is a container labelled key=value.
func (r *fakeRuntime) labelled(key, value string) (fakeContainer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.containers {
		if v, ok := c.labels[key]; ok && v == value {
			return c, true
		}
	}
	return fakeContainer{}, false
}

// databaseContainer is the container running the Database with ID id.
func (r *fakeRuntime) databaseContainer(id string) (fakeContainer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.containers {
		if c.labels[domain.DatabaseLabel] == id {
			return c, true
		}
	}
	return fakeContainer{}, false
}

// Stop stops the container, given its ID or its name, as docker stop
// does: it stays, stopped. No such container is no error.
func (r *fakeRuntime) Stop(_ context.Context, idOrName string) error {
	r.mu.Lock()
	var died []fakeContainer
	defer func() {
		hook := r.onStop
		r.mu.Unlock()
		r.died(died, "0")
		if hook != nil {
			hook()
		}
	}()
	if id, ok := r.find(idOrName); ok {
		c := r.containers[id]
		if !c.exited {
			died = append(died, c)
		}
		c.exited = true
		r.containers[id] = c
		if r.stops == nil {
			r.stops = map[string]int{}
		}
		r.stops[id]++
		r.output.changed()
	}
	return nil
}

// Resume starts the stopped container again, as docker start does.
func (r *fakeRuntime) Resume(_ context.Context, idOrName string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.find(idOrName)
	if !ok {
		return fmt.Errorf("no such container: %s", idOrName)
	}
	c := r.containers[id]
	c.created, c.exited = false, false
	r.containers[id] = c
	return nil
}

// RemoveVolume removes the volume and what was written to it. No such
// volume is no error.
func (r *fakeRuntime) RemoveVolume(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.volumeErr != nil {
		return r.volumeErr
	}
	for _, c := range r.containers {
		if slices.ContainsFunc(c.mounts, func(m service.Mount) bool { return m.Volume == name }) {
			return fmt.Errorf("remove %s: volume is in use", name)
		}
	}
	delete(r.volumes, name)
	return nil
}

// VolumeSize is how many bytes a test wrote to the volume.
func (r *fakeRuntime) VolumeSize(_ context.Context, name string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(len(r.volumes[name])), nil
}

// writeVolume has the volume hold data, as an engine writing to it would.
func (r *fakeRuntime) writeVolume(name, data string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.volumes[name] = data
}

// volume is what the volume holds, and whether it exists.
func (r *fakeRuntime) volume(name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.volumes[name]
}

// mountsOf is what the container with ID id mounts.
func (r *fakeRuntime) mountsOf(id string) []service.Mount {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.containers[id].mounts)
}

// mountAt is the volume the container with ID id mounts at path.
func (r *fakeRuntime) mountAt(id, path string) (string, bool) {
	for _, m := range r.mountsOf(id) {
		if m.Path == path {
			return m.Volume, true
		}
	}
	return "", false
}

// hasVolume reports whether the volume exists.
func (r *fakeRuntime) hasVolume(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.volumes[name]
	return ok
}

// nodeHas makes the Node's totals cpus CPUs and memory bytes.
func (r *fakeRuntime) nodeHas(cpus int, memory int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodeCPUs, r.nodeMemory = cpus, memory
}

// OutOfMemoryKills hears of each killOutOfMemory until ctx ends.
func (r *fakeRuntime) OutOfMemoryKills(ctx context.Context, key string, report func(string, time.Time)) error {
	r.mu.Lock()
	if r.oomReports == nil {
		r.oomReports = map[string]func(string, time.Time){}
	}
	r.oomReports[key] = report
	r.mu.Unlock()
	<-ctx.Done()
	r.mu.Lock()
	delete(r.oomReports, key)
	r.mu.Unlock()
	return ctx.Err()
}

// watchingOutOfMemory is true while a watch follows the label key.
func (r *fakeRuntime) watchingOutOfMemory(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.oomReports[key] != nil
}

// killOutOfMemory has the kernel kill the container labelled
// pantalan.database=value for memory at at, and returns once the watch
// has heard of it.
func (r *fakeRuntime) killOutOfMemory(value string, at time.Time) {
	r.kill(domain.DatabaseLabel, value, at)
}

// killAppOutOfMemory is killOutOfMemory of the container labelled
// pantalan.app=value.
func (r *fakeRuntime) killAppOutOfMemory(value string, at time.Time) {
	r.kill(domain.AppLabel, value, at)
}

func (r *fakeRuntime) kill(key, value string, at time.Time) {
	r.mu.Lock()
	report := r.oomReports[key]
	r.mu.Unlock()
	report(value, at)
}

func (r *fakeRuntime) NodeTotals(context.Context) (int, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nodeCPUs, r.nodeMemory, nil
}

// Remove accepts an ID or a name, as docker rm does.
func (r *fakeRuntime) Remove(_ context.Context, idOrName string) error {
	r.mu.Lock()
	id, ok := r.find(idOrName)
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("no such container: %s", idOrName)
	}
	c := r.containers[id]
	delete(r.containers, id)
	r.output.changed()
	r.mu.Unlock()
	if !c.exited {
		r.died([]fakeContainer{c}, "137")
	}
	return nil
}

func (r *fakeRuntime) Upstream(_ context.Context, idOrName string, port int) (string, error) {
	r.mu.Lock()
	id, ok := r.find(idOrName)
	upstream, lookup := r.containers[id].upstream, r.upstreamLookup
	r.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("no such container: %s", idOrName)
	}
	if lookup != nil {
		if err := lookup(id, port); err != nil {
			return "", err
		}
	}
	return upstream, nil
}

type fakeHealth struct {
	mu      sync.Mutex
	checked []string
	check   func(context.Context, service.HTTPProbe) error
}

func (h *fakeHealth) Wait(ctx context.Context, probe service.HTTPProbe) error {
	h.mu.Lock()
	h.checked = append(h.checked, probe.Upstream+probe.Policy.Path)
	check := h.check
	h.mu.Unlock()
	if check != nil {
		return check(ctx, probe)
	}
	return nil
}

// calls is every upstream checked so far, in order.
func (h *fakeHealth) calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.checked)
}

// fakeRouter is the proxy's route table, and the Traffic it counted.
type fakeRouter struct {
	mu      sync.Mutex
	routes  map[string]string
	traffic map[string]service.Traffic // by App, since the last take
}

func newFakeRouter() *fakeRouter { return &fakeRouter{routes: map[string]string{}} }

// served has the proxy count t as the App's Traffic of this minute.
func (r *fakeRouter) served(app string, t service.Traffic) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.traffic == nil {
		r.traffic = map[string]service.Traffic{}
	}
	r.traffic[app] = t
}

func (r *fakeRouter) TakeTraffic() map[string]service.Traffic {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.traffic
	r.traffic = nil
	return t
}

func (r *fakeRouter) SetAppRoutes(table []service.NodeDomain) {
	r.mu.Lock()
	defer r.mu.Unlock()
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

func (r *fakeRouter) RemoveRoute(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.routes, host)
}

// ServeDashboard writes the Dashboard's route as "dashboard".
func (r *fakeRouter) ServeDashboard(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes[host] = "dashboard"
}

// table is a copy of the routes, host to upstream.
func (r *fakeRouter) table() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.routes)
}

// fakeCertificates is the certificate authorities and the certificate
// files they leave. A request waits until the test issues or fails it.
type fakeCertificates struct {
	mu      sync.Mutex
	files   map[string]time.Time              // by hostname and authority: when it expires
	serials map[string]string                 // by hostname and authority: an installed one's serial
	keys    map[string][]byte                 // by hostname and authority: the latest request's key, in PEM
	waiting map[string]chan certificateAnswer // by hostname and authority: the request waiting
	closed  chan struct{}                     // closed when the test ends, ending every request
	// stuck, while not nil, has every call but Obtain wait until it is
	// closed (stick); asked is how many have since it was set. timedOut
	// has them fail at once instead (timeOut).
	stuck    chan struct{}
	asked    int
	timedOut bool
}

type certificateAnswer struct {
	expires time.Time
	err     error
}

func newFakeCertificates(t *testing.T) *fakeCertificates {
	f := &fakeCertificates{files: map[string]time.Time{}, serials: map[string]string{}, keys: map[string][]byte{}, waiting: map[string]chan certificateAnswer{}, closed: make(chan struct{})}
	t.Cleanup(func() { close(f.closed) })
	return f
}

func certificateKey(hostname string, authority domain.CertificateAuthority) string {
	return hostname + " " + string(authority)
}

func (f *fakeCertificates) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	key := certificateKey(hostname, authority)
	answer := make(chan certificateAnswer, 1)
	f.mu.Lock()
	f.waiting[key] = answer
	f.mu.Unlock()
	select {
	case a := <-answer:
		if a.err == nil {
			f.mu.Lock()
			f.files[key] = a.expires
			f.mu.Unlock()
		}
		return a.expires, a.err
	case <-ctx.Done():
		f.mu.Lock()
		if f.waiting[key] == answer {
			delete(f.waiting, key) // a request that ended waits no more
		}
		f.mu.Unlock()
		return time.Time{}, ctx.Err()
	case <-f.closed:
		return time.Time{}, errors.New("test over")
	}
}

func (f *fakeCertificates) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool, error) {
	if err := f.answering(ctx); err != nil {
		return time.Time{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	expires, ok := f.files[certificateKey(hostname, authority)]
	return expires, ok, nil
}

func (f *fakeCertificates) Forget(ctx context.Context, hostname string) error {
	if err := f.answering(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, authority := range []domain.CertificateAuthority{domain.AuthorityLetsEncrypt, domain.AuthorityLetsEncryptStaging, domain.AuthorityCloudflareOriginCA} {
		delete(f.files, certificateKey(hostname, authority))
		delete(f.serials, certificateKey(hostname, authority))
	}
	return nil
}

func (f *fakeCertificates) Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) ([]byte, error) {
	if err := f.answering(ctx); err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{hostname}}, key)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[certificateKey(hostname, authority)] = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}), nil
}

func (f *fakeCertificates) Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (time.Time, error) {
	if err := f.answering(ctx); err != nil {
		return time.Time{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := certificateKey(hostname, authority)
	cert, err := tls.X509KeyPair(chain, f.keys[key])
	if err != nil {
		return time.Time{}, err
	}
	f.files[key], f.serials[key] = cert.Leaf.NotAfter, cert.Leaf.SerialNumber.String()
	return cert.Leaf.NotAfter, nil
}

func (f *fakeCertificates) Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (string, error) {
	if err := f.answering(ctx); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := certificateKey(hostname, authority)
	serial := f.serials[key]
	delete(f.files, key)
	delete(f.serials, key)
	delete(f.keys, key)
	return serial, nil
}

// stick has every call but Obtain wait until release, as on a Node that
// is connected but doesn't answer about its Certificates. The test
// releases it well before the 10s Pantalan waits for an App Node.
func (f *fakeCertificates) stick() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stuck := make(chan struct{})
	f.stuck, f.asked = stuck, 0
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.stuck == stuck {
			if !f.timedOut {
				close(stuck)
			}
			f.stuck, f.timedOut = nil, false
		}
	}
}

// timeOut has every call waiting while it is stuck, and every one after
// until it is released, fail at once, as when Pantalan gives up waiting
// for an App Node: it couldn't be asked.
func (f *fakeCertificates) timeOut() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stuck != nil && !f.timedOut {
		f.timedOut = true
		close(f.stuck)
	}
}

// timesAsked is how many calls were made since it was stuck.
func (f *fakeCertificates) timesAsked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

// answering waits while it is stuck, until it is released or ctx ends.
func (f *fakeCertificates) answering(ctx context.Context) error {
	f.mu.Lock()
	stuck := f.stuck
	if stuck != nil {
		f.asked++
	}
	f.mu.Unlock()
	if stuck == nil {
		return nil
	}
	select {
	case <-stuck:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.timedOut && f.stuck == stuck {
			return errors.New("the Node doesn't answer")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-f.closed:
		return errors.New("test over")
	}
}

// waitAsked waits up to 5s until a call waits for it to be released.
func (f *fakeCertificates) waitAsked(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		f.mu.Lock()
		asked := f.asked
		f.mu.Unlock()
		if asked > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing asked about a Certificate within 5s")
		}
	}
}

// issue answers the request for hostname's Certificate from authority with
// one that expires at expires, waiting up to 5s for the request.
func (f *fakeCertificates) issue(t *testing.T, hostname, authority string, expires time.Time) {
	t.Helper()
	f.answer(t, hostname, authority, certificateAnswer{expires: expires})
}

// fail answers the request for hostname's Certificate from authority with
// the authority's error msg.
func (f *fakeCertificates) fail(t *testing.T, hostname, authority, msg string) {
	t.Helper()
	f.answer(t, hostname, authority, certificateAnswer{err: errors.New(msg)})
}

func (f *fakeCertificates) answer(t *testing.T, hostname, authority string, a certificateAnswer) {
	t.Helper()
	key := certificateKey(hostname, domain.CertificateAuthority(authority))
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		answer, ok := f.waiting[key]
		delete(f.waiting, key)
		f.mu.Unlock()
		if ok {
			answer <- a
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no request for a Certificate for %s from %s within 5s", hostname, authority)
		}
		time.Sleep(time.Millisecond)
	}
}

// renew is autocert renewing hostname's Certificate from authority in the
// background: what is held now expires at expires.
func (f *fakeCertificates) renew(hostname, authority string, expires time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[certificateKey(hostname, domain.CertificateAuthority(authority))] = expires
}

// requested reports whether a request for hostname's Certificate, from
// any authority, is waiting for an answer.
func (f *fakeCertificates) requested(hostname string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key := range f.waiting {
		if strings.HasPrefix(key, hostname+" ") {
			return true
		}
	}
	return false
}

// fakeScheduler queues Deployments without running them; a test runs one
// with seam.runQueued, so it controls when a Deployment moves on.
type fakeScheduler struct {
	mu            sync.Mutex
	queued        []string
	full          bool
	nextAdmission func()
}

func (s *fakeScheduler) setFull(full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.full = full
}

func (s *fakeScheduler) onNextAdmission(admit func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextAdmission = admit
}

func (s *fakeScheduler) Enqueue(id string) error {
	s.mu.Lock()
	if s.full {
		s.mu.Unlock()
		return errors.New("deploy queue is full")
	}
	s.queued = append(s.queued, id)
	admit := s.nextAdmission
	s.nextAdmission = nil
	s.mu.Unlock()
	if admit != nil {
		admit()
	}
	return nil
}

// Run runs nothing: a test runs queued Deployments with seam.runQueued.
func (s *fakeScheduler) Run(ctx context.Context, _ int, _ func(context.Context, string) error, _ *slog.Logger) {
	<-ctx.Done()
}

func (s *fakeScheduler) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := s.queued
	s.queued = nil
	return ids
}

// fakeGitHub is GitHub: Apps created from a manifest wait under a code,
// and each App has at most one installation.
type fakeGitHub struct {
	mu            sync.Mutex
	codes         map[string]service.GitHubApp
	installations map[int64]service.GitHubInstallation
	failure       string                              // non-empty: every call fails with it
	tokens        int                                 // minted so far
	webhooks      map[int64]string                    // each App's webhook
	verifies      map[int64]bool                      // whether each App's webhook verifies TLS
	repos         map[int64][]domain.GitHubRepository // by installation ID
	branches      map[string][]string                 // by "owner/repo", lowercase
	used          []string                            // the tokens lists were asked with
	releases      []service.Release                   // Pantalan's published Releases
	latestFailure string                              // non-empty: asking for latest fails with it
	beforeLatest  func(context.Context)
}

func newFakeGitHub() *fakeGitHub {
	return &fakeGitHub{
		codes: map[string]service.GitHubApp{}, installations: map[int64]service.GitHubInstallation{}, webhooks: map[int64]string{}, verifies: map[int64]bool{},
		repos: map[int64][]domain.GitHubRepository{}, branches: map[string][]string{},
	}
}

// created is GitHub creating app from a manifest: the code it returns.
func (g *fakeGitHub) created(app service.GitHubApp) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	code := fmt.Sprintf("code-%d", len(g.codes))
	g.codes[code] = app
	return code
}

func (g *fakeGitHub) install(appID, id int64, url string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.installations[appID] = service.GitHubInstallation{ID: id, URL: url}
}

func (g *fakeGitHub) uninstall(appID int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.installations, appID)
}

// webhook is where the App's webhook points, "" when never set.
func (g *fakeGitHub) webhook(appID int64) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.webhooks[appID]
}

// verified reports whether the App's webhook verifies TLS.
func (g *fakeGitHub) verified(appID int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.verifies[appID]
}

func (g *fakeGitHub) SetWebhook(_ context.Context, appID int64, privateKey, url string, verifyTLS bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != "" {
		return fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	if !strings.Contains(privateKey, "PRIVATE KEY") {
		return fmt.Errorf("%w: PATCH /app/hook/config: 401 Unauthorized", service.ErrGitHub)
	}
	g.webhooks[appID] = url
	g.verifies[appID] = verifyTLS
	return nil
}

func (g *fakeGitHub) publish(tag string, from ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(from) == 0 {
		from = []string{"v1.2.0"} // the default HTTP seam's installed Release
	}
	g.releases = append(g.releases, service.Release{Tag: tag, From: from})
}

// failLatest has asking for the newest Release fail with failure; ""
// lets it answer again.
func (g *fakeGitHub) failLatest(failure string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.latestFailure = failure
}

func (g *fakeGitHub) PublishedReleases(ctx context.Context, _ string) ([]service.Release, error) {
	if g.beforeLatest != nil {
		g.beforeLatest(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.latestFailure != "" {
		return nil, fmt.Errorf("%w: GET /repos/jimcru21/pantalan/releases: %s", service.ErrGitHub, g.latestFailure)
	}
	return append([]service.Release(nil), g.releases...), nil
}

func (g *fakeGitHub) fail(failure string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failure = failure
}

func (g *fakeGitHub) ConvertManifest(_ context.Context, code string) (service.GitHubApp, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	app, ok := g.codes[code]
	if g.failure != "" || !ok {
		return service.GitHubApp{}, fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	delete(g.codes, code)
	return app, nil
}

// InstallationToken mints "installation-<ID>-<n>", a new one each call.
func (g *fakeGitHub) InstallationToken(_ context.Context, appID int64, privateKey string, installationID int64) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != "" {
		return "", fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	if !strings.Contains(privateKey, "PRIVATE KEY") {
		return "", fmt.Errorf("%w: POST /app/installations/%d/access_tokens: 401 Bad credentials", service.ErrGitHub, installationID)
	}
	if inst, ok := g.installations[appID]; !ok || inst.ID != installationID {
		return "", fmt.Errorf("%w: POST /app/installations/%d/access_tokens: 404 Not Found: %w", service.ErrGitHub, installationID, domain.ErrNotFound)
	}
	g.tokens++
	return fmt.Sprintf("installation-%d-%d", installationID, g.tokens), nil
}

func (g *fakeGitHub) FindInstallation(_ context.Context, appID int64, privateKey string) (service.GitHubInstallation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != "" {
		return service.GitHubInstallation{}, fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	inst, ok := g.installations[appID]
	if !ok || !strings.Contains(privateKey, "PRIVATE KEY") {
		return service.GitHubInstallation{}, fmt.Errorf("installation of App %d: %w", appID, domain.ErrNotFound)
	}
	return inst, nil
}

// setRepos is what installation installationID can read, from now on.
func (g *fakeGitHub) setRepos(installationID int64, repos ...domain.GitHubRepository) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repos[installationID] = repos
}

// setBranches is the branches of the repo fullName ("owner/repo"), from now on.
func (g *fakeGitHub) setBranches(fullName string, names ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.branches[strings.ToLower(fullName)] = names
}

// usedTokens is the token each list was asked with, in order.
func (g *fakeGitHub) usedTokens() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.used)
}

// installationOf is the installation a token InstallationToken minted
// reads, recording its use; 0 for any other token.
func (g *fakeGitHub) installationOf(token string) int64 {
	g.used = append(g.used, token)
	var id, n int64
	if _, err := fmt.Sscanf(token, "installation-%d-%d", &id, &n); err != nil || n > int64(g.tokens) {
		return 0
	}
	return id
}

func (g *fakeGitHub) ListRepositories(_ context.Context, token string) ([]domain.GitHubRepository, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != "" {
		return nil, fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	id := g.installationOf(token)
	if id == 0 {
		return nil, fmt.Errorf("%w: GET /installation/repositories: 401 Bad credentials", service.ErrGitHub)
	}
	return append([]domain.GitHubRepository{}, g.repos[id]...), nil
}

func (g *fakeGitHub) ListBranches(_ context.Context, token, owner, repo string) ([]domain.GitHubBranch, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure != "" {
		return nil, fmt.Errorf("%w: %s", service.ErrGitHub, g.failure)
	}
	full := owner + "/" + repo
	readable := slices.ContainsFunc(g.repos[g.installationOf(token)], func(r domain.GitHubRepository) bool {
		return strings.EqualFold(r.FullName, full)
	})
	if !readable {
		return nil, fmt.Errorf("%w: GET /repos/%s/branches: 404 Not Found", service.ErrGitHub, full)
	}
	branches := []domain.GitHubBranch{}
	for _, name := range g.branches[strings.ToLower(full)] {
		branches = append(branches, domain.GitHubBranch{Name: name})
	}
	return branches, nil
}
