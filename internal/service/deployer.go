package service

import (
	"cmp"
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
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type DeployerDeps struct {
	Apps                  AppRepository
	Deployments           DeploymentRepository
	RecordLocalImage      func(context.Context, domain.Deployment) error
	RecoverGitImage       func(context.Context, BuildRequest, []string, func(string) error) error
	Recovery              *RecoveryMode
	VolumeCaptures        VolumeCaptureStore
	VolumeSets            VolumeSetStore
	VolumeBackupKeys      *InstallationBackupKeyService
	VolumeBackups         VolumeBackupStore
	VolumeBackupSchedules VolumeBackupScheduleStore
	BackupDestinations    BackupDestinations
	VolumeBackupUpload    VersionedBackupUploader
	SealVolumeBackup      SealVolumeBackup
	VolumeBackupWorker    func(func(context.Context)) bool
	// ExpectVolumeCaptureStop suppresses a Crash for the accepted stop.
	ExpectVolumeCaptureStop func(container string) func()
	Source                  SourceFetcher
	// GitHub mints the token a github.com repo is fetched with, when a
	// GitHub Connection covers its owner.
	GitHub   *GitHubService
	Builders map[domain.BuildType]Builder
	// Runtime is the first Node's, whose out-of-memory kills
	// WatchOutOfMemory watches; AppNodes reach the App Node a Deployment
	// runs on.
	Runtime  Runtime
	AppNodes *AppNodes
	Private  *PrivateApps
	// Nodes say whether a Node whose Node agent connects is an App Node
	// (Reached).
	Nodes *NodeService
	// Turns has a Deployment wait for an Upgrade and for a Node refresh of
	// its App Node, and each of them for it.
	Turns *Turns
	// Serving is where each App's Domains are served: the Deployer tells
	// it when an App goes live, changes upstream or is deleted.
	Serving   *Serving
	Scheduler Scheduler
	// Projects names an App's Project in the Notification of its failed
	// Deployment.
	Projects ProjectRepository
	// Notifications records a Notification for each failed Deployment;
	// nil records none.
	Notifications *NotificationService
	DataDir       string // holds builds/ (scratch checkouts) and logs/
	Log           *slog.Logger
	Now           func() time.Time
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
	// Exclusive App Volume operations, guarded by starting.
	volumeOperations map[string]chan struct{}
	// History mutations and worker admission, never held over capture or upload.
	volumeBackupMu     sync.Mutex
	volumeBackupActive map[string]bool
	volumeScheduleMu   sync.Mutex
	volumeCaptureMu    sync.Mutex
	volumeCaptureNodes map[string]bool
	// Initial Setup admissions gate a worker until its queued row exists.
	initialAdmissions sync.Map
	// volumes is held while an App's Volumes change, and while removed
	// Volumes' files are deleted after a go-live.
	volumes sync.Mutex
	// A move is still retiring its old routes and container after the live
	// row switches. Do not let placement changes or deletion race that work.
	cutoverMoves sync.Map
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
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Deployer{deps: deps, now: time.Now, appLocks: map[string]*sync.Mutex{}, volumeOperations: map[string]chan struct{}{}, volumeBackupActive: map[string]bool{}, volumeCaptureNodes: map[string]bool{}, interrupted: map[string][]string{}, cancels: map[string]cancelRun{}}
}

// Start records a queued deployment of ref (the app's branch when empty) and
// hands it to the scheduler. An Image App deploys its Image, or with a
// ref "sha256:<hex>", that digest of its Image's repository.
func (d *Deployer) Start(ctx context.Context, appID, ref string, noCache bool) (domain.Deployment, error) {
	return d.startDeployment(ctx, appID, ref, noCache, false)
}

// StartFromPush cannot activate an App left stopped by Volume Restore.
func (d *Deployer) StartFromPush(ctx context.Context, appID, ref string) (domain.Deployment, error) {
	return d.startDeployment(ctx, appID, ref, false, true)
}

func (d *Deployer) startDeployment(ctx context.Context, appID, ref string, noCache, push bool) (domain.Deployment, error) {
	d.starting.RLock()
	defer d.starting.RUnlock()
	app, err := d.deploymentApp(ctx, appID, push)
	if err != nil {
		return domain.Deployment{}, err
	}
	if app.BuildType == domain.BuildImage {
		if noCache {
			return domain.Deployment{}, domain.InvalidField("no_cache", "no_cache is only available for Git Apps")
		}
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
		AppID: app.ID, Ref: ref, NoCache: noCache, HTTPHealthCheck: app.HealthCheck(),
		BuildType: app.BuildType, RepoURL: app.RepoURL,
		DockerfilePath: app.DockerfilePath, DockerContext: app.DockerContext, BuildStage: app.BuildStage,
	})
}

// deploymentApp checks whether this App may accept deployment work. Hold starting.
func (d *Deployer) deploymentApp(ctx context.Context, appID string, push bool) (domain.App, error) {
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return domain.App{}, err
	}
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return domain.App{}, err
	}
	if app.PendingNodeID != "" {
		return domain.App{}, errNodeMovePending
	}
	if slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return domain.App{}, ErrVolumeSourceFenced
	}
	if push && app.VolumeStartRequired {
		return domain.App{}, ErrVolumeRestoreNeedsDeployment
	}
	if d.deps.Recovery != nil {
		if _, err := d.deps.Recovery.CheckDeployment(ctx, app); err != nil {
			return domain.App{}, err
		}
	}
	return app, nil
}

// enqueue records dep, with its Source and health policy, as a new queued
// Deployment and hands it to the scheduler.
func (d *Deployer) enqueue(ctx context.Context, dep domain.Deployment) (domain.Deployment, error) {
	var err error
	dep, err = d.prepareDeployment(domain.NewID(), dep)
	if err != nil {
		return domain.Deployment{}, err
	}
	if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
		return domain.Deployment{}, fmt.Errorf("save deployment: %w", err)
	}
	if err := d.deps.Scheduler.Enqueue(dep.ID); err != nil {
		return domain.Deployment{}, d.finish(ctx, &dep, fmt.Errorf("enqueue: %w", err))
	}
	return dep, nil
}

func (d *Deployer) prepareDeployment(id string, dep domain.Deployment) (domain.Deployment, error) {
	if err := domain.ValidateRef(dep.Ref); err != nil {
		return domain.Deployment{}, err
	}
	dep.ID, dep.Status, dep.CreatedAt = id, domain.DeploymentQueued, d.now().UTC()
	return dep, nil
}

func (d *Deployer) checkTemplateApp(ctx context.Context, plan TemplateSetupAppPlan) (domain.App, error) {
	accepted := plan.App
	app, err := d.deps.Apps.GetApp(ctx, accepted.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.App{}, domain.ConflictingField("name", fmt.Sprintf("%s was deleted. Abandon this Setup and start a fresh review.", accepted.Name))
	}
	if err != nil {
		return domain.App{}, err
	}
	if app.VolumeStartRequired || slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return domain.App{}, ErrVolumeRestoreNeedsDeployment
	}
	if app.PendingNodeID != "" || app.ProjectID != accepted.ProjectID || app.NodeID != accepted.NodeID {
		return domain.App{}, domain.ConflictingField("node_id", fmt.Sprintf("%s's placement has changed. Restore it before resuming.", accepted.Name))
	}
	for _, volume := range plan.Volumes {
		if v, ok := domain.FindVolume(app.Volumes, volume.ID); !ok || v.Removed || v.Path != volume.Path {
			return domain.App{}, domain.ConflictingField("path", fmt.Sprintf("The Setup's Volume at %s on %s is missing or changed. Restore it before resuming.", volume.Path, accepted.Name))
		}
	}
	for _, planned := range plan.Domains {
		if _, ok := domain.FindDomain(app.Domains, planned.Hostname); !ok {
			return domain.App{}, domain.ConflictingField("hostname", fmt.Sprintf("%s was removed from %s. Restore it before resuming.", planned.Hostname, accepted.Name))
		}
	}
	return app, nil
}

// startTemplateDeployment reserves queue capacity before storing the row, so a
// full queue leaves a blocked Setup, not a stranded queued Deployment. Once the
// row exists, ordinary recovery can dispatch it even if Setup hasn't checkpointed.
func (d *Deployer) startTemplateDeployment(ctx context.Context, plan TemplateSetupAppPlan) error {
	d.starting.RLock()
	defer d.starting.RUnlock()
	if err := d.checkAppVolumeOperation(ctx, plan.App.ID); err != nil {
		return err
	}
	app, err := d.checkTemplateApp(ctx, plan)
	if err != nil {
		return err
	}
	dep, err := d.prepareDeployment(plan.DeploymentID, domain.Deployment{
		AppID: plan.App.ID, Ref: plan.App.Image, BuildType: plan.App.BuildType, HTTPHealthCheck: app.HealthCheck(),
	})
	if err != nil {
		return err
	}
	admitted := make(chan struct{})
	d.initialAdmissions.Store(dep.ID, admitted)
	defer func() {
		close(admitted)
		d.initialAdmissions.Delete(dep.ID)
	}()
	if err := d.deps.Scheduler.Enqueue(dep.ID); err != nil {
		return domain.ConflictingField("deployment", fmt.Sprintf("The queue didn't accept the first Deployment for %s. Resume to try again.", plan.App.Name))
	}
	return d.deps.Deployments.SaveDeployment(ctx, dep)
}

// Run executes a queued deployment end to end. It is the queue's job handler.
func (d *Deployer) Run(ctx context.Context, deploymentID string) error {
	if admitted, ok := d.initialAdmissions.Load(deploymentID); ok {
		select {
		case <-admitted.(chan struct{}):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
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
	done, runErr := d.deps.Turns.BuildAndStart(ctx, logs)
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
		if dep.MoveNodeID != "" && dep.Status == domain.DeploymentLive {
			d.deps.Log.Warn("close deployment log", "deployment", dep.ID, "err", err)
		} else {
			runErr = errors.Join(runErr, fmt.Errorf("close log: %w", err))
		}
	}
	if dep.MoveNodeID != "" && dep.Status == domain.DeploymentLive {
		return nil // the cutover transaction already saved it
	}
	return d.finish(ctx, &dep, runErr)
}

func (d *Deployer) run(ctx context.Context, app domain.App, dep *domain.Deployment, logs io.Writer) error {
	if dep.RollbackOf != "" {
		var err error
		app, err = d.deps.Apps.GetApp(ctx, dep.AppID)
		if err != nil {
			return err
		}
	}
	configuredPort, err := configuredAppPort(app.Port, app.Env)
	if err != nil {
		return err
	}
	// Still queued while it waits, so the wait isn't part of the build.
	node, docker, err := d.deps.AppNodes.awaitDocker(ctx, cmp.Or(dep.MoveNodeID, app.NodeID), logs)
	if err != nil {
		return err
	}
	rt := docker.Runtime
	if d.deps.Recovery != nil {
		if _, err := d.deps.Recovery.CheckDeployment(ctx, app); err != nil {
			return err
		}
	}
	now := d.now().UTC()
	dep.StartedAt = &now
	dep.NodeID = node.ID
	if node.Added() {
		fmt.Fprintf(logs, "==> deploying on the App Node %s\n", node.Name)
	}
	if err := d.transition(ctx, dep, domain.DeploymentBuilding); err != nil {
		return err
	}
	// It takes its turn on its App Node just before its Docker is first used,
	// so a Node refresh there waits for the run's end.
	turns := d.deps.Turns.OfDeployment(logs)
	defer turns.Done()
	defer d.deps.Turns.needImage(node.ID, localImage(app.ID, dep.ID))()
	pulled, err := d.building(ctx, app, dep, node, rt, logs, turns)
	if err != nil {
		return err
	}
	if !pulled {
		if err := turns.AppNode(ctx, node); err != nil {
			return err
		}
		if err := d.deps.AppNodes.sendImage(ctx, node, dep.Image, logs); err != nil {
			return err
		}
	}

	previous, err := d.deps.Deployments.LiveDeployment(ctx, app.ID)
	hasPrevious := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("find live deployment: %w", err)
	}
	if dep.MoveNodeID != "" && previous.Port != 0 {
		// Existing private relays listen on the live port.
		dep.Port = previous.Port
	} else if configuredPort != 0 {
		dep.Port = configuredPort
	} else if dep.Port, err = imagePort(ctx, rt, deploymentStartImage(*dep)); err != nil {
		return err
	}
	fmt.Fprintf(logs, "==> using port %d\n", dep.Port)
	if err := d.startingNow(ctx, dep); err != nil {
		return err
	}
	var replaceID string
	if d.deps.Recovery != nil {
		replaceID, err = d.deps.Recovery.CheckDeployment(ctx, app)
		if err != nil {
			return err
		}
	} else if app.VolumeStartRequired && len(app.FencedVolumeNodes) != 0 && !hasPrevious {
		if err := checkRecoveredVolumes(ctx, docker, app); err != nil {
			return err
		}
	}
	before := turns.Worked()
	err = d.start(ctx, rt, app, dep, hasPrevious, logs)
	logPhaseTime(logs, "start", turns.Worked()-before)
	if err != nil {
		if dep.ContainerID != "" {
			d.removeContainer(ctx, rt, dep.ContainerID)
			if hasPrevious {
				fmt.Fprintln(logs, "==> the previous Deployment remains live")
			} else {
				fmt.Fprintln(logs, "==> there is no previous live Deployment")
			}
		}
		return err
	}

	started := app // the App as the container started: its Volumes are what it mounts
	var hostnames []string
	if dep.MoveNodeID != "" {
		hostnames, app, err = d.cutOverMove(ctx, rt, app, dep, previous)
		if err != nil {
			d.removeContainer(ctx, rt, dep.ContainerID)
			return err
		}
	} else {
		hostnames, app = d.deps.Serving.WentLive(ctx, app, *dep, previous)
		dep.Status = domain.DeploymentLive
		// The out-of-memory notice was about the container this one replaces.
		if err := d.deps.Apps.SetAppOutOfMemory(ctx, app.ID, nil); err != nil {
			d.deps.Log.Error("clear the out-of-memory notice", "app", app.ID, "err", err)
		}
	}
	stoppedMove := dep.MoveNodeID != "" && app.RunState == domain.AppStopped
	if node.Added() && !stoppedMove {
		fmt.Fprintf(logs, "==> live on the App Node %s\n", node.Name)
	}
	switch {
	case stoppedMove:
		fmt.Fprintf(logs, "==> moved to the App Node %s, still stopped\n", node.Name)
	case len(hostnames) > 0:
		fmt.Fprintf(logs, "==> live at %s\n", strings.Join(hostnames, ", "))
	case slices.ContainsFunc(app.Domains, domain.Domain.Serves):
		fmt.Fprintln(logs, "==> live, but every Domain that serves the App is off")
	default:
		fmt.Fprintln(logs, "==> live, private: the App has no Domain")
	}

	if dep.MoveNodeID != "" {
		return nil
	}
	if hasPrevious {
		if d.deps.Recovery == nil || replaceID != "" && replaceID == previous.ContainerID {
			d.retire(ctx, previous)
		} else {
			// Its workload was absent when the Admin approved this Deployment.
			// Update history, not the runtime on the restored Node.
			previous.Status = domain.DeploymentSuperseded
			if err := d.deps.Deployments.SaveDeployment(ctx, previous); err != nil {
				d.deps.Log.Warn("supersede restored Deployment", "deployment", previous.ID, "err", err)
			}
		}
	}
	// Asking for a new revision means the Admin wants it running. After
	// retire: a Stop of the previous Deployment records stopped only while
	// it is still live, so it can't land after this.
	if err := d.deps.Apps.SetAppRunState(ctx, app.ID, domain.AppRunning, ""); err != nil {
		d.deps.Log.Error("record the App running", "app", app.ID, "err", err)
	} else if store := d.deps.VolumeBackupSchedules; app.VolumeStartRequired && store != nil {
		if err := store.SetVolumeBackupScheduleHold(ctx, app.ID, false); err != nil {
			d.deps.Log.Error("release the App's Volume Backup schedule after Deployment", "app", app.ID, "err", err)
		}
	}
	if d.deps.Recovery == nil {
		d.dropRemovedVolumes(ctx, rt, started)
	}
	return nil
}

// start creates the container and waits until it is ready for cutover.
func (d *Deployer) start(ctx context.Context, rt Runtime, app domain.App, dep *domain.Deployment, replacing bool, logs io.Writer) error {
	network, err := d.ensureNetwork(ctx, rt, app.ProjectID)
	if err != nil {
		return err
	}
	if err := d.deps.Private.Prepare(ctx, dep.NodeID, app.ProjectID); err != nil {
		return err
	}
	// Every container is told its port, unless the App's env vars say.
	env := map[string]string{"PORT": strconv.Itoa(dep.Port)}
	maps.Copy(env, app.Env)
	internalName := domain.InternalName(app.Name)
	alias := internalName
	if replacing || dep.MoveNodeID != "" {
		// Keep the live container or the destination's relay the only
		// owner of the Internal name until the replacement is healthy.
		alias = containerName(app.ID, dep.ID)
	}
	ctr, err := rt.Start(ctx, ContainerSpec{
		Name:    containerName(app.ID, dep.ID),
		Image:   deploymentStartImage(*dep),
		Port:    dep.Port,
		Env:     env,
		Labels:  map[string]string{domain.AppLabel: app.ID, domain.DeploymentLabel: dep.ID},
		Network: network,
		Alias:   alias,
		Mounts:  mounts(app),
		CPUs:    cpuLimit(app),
		Memory:  memoryLimit(app),
	})
	if err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	dep.ContainerID, dep.Upstream = ctr.ID, ctr.Upstream
	if dep.BuildType != domain.BuildImage {
		imageID, err := rt.ContainerImageID(ctx, ctr.ID)
		if err != nil {
			return fmt.Errorf("read the started container's image ID: %w", err)
		}
		if !fullLocalImageID.MatchString(imageID) {
			return fmt.Errorf("Docker did not return a full image ID for the started container")
		}
		if dep.RollbackOf != "" && imageID != dep.ImageID {
			return fmt.Errorf("the started rollback container uses image %s, expected %s", imageID, dep.ImageID)
		}
		dep.ImageID = imageID
	}
	if d.deps.RecordLocalImage != nil {
		if err := d.deps.RecordLocalImage(ctx, *dep); err != nil && ctx.Err() == nil {
			d.deps.Log.Warn("record Local image ownership", "node", dep.NodeID, "deployment", dep.ID, "err", err)
		}
	}
	if err := d.healthy(ctx, rt, app.ID, *dep, logs); err != nil {
		return err
	}
	if replacing && dep.MoveNodeID == "" {
		if err := rt.SetNetworkAlias(ctx, network, dep.ContainerID, internalName); err != nil {
			return fmt.Errorf("publish the replacement's Internal name: %w", err)
		}
		// Reconnecting the Project bridge can change Docker's published port.
		dep.Upstream, err = rt.Upstream(ctx, dep.ContainerID, dep.Port)
		if err != nil {
			return fmt.Errorf("read the replacement's published port: %w", err)
		}
	}
	return nil
}

// takeUp reads dep again after waiting for its App and only takes queued work.
func (d *Deployer) takeUp(ctx context.Context, dep *domain.Deployment, c cancelRun) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	stored, err := d.deps.Deployments.GetDeployment(ctx, dep.ID)
	if err != nil || stored.Status != domain.DeploymentQueued {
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

// building prepares the image within BuildLimit. pulled says rt already has
// it, whether pulled from a registry or recovered for a rollback. BuildLimit
// doesn't count the time the Deployment waits for its turns.
func (d *Deployer) building(ctx context.Context, app domain.App, dep *domain.Deployment, node domain.Node, rt Runtime, logs io.Writer, turns *DeploymentTurns) (pulled bool, err error) {
	ctx, stop := turns.Limit(ctx, d.deps.BuildLimit, errBuildLimit)
	defer stop()
	if dep.RollbackOf != "" {
		err = d.restoreGitImage(ctx, dep, node, rt, logs, turns)
		pulled = err == nil
	} else if dep.BuildType != domain.BuildImage {
		pulled, err = d.build(ctx, app, dep, node, rt, logs, turns)
	} else if err = turns.AppNode(ctx, node); err == nil {
		dep.Image = localImage(app.ID, dep.ID)
		fmt.Fprintf(logs, "==> pulling %s\n", dep.Ref)
		before := turns.Worked()
		release := d.deps.Turns.needImage(node.ID, dep.Ref)
		digest, pullErr := rt.Pull(ctx, dep.Ref, registryLogin(app, dep.Ref), dep.Image, logs)
		release()
		logPhaseTime(logs, "pull", turns.Worked()-before)
		if pullErr == nil {
			dep.Commit, pulled = digest, true
		} else {
			err = fmt.Errorf("pull: %w", pullErr)
		}
	}
	if err != nil && context.Cause(ctx) == errBuildLimit {
		work := "build"
		if dep.RollbackOf != "" {
			work = "rollback image retrieval"
		}
		err = fmt.Errorf("the %s took longer than %s, its time limit", work, limitText(d.deps.BuildLimit))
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

// runtimeOn is the Runtime of App Node id, "" being the first Node.
func (d *Deployer) runtimeOn(ctx context.Context, id string) (Runtime, error) {
	_, docker, err := d.deps.AppNodes.Docker(ctx, id)
	return docker.Runtime, err
}

// settlePeriod is how long the container of an App with no serving
// Domain must keep running for its Deployment to go live.
const settlePeriod = 5 * time.Second

// healthy waits until dep's container is fit to go live. An App with a
// serving Domain (on or off) or a declared readiness path must answer
// HTTP. Otherwise its container need only keep running through
// settlePeriod. The Domains are read now, as they may have changed while
// the Deployment built.
func (d *Deployer) healthy(ctx context.Context, rt Runtime, appID string, dep domain.Deployment, logs io.Writer) error {
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return fmt.Errorf("read the app's domains: %w", err)
	}
	policy := dep.HTTPHealthCheck
	if policy.Path != "" || slices.ContainsFunc(app.Domains, domain.Domain.Serves) {
		path := policy.Path
		if path == "" {
			path = "/"
		}
		fmt.Fprintf(logs, "==> HTTP health check: path %s, timeout %s, startup grace period %s\n", path, policy.Timeout(), policy.Grace())
		started := d.now()
		node, err := d.deps.AppNodes.Reach(dep.NodeID)
		if err == nil {
			err = node.WaitHealthy(ctx, HTTPProbe{Upstream: dep.Upstream, ContainerID: dep.ContainerID, Policy: policy})
		}
		logPhaseTime(logs, "HTTP health check", d.now().Sub(started))
		if err != nil {
			if policy.Path != "" {
				return fmt.Errorf("readiness check on port %d: %w", dep.Port, err)
			}
			return fmt.Errorf("health check on port %d: %w", dep.Port, err)
		}
		return nil
	}
	fmt.Fprintln(logs, "==> skipping the HTTP health check: the App has no serving Domain or readiness path")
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

// build fetches dep.Ref of dep's repository and builds it into
// dep.Image as dep's Source says, recording the commit it built. pulled
// says rt, node's Docker, has pulled it from the Build Node's registry,
// having taken the turn on node first.
func (d *Deployer) build(ctx context.Context, app domain.App, dep *domain.Deployment, node domain.Node, rt Runtime, logs io.Writer, turns *DeploymentTurns) (pulled bool, err error) {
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
	before := turns.Worked()
	commit, err := d.fetch(ctx, dep.RepoURL, dep.Ref, dir)
	logPhaseTime(logs, "fetch", turns.Worked()-before)
	if err != nil {
		return false, fmt.Errorf("fetch source: %w", err)
	}
	dep.Commit = commit
	dep.Image = localImage(app.ID, dep.ID)

	fmt.Fprintf(logs, "==> building %s (%s) with %s\n", dep.Image, commit, dep.BuildType)
	req := BuildRequest{
		AppID: app.ID, Dir: dir, Image: dep.Image, Logs: logs, Env: app.Env, NoCache: dep.NoCache,
		DockerfilePath: dep.DockerfilePath, DockerContext: dep.DockerContext, BuildStage: dep.BuildStage,
		Node: node, Runtime: rt, turns: turns,
		pulled: func(ref string) { pulled, dep.RegistryImage = true, ref },
	}
	before = turns.Worked()
	err = builder.Build(ctx, req)
	logPhaseTime(logs, "build", turns.Worked()-before)
	if err != nil {
		return false, fmt.Errorf("build: %w", err)
	}
	return pulled, nil
}

func logPhaseTime(logs io.Writer, phase string, elapsed time.Duration) {
	fmt.Fprintf(logs, "==> the %s took %s\n", phase, elapsed.Round(100*time.Millisecond))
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

func configuredAppPort(port int, env map[string]string) (int, error) {
	if v, ok := env["PORT"]; ok {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return 0, errors.New("the PORT env var must be a port from 1 to 65535")
		}
		if port == 0 {
			port = p
		}
	}
	return port, nil
}

// Fall back to the image's only exposed port, or the default if none.
func imagePort(ctx context.Context, rt Runtime, image string) (int, error) {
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
	if err := d.checkAppVolumeOperation(ctx, before.ID); err != nil {
		return err
	}

	before, err := d.deps.Apps.GetApp(ctx, before.ID)
	if err != nil {
		return err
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
	node := before.NodeID
	if live.ID != "" {
		node = live.NodeID
	}
	rt, err := d.runtimeOn(ctx, node)
	if err != nil {
		return err
	}
	from := networkName(before.ProjectID)
	to, err := d.ensureNetwork(ctx, rt, after.ProjectID)
	if err != nil {
		return domain.ConflictingField("project_id", err.Error())
	}
	if live.ID == "" {
		return save()
	}
	if err := d.deps.Private.Prepare(ctx, node, after.ProjectID); err != nil {
		return domain.ConflictingField("project_id", err.Error())
	}
	return d.deps.Private.ChangeMembership(before.ID, func() error {
		return d.reconnectLive(ctx, rt, live, before, after, from, to, save)
	})
}

func (d *Deployer) reconnectLive(ctx context.Context, rt Runtime, live domain.Deployment, before, after domain.App, from, to string, save func() error) error {
	oldAlias, newAlias := domain.InternalName(before.Name), domain.InternalName(after.Name)
	// Docker may rebind the published port after its last network is detached.
	networkCtx := context.WithoutCancel(ctx)
	if err := d.moveContainer(networkCtx, rt, live.ContainerID, from, to, oldAlias, newAlias); err != nil {
		d.deps.Serving.refreshLiveRoute(networkCtx, live.AppID)
		return domain.ConflictingField("project_id", err.Error())
	}
	if err := save(); err != nil {
		back := rt.Disconnect(networkCtx, to, live.ContainerID)
		if back == nil {
			back = rt.Connect(networkCtx, from, live.ContainerID, oldAlias)
		}
		d.deps.Serving.refreshLiveRoute(networkCtx, live.AppID)
		if back != nil {
			return errors.Join(err, fmt.Errorf("put the container back on %s: %w", from, back))
		}
		return err
	}
	d.deps.Serving.refreshLiveRoute(networkCtx, live.AppID)
	return nil
}

// notInFlight refuses (domain.ErrConflict) while a Deployment of app is
// queued, building or starting.
func (d *Deployer) notInFlight(ctx context.Context, app domain.App) error {
	deps, err := d.deps.Deployments.CurrentDeployments(ctx, app.ID)
	if err != nil {
		return fmt.Errorf("deployments of %s: %w", app.ID, err)
	}
	if _, moving := d.cutoverMoves.Load(app.ID); moving || d.deps.Serving.hasRetirement(app.ID) {
		return errNodeMovePending
	}
	if len(deps.Active) != 0 {
		dep := deps.Active[0]
		return fmt.Errorf("%w: Deployment %s of %s is %s; wait for the Deployment to finish",
			domain.ErrConflict, dep.ID, app.Name, dep.Status)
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

// moveContainer takes id off network from and onto to under toAlias.
// A container that can't join is put back on from under fromAlias.
func (d *Deployer) moveContainer(ctx context.Context, rt Runtime, id, from, to, fromAlias, toAlias string) error {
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

// Current reads the newest, live and active Deployments and total in one snapshot.
func (d *Deployer) Current(ctx context.Context, appID string) (domain.AppDeployments, error) {
	return d.deps.Deployments.CurrentDeployments(ctx, appID)
}

// Live returns the live Deployment of an existing App, if any.
func (d *Deployer) Live(ctx context.Context, appID string) (domain.Deployment, bool, error) {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return domain.Deployment{}, false, err
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Deployment{}, false, nil
	}
	return dep, err == nil, err
}

// Get returns one of an App's Deployments. A Deployment of another App is
// not found, so a Deployment is only ever addressed under its own App.
func (d *Deployer) Get(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return domain.Deployment{}, err
	}
	return d.appDeployment(ctx, appID, deploymentID)
}

func (d *Deployer) appDeployment(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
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
// Deployment ran, whatever the App's Source is now. For Git this rebuilds
// the commit; Rollback runs the exact built image without rebuilding it.
func (d *Deployer) Redeploy(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	d.starting.RLock()
	defer d.starting.RUnlock()
	app, err := d.deploymentApp(ctx, appID, false)
	if err != nil {
		return domain.Deployment{}, err
	}
	earlier, err := d.appDeployment(ctx, appID, deploymentID)
	if err != nil {
		return domain.Deployment{}, err
	}
	return d.again(ctx, earlier, "", app.HealthCheck())
}

// again queues a new Deployment of the commit (or digest) earlier
// resolved, from earlier's Source, using the current App health policy.
func (d *Deployer) again(ctx context.Context, earlier domain.Deployment, moveNode string, health domain.HTTPHealthCheck) (domain.Deployment, error) {
	revision, ref := "commit", earlier.Commit
	if earlier.BuildType == domain.BuildImage {
		revision, ref = "digest", pinned(earlier.Ref, earlier.Commit)
	}
	if earlier.Commit == "" {
		return domain.Deployment{}, fmt.Errorf("%w: Deployment %s never resolved a %s, so there is no %[3]s to redeploy",
			domain.ErrConflict, earlier.ID, revision)
	}
	return d.enqueue(ctx, domain.Deployment{
		AppID: earlier.AppID, Ref: ref, MoveNodeID: moveNode, HTTPHealthCheck: health,
		BuildType: earlier.BuildType, RepoURL: earlier.RepoURL,
		DockerfilePath: earlier.DockerfilePath, DockerContext: earlier.DockerContext, BuildStage: earlier.BuildStage,
	})
}

// State works out where app stands from its Deployments.
func (d *Deployer) State(ctx context.Context, app domain.App) (domain.AppState, error) {
	status, live, err := d.deps.Deployments.DeploymentState(ctx, app.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return app.State(nil, false), nil
	}
	if err != nil {
		return app.State(nil, false), err
	}
	return app.State(&domain.Deployment{Status: status}, live), nil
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

// Latest returns each deployed App's newest attempt, live presence and run state, by App ID.
func (d *Deployer) Latest(ctx context.Context) (map[string]domain.AppDeploymentFacts, error) {
	return d.deps.Deployments.LatestDeployments(ctx)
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
	ctx = context.WithoutCancel(ctx)
	var err error
	if dep.Status == domain.DeploymentLive {
		err = d.deps.Serving.saveLiveDeployment(ctx, *dep)
	} else {
		err = d.deps.Deployments.SaveDeployment(ctx, *dep)
	}
	if err != nil {
		return errors.Join(runErr, fmt.Errorf("save deployment: %w", err))
	}
	if dep.Status == domain.DeploymentLive && d.deps.Recovery != nil {
		return d.deps.Recovery.DeploymentLive(ctx, *dep)
	}
	if runErr != nil {
		d.notifyFailed(ctx, *dep)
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
	d.removeRetiredContainer(ctx, dep)
}

func (d *Deployer) removeRetiredContainer(ctx context.Context, dep domain.Deployment) {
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
