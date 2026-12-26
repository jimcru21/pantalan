package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

// errInterrupted is recorded on deployments the service stopped in the
// middle of: a crash, a reboot or a kill outlasting the shutdown grace.
var errInterrupted = errors.New("interrupted by restart")

// Recover brings the Node back to where the previous run of the service left
// it. Call it once at startup, after the store is open and before the queue
// runs. It fails deployments that were mid-build and cleans up after them,
// re-queues the ones still waiting, oldest first, and restores routes to
// live deployments at the port Docker publishes them on now.
func (d *Deployer) Recover(ctx context.Context) error {
	if err := d.recoverVolumeCaptures(ctx, ""); err != nil {
		return fmt.Errorf("recover Volume captures: %w", err)
	}
	if err := d.recoverVolumeBackups(ctx); err != nil {
		return fmt.Errorf("recover Volume Backup history: %w", err)
	}
	apps, err := d.deps.Apps.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	var queued []domain.Deployment
	for _, app := range apps {
		deps, err := d.deps.Deployments.ListDeployments(ctx, app.ID)
		if err != nil {
			return fmt.Errorf("deployments of %s: %w", app.ID, err)
		}
		for _, dep := range deps {
			switch dep.Status {
			case domain.DeploymentQueued:
				queued = append(queued, dep)
			case domain.DeploymentBuilding, domain.DeploymentStarting:
				if err := d.failInterrupted(ctx, dep); err != nil {
					return err
				}
			}
		}
	}

	slices.SortStableFunc(queued, func(a, b domain.Deployment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, dep := range queued {
		if err := d.deps.Scheduler.Enqueue(dep.ID); err != nil {
			// The queue is full: fail it as Start would, and carry on.
			err = d.finish(ctx, &dep, fmt.Errorf("enqueue: %w", err))
			d.deps.Log.Error("re-queue deployment", "deployment", dep.ID, "err", err)
		}
	}

	retirements, err := d.deps.Deployments.MoveRetirements(ctx)
	if err != nil {
		return fmt.Errorf("read retiring App Node moves: %w", err)
	}
	for id, hosts := range retirements {
		dep, err := d.deps.Deployments.GetDeployment(ctx, id)
		if err != nil {
			return err
		}
		d.deps.Serving.retiring[dep.AppID] = &moveRetirement{previous: dep, hosts: hosts}
		// The source proxy can outlive a controller restart during cutover.
		d.deps.Serving.rememberHTTPAccessApps(liveAt(dep).node, map[string]string{dep.AppID: ""})
	}
	for _, app := range apps {
		if err := d.restoreRoute(ctx, app); err != nil {
			return err
		}
	}
	d.deps.Serving.restoreHTTPAccess(ctx, apps)
	return nil
}

// restoreRoute routes app's Domains to its live deployment, if it has one,
// first refreshing the stored upstream from Docker: routes live only in
// memory, and a reboot or Docker upgrade gives containers new ports.
func (d *Deployer) restoreRoute(ctx context.Context, app domain.App) error {
	if app.VolumeStartRequired || slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return nil
	}
	if s, err := d.volumeSet(ctx, app.ID); err != nil {
		return err
	} else if s.Phase == VolumeSetStaging || s.Phase == VolumeSetSwitching ||
		app.RunState == domain.AppStopped && (s.ID != "" || slices.ContainsFunc(app.Volumes, func(v domain.Volume) bool { return v.Restored })) {
		return nil // never republish an incomplete or explicitly stopped restore
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, app.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("live deployment for %s: %w", app.ID, err)
	}
	node, err := d.deps.AppNodes.Reach(dep.NodeID)
	if err != nil {
		// No added App Node is connected yet: one's port is read again, and
		// its Domains served, once its Node agent connects (Reached).
		d.deps.Serving.Restore(app, dep)
		return nil
	}
	docker, err := node.Docker()
	upstream := ""
	if err == nil {
		upstream, err = docker.Runtime.Upstream(ctx, dep.ContainerID, dep.Port)
	}
	switch {
	case err != nil:
		// Route to the last known upstream: the proxy answers 502 until the
		// container is back, which says more than a missing route's 404.
		d.deps.Log.Warn("look up upstream, keeping the stored one", "deployment", dep.ID, "upstream", dep.Upstream, "err", err)
	case upstream != dep.Upstream:
		d.deps.Log.Info("upstream changed", "deployment", dep.ID, "from", dep.Upstream, "to", upstream)
		dep.Upstream = upstream
		if err := d.deps.Deployments.SaveDeployment(ctx, dep); err != nil {
			return fmt.Errorf("save deployment: %w", err)
		}
	}
	d.deps.Serving.Restore(app, dep)
	return nil
}

// failInterrupted marks a deployment that was building or starting as
// failed, then removes what its run would have removed on failure.
func (d *Deployer) failInterrupted(ctx context.Context, dep domain.Deployment) error {
	wasStarting := dep.Status == domain.DeploymentStarting
	// finish hands back errInterrupted itself unless saving failed too.
	if err := d.finish(ctx, &dep, errInterrupted); err != errInterrupted {
		return fmt.Errorf("fail interrupted deployment %s: %w", dep.ID, err)
	}
	d.deps.Log.Warn("deployment interrupted by restart", "deployment", dep.ID, "app", dep.AppID)
	// Only a starting deployment can have a container. Its row is saved
	// before the container runs, so the ID is usually missing; use the name.
	if wasStarting {
		id := dep.ContainerID
		if id == "" {
			id = containerName(dep.AppID, dep.ID)
		}
		// No added App Node is connected yet: one's container goes once its
		// Node agent connects (Reached).
		// shortcut: kept in memory only, so a container is left if Pantalan stops again first; sweep the Node's containers on connect if that bites.
		if rt, err := d.runtimeOn(ctx, dep.NodeID); errors.Is(err, ErrNotConnected) {
			d.mu.Lock()
			d.interrupted[dep.NodeID] = append(d.interrupted[dep.NodeID], id)
			d.mu.Unlock()
		} else if err != nil {
			d.deps.Log.Warn("remove container", "container", id, "err", err)
		} else {
			d.removeContainer(ctx, rt, id)
		}
	}
	if err := os.RemoveAll(d.buildDir(dep.ID)); err != nil {
		d.deps.Log.Warn("remove build dir", "deployment", dep.ID, "err", err)
	}
	return nil
}
