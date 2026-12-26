package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

// DeleteApp removes the App with ID appID and everything its Deployments
// left on the Node: its routes, its Domains' Certificates, its
// containers, its Volumes' files, its images and its Deployment Logs,
// then the App and its Deployments.
//
// It refuses with domain.ErrConflict, and changes nothing, while a
// Deployment of the App is queued, building or starting, so a running
// Deployment never finds its App half removed. No Deployment can start
// while it runs: Start waits for it, then finds no App.
//
// Each removal succeeds when there is nothing left to remove, so after a
// failure (Docker not answering, say) deleting again finishes the job.
func (d *Deployer) DeleteApp(ctx context.Context, appID string) error {
	d.starting.Lock()
	defer d.starting.Unlock()
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return err
	}
	if set, err := d.volumeSet(ctx, appID); err != nil {
		return err
	} else if set.ID != "" {
		return ErrVolumeSetRetained
	}
	if d.deps.VolumeBackups != nil {
		d.volumeBackupMu.Lock()
		b, err := d.outstandingVolumeBackup(ctx, appID)
		d.volumeBackupMu.Unlock()
		if err == nil && b.Outstanding() {
			return errVolumeBackupOutstanding
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}

	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return err
	}
	if slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return ErrVolumeSourceFenced
	}
	deps, err := d.deps.Deployments.ListDeployments(ctx, appID)
	if err != nil {
		return fmt.Errorf("deployments of %s: %w", appID, err)
	}
	for _, dep := range deps {
		switch dep.Status {
		case domain.DeploymentQueued, domain.DeploymentBuilding, domain.DeploymentStarting:
			return fmt.Errorf("%w: Deployment %s of %s is %s; delete the App once it has finished",
				domain.ErrConflict, dep.ID, app.Name, dep.Status)
		}
	}

	// Never wait for a Node while holding starting: a move holds its Node
	// while waiting for starting at cutover. Get all turns before any change.
	nodes := []string{domain.FirstNodeID, cmp.Or(app.NodeID, domain.FirstNodeID)}
	for _, dep := range deps {
		nodes = append(nodes, cmp.Or(dep.NodeID, domain.FirstNodeID))
	}
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	nodes = slices.DeleteFunc(nodes, func(id string) bool { return slices.Contains(app.FencedVolumeNodes, id) })
	for _, id := range nodes {
		release, ok := d.deps.Turns.tryAlone(id)
		if !ok {
			node, _ := d.deps.Nodes.Get(ctx, id)
			return fmt.Errorf("%w: Node %s is busy; try deleting the App again when it is idle", domain.ErrConflict, cmp.Or(node.Name, id))
		}
		defer release()
	}

	// Stop serving first: each Domain's route and HTTPS, then its
	// Certificates and DNS records.
	if err := d.deps.Serving.Deleted(ctx, app, deps); err != nil {
		return err
	}
	// On every App Node it ran on: the first Node, which also keeps the
	// images it built, its assigned Node, and any it moved from.
	for _, node := range nodes {
		rt, err := d.runtimeOn(ctx, node)
		if errors.Is(err, domain.ErrNotFound) {
			continue // a removed Node took what was there with it
		}
		if err != nil {
			return err
		}
		if err := d.removeFrom(ctx, rt, app); err != nil {
			return err
		}
	}
	for _, dep := range deps {
		if err := os.Remove(d.logPath(dep.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove log of %s: %w", dep.ID, err)
		}
	}
	if err := d.deps.Apps.DeleteApp(ctx, app.ID); err != nil {
		return fmt.Errorf("delete app: %w", err)
	}
	d.deps.Log.Info("app deleted", "app", app.ID, "deployments", len(deps))
	return nil
}

// removeFrom removes app's containers, Volumes and images from rt.
func (d *Deployer) removeFrom(ctx context.Context, rt Runtime, app domain.App) error {
	if err := rt.RemoveLabelled(ctx, domain.AppLabel, app.ID); err != nil {
		return fmt.Errorf("remove containers of %s: %w", app.ID, err)
	}
	for _, v := range app.Volumes {
		if err := rt.RemoveVolume(ctx, volumeName(app.ID, v.ID)); err != nil {
			return fmt.Errorf("remove volume %s of %s: %w", v.Path, app.ID, err)
		}
	}
	if err := rt.RemoveImages(ctx, imageRepository(app.ID)); err != nil {
		return fmt.Errorf("remove images of %s: %w", app.ID, err)
	}
	return nil
}
