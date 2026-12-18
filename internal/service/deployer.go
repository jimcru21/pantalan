package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"

	"github.com/pantalan/pantalan/internal/domain"
)

type DeployerDeps struct {
	Apps        AppRepository
	Deployments DeploymentRepository
	Source      SourceFetcher
	// GitHub mints the token a github.com repo is fetched with, when a
	// GitHub Connection covers its owner.
	GitHub   *GitHubService
	Builders map[domain.BuildType]Builder
	// Runtime is the first Node's, which builds when there is no Build
	// Node; Runtimes every App Node's.
	Runtime  Runtime
	Runtimes *Runtimes
	Health   HealthChecker
	// Nodes reach an added App Node and run its health checks; nil runs
	// everything on the first Node.
	Nodes *NodeService
	// Turns has a Deployment wait for a Node refresh of its App Node, and
	// a Node refresh for it.
	Turns *Turns
	// Serving is where each App's Domains are served: the Deployer tells
	// it when an App goes live, moves with nothing live or is deleted.
	Serving   *Serving
	Scheduler Scheduler
	// Projects names an App's Project in the Notification of its failed
	// Deployment.
	Projects ProjectRepository
	// Notifications records a Notification for each failed Deployment;
	// nil records none.
	Notifications *NotificationService
	// Upgrades holds Deployments while an Upgrade waits or runs; nil
	// holds none.
	Upgrades *UpgradeService
	DataDir  string // holds builds/ (scratch checkouts) and logs/
	Log      *slog.Logger
	// After is the clock the settle period is timed on; nil is time.After.
	After func(time.Duration) <-chan time.Time
	// BuildLimit is how long a Deployment may build, fetching and
	// building or pulling; 0 is an hour.
	BuildLimit time.Duration
}

// Deployer runs the deploy pipeline: fetch → build (or pull an Image) →
// start → health check → switch traffic → retire the previous container.
// The old container keeps serving until the new one is healthy, so a bad
// deploy never takes an app down.
type Deployer struct {
	deps DeployerDeps
	now  func() time.Time

	mu       sync.Mutex
	appLocks map[string]*sync.Mutex
	// interrupted are, by added App Node, the containers of Deployments
	// a restart cut off there, removed once its Node agent connects.
	// Guarded by mu.
	interrupted map[string][]string
	// starting is read-locked while Start records a Deployment and
	// locked while DeleteApp runs, so no Deployment starts on an App
	// that is being deleted.
	starting sync.RWMutex
	// volumes is held while an App's Volumes change, and while removed
	// Volumes' files are deleted after a go-live.
	volumes sync.Mutex
	// cancels are, by Deployment ID, the runs a worker has taken up, until
	// they start. Guarded by mu.
	cancels map[string]cancelRun
}

// cancelRun cancels a Deployment's run; ended closes once the run has
// ended.
type cancelRun struct {
	cancel context.CancelCauseFunc
	ended  <-chan struct{}
}

// errCancelled ends a Deployment's run the Admin cancelled.
var errCancelled = errors.New("cancelled by the Admin")

func NewDeployer(deps DeployerDeps) *Deployer {
	if deps.After == nil {
		deps.After = time.After
	}
	if deps.BuildLimit == 0 {
		deps.BuildLimit = time.Hour
	}
	return &Deployer{deps: deps, now: time.Now, appLocks: map[string]*sync.Mutex{}, interrupted: map[string][]string{}, cancels: map[string]cancelRun{}}
}

// Start records a queued deployment of ref (the app's branch when empty) and
// hands it to the scheduler. An Image App deploys its Image, or with a
// ref "sha256:<hex>", that digest of its Image's repository.
func (d *Deployer) Start(ctx context.Context, appID, ref string) (domain.Deployment, error) {
	d.starting.RLock()
	defer d.starting.RUnlock()
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return domain.Deployment{}, err
	}
	if app.BuildType == domain.BuildImage {
		switch {
		case ref == "":
			ref = app.Image
		case digestRef.MatchString(ref):
			ref = pinned(app.Image, ref)
		default:
			// Any other ref would pull whatever image it names.
			return domain.Deployment{}, fmt.Errorf("%w: ref is invalid: an Image App deploys its Image or a sha256 digest of it", domain.ErrInvalid)
		}
	} else if ref == "" {
		ref = app.Branch
	}
	return d.enqueue(ctx, domain.Deployment{
		AppID: app.ID, Ref: ref,
		BuildType: app.BuildType, RepoURL: app.RepoURL,
		DockerfilePath: app.DockerfilePath, DockerContext: app.DockerContext, BuildStage: app.BuildStage,
	})
}

// enqueue records dep, given its App, ref and Source, as a new queued
// Deployment and hands it to the scheduler.
func (d *Deployer) enqueue(ctx context.Context, dep domain.Deployment) (domain.Deployment, error) {
	if err := domain.ValidateRef(dep.Ref); err != nil {
		return domain.Deployment{}, err
	}
	dep.ID, dep.Status, dep.CreatedAt = domain.NewID(), domain.DeploymentQueued, d.now().UTC()
	if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return domain.Deployment{}, fmt.Errorf("save deployment: %w", err)
	}
	if err := d.deps.Scheduler.Enqueue(dep.ID); err != nil {
		return domain.Deployment{}, d.finish(ctx, &dep, fmt.Errorf("enqueue: %w", err))
	}
	return dep, nil
}

// Run executes a queued deployment end to end. It is the queue's job handler.
func (d *Deployer) Run(ctx context.Context, deploymentID string) error {
	dep, err := d.deps.Deployments.GetDeployment(ctx, deploymentID)
	if err != nil {
		return err
	}
	app, err := d.deps.Apps.GetApp(ctx, dep.AppID)
	if err != nil {
		return d.finish(ctx, &dep, err)
	}

	unlock := d.lockApp(app.ID)
	defer unlock()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ended := make(chan struct{})
	defer close(ended) // after finish has recorded how it ended
	if taken, err := d.takeUp(ctx, &dep, cancelRun{cancel, ended}); !taken {
		return err // cancelled while it waited for the App
	}
	defer d.forget(dep.ID)

	logs, err := d.createLog(dep.ID)
	if err != nil {
		return d.finish(ctx, &dep, err)
	}
	done, runErr := d.deps.Upgrades.deploying(ctx, logs)
	if runErr == nil {
		defer done()
		runErr = d.run(ctx, app, &dep, logs)
	}
	switch {
	case runErr != nil && context.Cause(ctx) == errCancelled:
		fmt.Fprintln(logs, "==> cancelled by the Admin")
		dep.Status, runErr = domain.DeploymentCancelled, nil
	case runErr != nil && ctx.Err() != nil && dep.Status == domain.DeploymentQueued:
		logs.Close()
		return runErr // Pantalan stops: still queued, it runs after the restart
	case runErr != nil:
		fmt.Fprintf(logs, "==> deployment failed: %v\n", runErr)
		if ctx.Err() != nil {
			// The service is stopping, and its stop signal killed the build
			// too (systemd signals the whole cgroup): say so, not exit 130.
			runErr = errInterrupted
		}
	}
	if err := logs.Close(); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("close log: %w", err))
	}
	return d.finish(ctx, &dep, runErr)
}

func (d *Deployer) run(ctx context.Context, app domain.App, dep *domain.Deployment, logs io.Writer) error {
	// Still queued while it waits, so the wait isn't part of the build.
	node, docker, err := d.deps.Runtimes.awaitProject(ctx, app.ProjectID, logs)
	if err != nil {
		return err
	}
	rt := docker.Runtime
	now := d.now().UTC()
	dep.StartedAt = &now
	dep.NodeID = node.ID
	if node.Added() {
		fmt.Fprintf(logs, "==> deploying on the App Node %s\n", node.Name)
	}
	if err := d.transition(ctx, dep, domain.DeploymentBuilding); err != nil {
		return err
	}
	release := func() {}
	defer func() { release() }()
	// takeTurn takes the Deployment's turn on its App Node, just before its
	// Docker is first used, so a Node refresh there waits for the run's end.
	takeTurn := func(ctx context.Context) error {
		done, err := d.deps.Turns.Deployment(ctx, node, logs)
		if err == nil {
			release = done
		}
		return err
	}
	pulled, err := d.building(ctx, app, dep, node, rt, logs, takeTurn)
	if err != nil {
		return err
	}
	if !pulled {
		if err := takeTurn(ctx); err != nil {
			return err
		}
		if node.Added() {
			if err := d.sendImage(ctx, node, rt, dep.Image, logs); err != nil {
				return err
			}
		}
	}

	if dep.Port, err = d.port(ctx, rt, app, dep.Image); err != nil {
		return err
	}
	fmt.Fprintf(logs, "==> using port %d\n", dep.Port)
	if err := d.startingNow(ctx, dep); err != nil {
		return err
	}
	network, err := d.ensureNetwork(ctx, rt, app.ProjectID)
	if err != nil {
		return err
	}
	// Every container is told its port, unless the App's env vars say.
	env := map[string]string{"PORT": strconv.Itoa(dep.Port)}
	maps.Copy(env, app.Env)
	ctr, err := rt.Start(ctx, ContainerSpec{
		Name:    containerName(app.ID, dep.ID),
		Image:   dep.Image,
		Port:    dep.Port,
		Env:     env,
		Labels:  map[string]string{domain.AppLabel: app.ID, domain.DeploymentLabel: dep.ID},
		Network: network,
		Alias:   domain.InternalName(app.Name),
		Mounts:  mounts(app),
		CPUs:    cpuLimit(app),
		Memory:  memoryLimit(app),
	})
	if err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	dep.ContainerID, dep.Upstream = ctr.ID, ctr.Upstream

	if err := d.healthy(ctx, rt, app.ID, *dep, logs); err != nil {
		d.removeContainer(ctx, rt, ctr.ID)
		return err
	}

	previous, err := d.deps.Deployments.LiveDeployment(ctx, app.ID)
	hasPrevious := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		d.removeContainer(ctx, rt, ctr.ID)
		return fmt.Errorf("find live deployment: %w", err)
	}

	started := app // the App as the container started: its Volumes are what it mounts
	hostnames, app := d.deps.Serving.WentLive(ctx, app, *dep, previous)
	dep.Status = domain.DeploymentLive
	// The out-of-memory notice was about the container this one replaces.
	if err := d.deps.Apps.SetAppOutOfMemory(ctx, app.ID, nil); err != nil {
		d.deps.Log.Error("clear the out-of-memory notice", "app", app.ID, "err", err)
	}
	if node.Added() {
		fmt.Fprintf(logs, "==> live on the App Node %s\n", node.Name)
	}
	switch {
	case len(hostnames) > 0:
		fmt.Fprintf(logs, "==> live at %s\n", strings.Join(hostnames, ", "))
	case slices.ContainsFunc(app.Domains, domain.Domain.Serves):
		fmt.Fprintln(logs, "==> live, but every Domain that serves the App is off")
	default:
		fmt.Fprintln(logs, "==> live, private: the App has no Domain")
	}

	if hasPrevious {
		d.retire(ctx, previous)
	}
	// Asking for a new revision means the Admin wants it running. After
	// retire: a Stop of the previous Deployment records stopped only while
	// it is still live, so it can't land after this.
	if err := d.deps.Apps.SetAppRunState(ctx, app.ID, domain.AppRunning, ""); err != nil {
		d.deps.Log.Error("record the App running", "app", app.ID, "err", err)
	}
	d.dropRemovedVolumes(ctx, rt, started)
	return nil
}

// takeUp reads dep again, as it may have been cancelled while it waited
// for its App, and unless it was, lets c cancel it until it starts.
func (d *Deployer) takeUp(ctx context.Context, dep *domain.Deployment, c cancelRun) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	stored, err := d.deps.Deployments.GetDeployment(ctx, dep.ID)
	if err != nil || stored.Status == domain.DeploymentCancelled {
		return false, err
	}
	*dep = stored
	d.cancels[dep.ID] = c
	return true, nil
}

// startingNow moves dep on to starting, after which it can't be
// cancelled: one cancelled first returns errCancelled.
func (d *Deployer) startingNow(ctx context.Context, dep *domain.Deployment) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if context.Cause(ctx) == errCancelled {
		return errCancelled
	}
	delete(d.cancels, dep.ID)
	return d.transition(ctx, dep, domain.DeploymentStarting)
}

// forget drops Deployment id's run from those that can be cancelled.
func (d *Deployer) forget(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.cancels, id)
}

// Cancel cancels one of an App's Deployments that is queued or building,
// and returns it once it has ended cancelled: its build stops, wherever
// it runs, and a queued one never runs. Any other Deployment is refused
// (domain.ErrConflict).
func (d *Deployer) Cancel(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	if _, err := d.Get(ctx, appID, deploymentID); err != nil {
		return domain.Deployment{}, err
	}
	ended, err := d.cancel(ctx, deploymentID)
	if err != nil {
		return domain.Deployment{}, err
	}
	if ended != nil {
		select {
		case <-ended:
		case <-ctx.Done():
			return domain.Deployment{}, ctx.Err()
		}
	}
	dep, err := d.Get(ctx, appID, deploymentID)
	if err == nil && dep.Status != domain.DeploymentCancelled {
		// Its run ended some other way just as it was cancelled.
		err = notCancellable(dep)
	}
	return dep, err
}

// cancel cancels Deployment id: through its run, whose end it returns,
// once a worker has taken it up, else as it is stored, queued.
func (d *Deployer) cancel(ctx context.Context, id string) (ended <-chan struct{}, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if run, ok := d.cancels[id]; ok {
		run.cancel(errCancelled)
		return run.ended, nil
	}
	dep, err := d.deps.Deployments.GetDeployment(ctx, id)
	if err != nil {
		return nil, err
	}
	if dep.Status != domain.DeploymentQueued {
		return nil, notCancellable(dep)
	}
	now := d.now().UTC()
	dep.Status, dep.FinishedAt = domain.DeploymentCancelled, &now
	if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return nil, fmt.Errorf("save deployment: %w", err)
	}
	return nil, nil
}

// notCancellable refuses to cancel dep: it has reached starting, or ended.
func notCancellable(dep domain.Deployment) error {
	return fmt.Errorf("%w: the Deployment is already %s", domain.ErrConflict, dep.Status)
}

// errBuildLimit ends a Deployment's building stage that ran past BuildLimit.
var errBuildLimit = errors.New("the build time limit passed")

// building pulls dep's Image into rt, node's Docker, or fetches and
// builds its repository, within BuildLimit: one that runs longer is
// stopped and fails with the time-limit message. pulled says rt has the
// image: it pulled it, from the Image's registry or the Build Node's,
// having called takeTurn first, whose wait BuildLimit doesn't count.
func (d *Deployer) building(ctx context.Context, app domain.App, dep *domain.Deployment, node domain.Node, rt Runtime, logs io.Writer, takeTurn func(context.Context) error) (pulled bool, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	clock := startBuildClock(d.deps.BuildLimit, func() { cancel(errBuildLimit) })
	defer clock.timer.Stop()
	take := func(ctx context.Context) error {
		defer clock.pause()()
		return takeTurn(ctx)
	}
	if dep.BuildType != domain.BuildImage {
		pulled, err = d.build(ctx, app, dep, node, rt, logs, clock, take)
	} else if err = take(ctx); err == nil {
		dep.Image = localImage(app.ID, dep.ID)
		fmt.Fprintf(logs, "==> pulling %s\n", dep.Ref)
		var digest string
		if digest, err = rt.Pull(ctx, dep.Ref, registryLogin(app, dep.Ref), dep.Image, logs); err == nil {
			dep.Commit, pulled = digest, true
		} else {
			err = fmt.Errorf("pull: %w", err)
		}
	}
	if err != nil && context.Cause(ctx) == errBuildLimit {
		err = fmt.Errorf("the build took longer than %s, its time limit", limitText(d.deps.BuildLimit))
	}
	return pulled, err
}

// limitText is limit as the time-limit message says it: 1h0m0s reads
// 1h, 10m0s 10m.
func limitText(limit time.Duration) string {
	s := limit.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// buildClock times a Deployment's building stage against BuildLimit,
// not counting the time it is paused: while it waits for the Build Node
// or its App Node to be brought up to date, which is queueing, not
// building.
type buildClock struct {
	timer *time.Timer

	mu     sync.Mutex
	left   time.Duration // of the limit, as of since
	since  time.Time
	paused time.Duration // in all
}

// startBuildClock starts a clock that calls out once limit has run.
func startBuildClock(limit time.Duration, out func()) *buildClock {
	return &buildClock{timer: time.AfterFunc(limit, out), left: limit, since: time.Now()}
}

// pause stops the clock until resume.
func (c *buildClock) pause() (resume func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.timer.Stop() {
		return func() {} // the limit has passed
	}
	at := time.Now()
	c.left -= at.Sub(c.since)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.since = time.Now()
		c.paused += c.since.Sub(at)
		c.timer.Reset(c.left)
	}
}

// pausedFor is how long the clock has been paused, in all.
func (c *buildClock) pausedFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

// appRuntime is the Runtime of the App Node app's Project runs on.
func (d *Deployer) appRuntime(ctx context.Context, app domain.App) (Runtime, error) {
	_, docker, err := d.deps.Runtimes.Project(ctx, app.ProjectID)
	return docker.Runtime, err
}

// runtimeOn is the Runtime of App Node id, "" being the first Node.
func (d *Deployer) runtimeOn(ctx context.Context, id string) (Runtime, error) {
	_, docker, err := d.deps.Runtimes.Docker(ctx, id)
	return docker.Runtime, err
}

// sendImage moves image, built into the first Node's Docker, to added App
// Node node's, through Pantalan and its Node agent's link.
func (d *Deployer) sendImage(ctx context.Context, node domain.Node, to Runtime, image string, logs io.Writer) error {
	fmt.Fprintf(logs, "==> sending the image to the App Node %s\n", node.Name)
	start := time.Now()
	r, w := io.Pipe()
	saved := make(chan error, 1)
	go func() {
		err := d.deps.Runtime.SaveImage(ctx, image, w)
		w.CloseWithError(err)
		saved <- err
	}()
	var sent atomic.Int64
	err := to.LoadImage(ctx, counted{r, &sent})
	r.CloseWithError(err) // a load that stopped early stops the save
	if err := errors.Join(<-saved, err); err != nil {
		return fmt.Errorf("send the image to the App Node %s: %w", node.Name, err)
	}
	fmt.Fprintf(logs, "==> sending the image to the App Node %s took %s: %s\n", node.Name,
		time.Since(start).Round(100*time.Millisecond), humanize.Bytes(uint64(sent.Load())))
	// A rollback builds again, so the first Node has no use for its copy.
	if err := d.deps.Runtime.RemoveImage(context.WithoutCancel(ctx), image); err != nil {
		d.deps.Log.Warn("remove the image sent to an App Node", "image", image, "err", err)
	}
	return nil
}

// settlePeriod is how long the container of an App with no serving
// Domain must keep running for its Deployment to go live.
const settlePeriod = 5 * time.Second

// healthy waits until dep's container is fit to go live. An App with a
// serving Domain (on or off) must answer HTTP. One with none may never
// answer HTTP, so its container need only keep running through
// settlePeriod. The Domains are read now, as they may have changed while
// the Deployment built.
func (d *Deployer) healthy(ctx context.Context, rt Runtime, appID string, dep domain.Deployment, logs io.Writer) error {
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return fmt.Errorf("read the app's domains: %w", err)
	}
	if slices.ContainsFunc(app.Domains, domain.Domain.Serves) {
		fmt.Fprintf(logs, "==> waiting for %s to become healthy\n", dep.Upstream)
		if err := d.waitHealthy(ctx, dep); err != nil {
			return fmt.Errorf("health check on port %d: %w", dep.Port, err)
		}
		return nil
	} else {
		fmt.Fprintln(logs, "==> skipping the HTTP health check: the App has no serving Domain")
	}
	fmt.Fprintf(logs, "==> waiting %s for the container to keep running\n", settlePeriod)
	select {
	case <-d.deps.After(settlePeriod):
	case <-ctx.Done():
		return ctx.Err()
	}
	running, err := rt.Running(ctx, dep.ContainerID)
	if err != nil {
		return fmt.Errorf("check the container is running: %w", err)
	}
	if !running {
		return fmt.Errorf("the container stopped within %s of starting", settlePeriod)
	}
	return nil
}

// waitHealthy waits until dep's upstream answers HTTP: on the first Node
// from here, and on an added App Node by its Node agent, since the
// upstream is on that Node's loopback.
func (d *Deployer) waitHealthy(ctx context.Context, dep domain.Deployment) error {
	if domain.IsFirstNode(dep.NodeID) {
		return d.deps.Health.Wait(ctx, dep.Upstream)
	}
	link, err := d.deps.Nodes.link(dep.NodeID)
	if err != nil {
		return err
	}
	return link.WaitHealthy(ctx, dep.Upstream)
}

// build fetches dep.Ref of dep's repository and builds it into
// dep.Image as dep's Source says, recording the commit it built. pulled
// says rt, node's Docker, has pulled it from the Build Node's registry,
// having called takeTurn first.
func (d *Deployer) build(ctx context.Context, app domain.App, dep *domain.Deployment, node domain.Node, rt Runtime, logs io.Writer, clock *buildClock, takeTurn func(context.Context) error) (pulled bool, err error) {
	builder, ok := d.deps.Builders[dep.BuildType]
	if !ok {
		return false, fmt.Errorf("no builder for build type %q", dep.BuildType)
	}

	dir := d.buildDir(dep.ID)
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			d.deps.Log.Warn("remove build dir", "dir", dir, "err", err)
		}
	}()

	fmt.Fprintf(logs, "==> fetching %s at %s\n", dep.RepoURL, dep.Ref)
	commit, err := d.fetch(ctx, dep.RepoURL, dep.Ref, dir)
	if err != nil {
		return false, fmt.Errorf("fetch source: %w", err)
	}
	dep.Commit = commit
	dep.Image = localImage(app.ID, dep.ID)

	fmt.Fprintf(logs, "==> building %s (%s) with %s\n", dep.Image, commit, dep.BuildType)
	req := BuildRequest{
		AppID: app.ID, Dir: dir, Image: dep.Image, Logs: logs, Env: app.Env,
		DockerfilePath: dep.DockerfilePath, DockerContext: dep.DockerContext, BuildStage: dep.BuildStage,
		Node: node, Runtime: rt, takeTurn: takeTurn, pulled: func() { pulled = true }, pause: clock.pause,
	}
	start, paused := time.Now(), clock.pausedFor()
	err = builder.Build(ctx, req)
	took := time.Since(start) - (clock.pausedFor() - paused)
	fmt.Fprintf(logs, "==> the build took %s\n", took.Round(100*time.Millisecond))
	if err != nil {
		return false, fmt.Errorf("build: %w", err)
	}
	return pulled, nil
}

// fetch checks out ref of repoURL into dir. A GitHub repo whose owner
// has an installed GitHub Connection is read with a fresh token; any
// other repo, as anyone may.
func (d *Deployer) fetch(ctx context.Context, repoURL, ref, dir string) (string, error) {
	owner, repo, ok := domain.GitHubRepo(repoURL)
	if !ok {
		return d.deps.Source.Fetch(ctx, repoURL, ref, dir, "")
	}
	token, err := d.deps.GitHub.OwnerToken(ctx, owner)
	if err == nil {
		var commit string
		if commit, err = d.deps.Source.Fetch(ctx, repoURL, ref, dir, token); err == nil {
			return commit, nil
		}
	}
	return "", fmt.Errorf("no GitHub Connection can read %s/%s: %w", owner, repo, err)
}

// defaultPort is the port an App listens on when nothing says otherwise.
const defaultPort = 3000

// port picks the port app's container listens on: the App's port, else
// its PORT env var, else the one port its image exposes, else
// defaultPort. An image exposing several is an error: Pantalan never
// guesses between them.
func (d *Deployer) port(ctx context.Context, rt Runtime, app domain.App, image string) (int, error) {
	if app.Port != 0 {
		return app.Port, nil
	}
	if v, ok := app.Env["PORT"]; ok {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return 0, fmt.Errorf("the PORT env var %q is not a port: set the App's port", v)
		}
		return p, nil
	}
	exposed, err := rt.ExposedPorts(ctx, image)
	if err != nil {
		return 0, fmt.Errorf("read the image's exposed ports: %w", err)
	}
	switch len(exposed) {
	case 0:
		return defaultPort, nil
	case 1:
		return exposed[0], nil
	}
	return 0, fmt.Errorf("the image exposes ports %v: set the App's port", exposed)
}

// Reconnect moves an App's live container to match an edit that moves
// the App to another Project or changes its Internal name, then saves
// the edit (save), with no restart: off before's network, onto after's
// (made if missing) under after's Internal name.
//
// It refuses, and changes nothing, while a Deployment of the App is
// queued, building or starting (domain.ErrConflict, so the incoming
// container never joins the old network; no Deployment starts while it
// runs), and when another App in after's Project has its Internal name.
// When Docker refuses, nothing is saved and it returns a
// domain.ErrConflict about project_id. When the save fails, the
// container is put back where it was.
func (d *Deployer) Reconnect(ctx context.Context, before, after domain.App, save func() error) error {
	d.starting.Lock()
	defer d.starting.Unlock()

	if err := d.notInFlight(ctx, before); err != nil {
		return err
	}
	if err := d.internalNameFree(ctx, after); err != nil {
		return err
	}
	live, err := d.deps.Deployments.LiveDeployment(ctx, before.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("find live deployment: %w", err)
	}
	var rt Runtime
	if live.ID != "" {
		rt, err = d.runtimeOn(ctx, live.NodeID)
	} else {
		rt, err = d.appRuntime(ctx, after)
	}
	if err != nil {
		return err
	}
	from := networkName(before.ProjectID)
	to, err := d.ensureNetwork(ctx, rt, after.ProjectID)
	if err != nil {
		return domain.ConflictingField("project_id", err.Error())
	}
	if err := d.moveContainer(ctx, rt, live.ContainerID, from, to, domain.InternalName(before.Name), domain.InternalName(after.Name)); err != nil {
		return domain.ConflictingField("project_id", err.Error())
	}
	if err := save(); err != nil {
		back := d.moveContainer(context.WithoutCancel(ctx), rt, live.ContainerID, to, from, domain.InternalName(after.Name), domain.InternalName(before.Name))
		if back != nil {
			return errors.Join(err, fmt.Errorf("put the container back on %s: %w", from, back))
		}
		return err
	}
	return nil
}

// Move moves an App to a Project on another App Node than before's, then
// saves the edit (save): its live revision, if it has one, is deployed
// there anew, and its old container keeps serving until the new one is
// live, then is removed from the Node it ran on.
//
// It refuses (domain.ErrConflict), and changes nothing, an App with
// Volumes, whose files would stay behind, and as Reconnect does, while a
// Deployment of the App is in flight or another App in after's Project
// has its Internal name.
func (d *Deployer) Move(ctx context.Context, before, after domain.App, save func() error) error {
	d.starting.Lock()
	defer d.starting.Unlock()
	d.volumes.Lock() // so no Volume is added while it moves
	defer d.volumes.Unlock()

	now, err := d.deps.Apps.GetApp(ctx, before.ID)
	if err != nil {
		return err
	}
	if len(now.Volumes) > 0 {
		return domain.ConflictingField("project_id", "the App has Volumes, whose files can't move to another App Node; remove them, and deploy, first")
	}
	if err := d.notInFlight(ctx, before); err != nil {
		return err
	}
	if err := d.internalNameFree(ctx, after); err != nil {
		return err
	}
	live, err := d.deps.Deployments.LiveDeployment(ctx, before.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("find live deployment: %w", err)
	}
	if err := save(); err != nil {
		return err
	}
	if live.ID == "" {
		moved := now
		moved.ProjectID = after.ProjectID
		d.deps.Serving.Moved(ctx, moved)
		return nil
	}
	// Its DNS records and Certificates move along with its routes, once
	// it is live there.
	_, err = d.again(ctx, live)
	return err
}

// notInFlight refuses (domain.ErrConflict) while a Deployment of app is
// queued, building or starting.
func (d *Deployer) notInFlight(ctx context.Context, app domain.App) error {
	deps, err := d.deps.Deployments.ListDeployments(ctx, app.ID)
	if err != nil {
		return fmt.Errorf("deployments of %s: %w", app.ID, err)
	}
	for _, dep := range deps {
		switch dep.Status {
		case domain.DeploymentQueued, domain.DeploymentBuilding, domain.DeploymentStarting:
			return fmt.Errorf("%w: Deployment %s of %s is %s; wait for the Deployment to finish",
				domain.ErrConflict, dep.ID, app.Name, dep.Status)
		}
	}
	return nil
}

// internalNameFree refuses app when another App in its Project has its
// Internal name. The store refuses it too, but only once Docker has moved.
func (d *Deployer) internalNameFree(ctx context.Context, app domain.App) error {
	apps, err := d.deps.Apps.ListApps(ctx)
	if err != nil {
		return err
	}
	name := domain.InternalName(app.Name)
	for _, a := range apps {
		if a.ID != app.ID && a.ProjectID == app.ProjectID && domain.InternalName(a.Name) == name {
			return domain.ConflictingField("name", fmt.Sprintf("app %s in this Project has the Internal name %s", a.Name, name))
		}
	}
	return nil
}

// moveContainer takes the container with ID id, if any (""), off network
// from and onto network to under alias toAlias. A container that can't
// join is put back on from under fromAlias.
func (d *Deployer) moveContainer(ctx context.Context, rt Runtime, id, from, to, fromAlias, toAlias string) error {
	if id == "" {
		return nil
	}
	if err := rt.Disconnect(ctx, from, id); err != nil {
		return err
	}
	if err := rt.Connect(ctx, to, id, toAlias); err != nil {
		if undo := rt.Connect(context.WithoutCancel(ctx), from, id, fromAlias); undo != nil {
			return errors.Join(err, fmt.Errorf("put the container back on %s: %w", from, undo))
		}
		return err
	}
	return nil
}

func (d *Deployer) List(ctx context.Context, appID string) ([]domain.Deployment, error) {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return nil, err
	}
	return d.deps.Deployments.ListDeployments(ctx, appID)
}

// Get returns one of an App's Deployments. A Deployment of another App is
// not found, so a Deployment is only ever addressed under its own App.
func (d *Deployer) Get(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return domain.Deployment{}, err
	}
	dep, err := d.deps.Deployments.GetDeployment(ctx, deploymentID)
	if err != nil {
		return domain.Deployment{}, err
	}
	if dep.AppID != appID {
		return domain.Deployment{}, fmt.Errorf("deployment %s of app %s: %w", deploymentID, appID, domain.ErrNotFound)
	}
	return dep, nil
}

// Redeploy starts a new Deployment of the exact commit (for an Image, the
// digest) an earlier Deployment of the App resolved, from the Source that
// Deployment ran, whatever the App's Source is now. That is how an App
// rolls back. The earlier Deployment is left as it is, so the history
// shows the rollback. A Deployment that never got as far as resolving a
// commit or digest can't be redeployed.
func (d *Deployer) Redeploy(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	d.starting.RLock()
	defer d.starting.RUnlock()
	earlier, err := d.Get(ctx, appID, deploymentID)
	if err != nil {
		return domain.Deployment{}, err
	}
	return d.again(ctx, earlier)
}

// again queues a new Deployment of the commit (or digest) earlier
// resolved, from earlier's Source.
func (d *Deployer) again(ctx context.Context, earlier domain.Deployment) (domain.Deployment, error) {
	revision, ref := "commit", earlier.Commit
	if earlier.BuildType == domain.BuildImage {
		revision, ref = "digest", pinned(earlier.Ref, earlier.Commit)
	}
	if earlier.Commit == "" {
		return domain.Deployment{}, fmt.Errorf("%w: Deployment %s never resolved a %s, so there is no %[3]s to redeploy",
			domain.ErrConflict, earlier.ID, revision)
	}
	return d.enqueue(ctx, domain.Deployment{
		AppID: earlier.AppID, Ref: ref,
		BuildType: earlier.BuildType, RepoURL: earlier.RepoURL,
		DockerfilePath: earlier.DockerfilePath, DockerContext: earlier.DockerContext, BuildStage: earlier.BuildStage,
	})
}

// State works out where app stands from its Deployments.
func (d *Deployer) State(ctx context.Context, app domain.App) (domain.AppState, error) {
	deps, err := d.deps.Deployments.ListDeployments(ctx, app.ID)
	if err != nil || len(deps) == 0 {
		return app.State(nil, false), err
	}
	live := slices.ContainsFunc(deps, func(dep domain.Deployment) bool { return dep.Status == domain.DeploymentLive })
	return app.State(&deps[0], live), nil
}

// LiveApps is the set of Apps, by ID, that have a live Deployment.
func (d *Deployer) LiveApps(ctx context.Context) (map[string]bool, error) {
	deps, err := d.deps.Deployments.LiveDeployments(ctx)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(deps))
	for _, dep := range deps {
		live[dep.AppID] = true
	}
	return live, nil
}

// Latest returns every App's newest Deployment, by App ID. An App with no
// Deployments has no entry.
func (d *Deployer) Latest(ctx context.Context) (map[string]domain.Deployment, error) {
	deps, err := d.deps.Deployments.LatestDeployments(ctx)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]domain.Deployment, len(deps))
	for _, dep := range deps {
		latest[dep.AppID] = dep
	}
	return latest, nil
}

// OpenLog opens a deployment's build log. Looking the deployment up first
// means only IDs from the store, never raw user input, reach the filesystem.
func (d *Deployer) OpenLog(ctx context.Context, deploymentID string) (*os.File, error) {
	if _, err := d.deps.Deployments.GetDeployment(ctx, deploymentID); err != nil {
		return nil, err
	}
	f, err := os.Open(d.logPath(deploymentID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("logs for %s: %w", deploymentID, domain.ErrNotFound)
	}
	return f, err
}

func (d *Deployer) transition(ctx context.Context, dep *domain.Deployment, status domain.DeploymentStatus) error {
	dep.Status = status
	if err := d.deps.Deployments.SaveDeployment(ctx, *dep); err != nil {
		return fmt.Errorf("save deployment: %w", err)
	}
	return nil
}

// finish records dep's final state and returns runErr joined with any error
// from saving it. It ignores ctx cancellation so a deploy interrupted by
// shutdown is still recorded as failed.
func (d *Deployer) finish(ctx context.Context, dep *domain.Deployment, runErr error) error {
	now := d.now().UTC()
	dep.FinishedAt = &now
	if runErr != nil {
		dep.Status = domain.DeploymentFailed
		dep.Error = runErr.Error()
	}
	if err := d.deps.Deployments.SaveDeployment(context.WithoutCancel(ctx), *dep); err != nil {
		return errors.Join(runErr, fmt.Errorf("save deployment: %w", err))
	}
	if runErr != nil {
		d.notifyFailed(context.WithoutCancel(ctx), *dep)
	}
	return runErr
}

// notifyFailed records the Notification of dep's failure. An App that is
// gone, deleted while it deployed, notifies nothing.
func (d *Deployer) notifyFailed(ctx context.Context, dep domain.Deployment) {
	if d.deps.Notifications == nil {
		return
	}
	app, err := d.deps.Apps.GetApp(ctx, dep.AppID)
	if err != nil {
		d.deps.Log.Warn("no notification of a failed deployment", "deployment", dep.ID, "err", err)
		return
	}
	project := projectName(ctx, d.deps.Projects, app.ProjectID)
	subject := domain.NotificationSubject{ID: app.ID, Name: app.Name, ProjectID: app.ProjectID, ProjectName: project}
	message := fmt.Sprintf("%s in %s failed to deploy: %s", app.Name, project, dep.Error)
	if err := d.deps.Notifications.Notify(ctx, domain.NotificationDeploymentFailed, subject, message); err != nil {
		d.deps.Log.Error("notify of a failed deployment", "deployment", dep.ID, "err", err)
	}
}

// WatchOutOfMemory records each out-of-memory kill in an App's container,
// which Docker then restarts, as its notice, and notifies of it, until
// ctx ends.
// shortcut: a kill while Pantalan isn't watching (it is down, or Docker's event stream broke) is missed; replay docker events --since if that bites.
func (d *Deployer) WatchOutOfMemory(ctx context.Context) {
	d.WatchOutOfMemoryOn(ctx, d.deps.Runtime)
}

// WatchOutOfMemoryOn is WatchOutOfMemory on an App Node's Runtime rt.
func (d *Deployer) WatchOutOfMemoryOn(ctx context.Context, rt Runtime) {
	watchOutOfMemory(ctx, rt, d.deps.Log, d.deps.After, domain.AppLabel, d.deps.Apps.SetAppOutOfMemory, func(id string) {
		d.notifyOutOfMemory(ctx, id)
	})
}

// notifyOutOfMemory records the Notification of the App's out-of-memory
// kill; its subject is the App, its AppID set so it links to the App.
func (d *Deployer) notifyOutOfMemory(ctx context.Context, appID string) {
	if d.deps.Notifications == nil {
		return
	}
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return
	}
	project := projectName(ctx, d.deps.Projects, app.ProjectID)
	subject := domain.NotificationSubject{ID: app.ID, Name: app.Name, ProjectID: app.ProjectID, ProjectName: project, AppID: app.ID}
	if err := d.deps.Notifications.Notify(ctx, domain.NotificationOutOfMemory, subject, app.Name+" in "+project+" was killed for running out of memory"); err != nil {
		d.deps.Log.Error("notify of an out-of-memory kill", "app", app.ID, "err", err)
	}
}

// retire marks dep superseded and removes its container, on the App
// Node it ran on.
func (d *Deployer) retire(ctx context.Context, dep domain.Deployment) {
	dep.Status = domain.DeploymentSuperseded
	if err := d.deps.Deployments.SaveDeployment(context.WithoutCancel(ctx), dep); err != nil {
		d.deps.Log.Error("mark deployment superseded", "deployment", dep.ID, "err", err)
	}
	rt, err := d.runtimeOn(ctx, dep.NodeID)
	if err != nil {
		d.deps.Log.Warn("remove container", "container", dep.ContainerID, "err", err)
		return
	}
	d.removeContainer(ctx, rt, dep.ContainerID)
}

func (d *Deployer) removeContainer(ctx context.Context, rt Runtime, id string) {
	if err := rt.Remove(context.WithoutCancel(ctx), id); err != nil {
		d.deps.Log.Warn("remove container", "container", id, "err", err)
	}
}

// lockApp serialises deployments of one app, so two concurrent deploys cannot
// both believe they replaced the same live container.
func (d *Deployer) lockApp(appID string) (unlock func()) {
	d.mu.Lock()
	l, ok := d.appLocks[appID]
	if !ok {
		l = &sync.Mutex{}
		d.appLocks[appID] = l
	}
	d.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// buildDir is the scratch checkout of a deployment, removed when its run ends.
func (d *Deployer) buildDir(deploymentID string) string {
	return filepath.Join(d.deps.DataDir, "builds", deploymentID)
}

// containerName is the Docker name of a deployment's container. It is known
// before the container exists, so cleanup can find a container whose ID was
// never recorded.
func containerName(appID, deploymentID string) string {
	return fmt.Sprintf("pantalan-%s-%s", appID, deploymentID)
}

// ensureNetwork makes the network of the Project with ID projectID,
// unless it exists, and returns its name.
func (d *Deployer) ensureNetwork(ctx context.Context, rt Runtime, projectID string) (string, error) {
	name := networkName(projectID)
	return name, rt.EnsureNetwork(ctx, name, map[string]string{domain.ProjectLabel: projectID})
}

// networkName is the Docker network of the Project with ID projectID,
// made when a container first needs it and removed with the Project.
func networkName(projectID string) string {
	return "pantalan-" + projectID
}

// digestRef is the one ref an Image App takes: a digest of its Image.
var digestRef = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// pinned is digest of the repository of the image reference image.
func pinned(image, digest string) string {
	return domain.ImageName(image) + "@" + digest
}

// registryLogin is the login a pull of ref, for app, logs in with: app's
// own, only while app's Image is on ref's registry. A rollback to an
// Image app no longer has, on another registry, pulls anonymously, so no
// registry ever receives a login meant for another.
func registryLogin(app domain.App, ref string) RegistryLogin {
	if app.BuildType != domain.BuildImage || domain.ImageRegistry(app.Image) != domain.ImageRegistry(ref) {
		return RegistryLogin{}
	}
	return RegistryLogin{Username: app.RegistryUsername, Password: app.RegistryPassword}
}

// imageRepository is the Docker repository of an App's images, one tag
// per Deployment.
func imageRepository(appID string) string {
	return "pantalan/" + appID
}

// localImage is the local tag of a Deployment's image.
func localImage(appID, deploymentID string) string {
	return imageRepository(appID) + ":" + deploymentID
}

func (d *Deployer) logPath(deploymentID string) string {
	return filepath.Join(d.deps.DataDir, "logs", deploymentID+".log")
}

func (d *Deployer) createLog(deploymentID string) (*os.File, error) {
	path := d.logPath(deploymentID)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create log: %w", err)
	}
	return f, nil
}

// cpuLimit and memoryLimit are the App's Limits as its container takes
// them: CPUs and bytes, 0 for none.
func cpuLimit(app domain.App) float64 {
	if app.CPULimit == nil {
		return 0
	}
	return *app.CPULimit
}

func memoryLimit(app domain.App) int64 {
	if app.MemoryLimitMB == nil {
		return 0
	}
	return *app.MemoryLimitMB << 20
}
