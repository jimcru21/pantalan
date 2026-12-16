package service

import (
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

	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return err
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

	// Stop serving first: each Domain's route and HTTPS, and any other
	// route to the live container.
	d.routing.Lock()
	node := d.serving.Node(ctx, app) // where its Certificates are
	live, wasServing := d.serving.route(app.ID)
	d.serving.set(app.ID, liveRoute{})
	for _, dom := range app.Domains {
		d.deps.Router.RemoveRoute(dom.Hostname)
	}
	if wasServing {
		d.pushDomains(ctx, live.node)
	}
	for _, dep := range deps {
		if dep.Status == domain.DeploymentLive && dep.Upstream != "" && domain.IsFirstNode(dep.NodeID) {
			d.deps.Router.RemoveRoutesTo(dep.Upstream)
		}
	}
	d.routing.Unlock()
	for _, dom := range app.Domains {
		if err := d.deps.Certificates.drop(ctx, node, dom.Hostname); err != nil {
			return err
		}
		d.deps.DNS.Drop(ctx, dom.Hostname)
	}
	// On every App Node it ran on: the first Node, which also keeps the
	// images it built, the one its Project is on, and any it moved from.
	nodes := []string{domain.FirstNodeID}
	if p, err := d.deps.Projects.GetProject(ctx, app.ProjectID); err == nil {
		nodes = append(nodes, p.NodeID)
	}
	for _, dep := range deps {
		nodes = append(nodes, dep.NodeID)
	}
	slices.Sort(nodes)
	for _, node := range slices.Compact(nodes) {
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
