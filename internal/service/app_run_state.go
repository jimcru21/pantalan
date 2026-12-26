package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

var errNotLive = fmt.Errorf("%w: the App has no live Deployment", domain.ErrConflict)

// StopApp stops the App's live Deployment's container, then records the
// App as stopped. Docker's unless-stopped policy keeps the container
// stopped when the Node restarts, and Recover still routes its Domains,
// which the proxy answers with a 502.
func (d *Deployer) StopApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "stop", domain.AppStopped, Runtime.Stop)
}

// StartApp starts the App's live Deployment's container again, the same
// one with the same revision, env vars and Limits, then records the App
// as running.
func (d *Deployer) StartApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "start", domain.AppRunning, Runtime.Resume)
}

// RestartApp stops the App's live Deployment's container and starts the
// same one again, with no new Deployment, then records the App as
// running, also when it was stopped.
func (d *Deployer) RestartApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "restart", domain.AppRunning, func(rt Runtime, ctx context.Context, id string) error {
		if err := rt.Stop(ctx, id); err != nil {
			return err
		}
		return rt.Resume(ctx, id)
	})
}

// setRunState runs act on the App's live container, on the App Node it
// runs on, then records state;
// an error from act, named by verb, leaves the stored state as it was. It
// doesn't wait for a Deployment of the App that is building: the state is
// recorded only while the Deployment acted on is still live, and a conflict
// once another went live (which records the App running itself). Both run
// uncancelled, so a caller leaving can't split the container from its state.
func (d *Deployer) setRunState(ctx context.Context, appID, verb string, state domain.AppRunState, act func(Runtime, context.Context, string) error) error {
	if d.deps.Recovery != nil {
		return ErrRecoveryConflict
	}
	d.starting.RLock()
	defer d.starting.RUnlock()
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return err
	}

	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return err
	}
	if slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return ErrVolumeSourceFenced
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return errNotLive
	}
	if err != nil {
		return fmt.Errorf("find live deployment: %w", err)
	}
	rt, err := d.runtimeOn(ctx, dep.NodeID)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := act(rt, ctx, dep.ContainerID); err != nil {
		return fmt.Errorf("%s the container: %w", verb, err)
	}
	if err := d.deps.Apps.SetAppRunState(ctx, appID, state, dep.ID); err != nil {
		return err
	}
	if state == domain.AppRunning {
		if _, ok := d.deps.Serving.route(appID); !ok {
			// A restored App had no public route. Never republish its old
			// loopback port, which Docker could have assigned to another App.
			dep.Upstream, err = rt.Upstream(ctx, dep.ContainerID, dep.Port)
			if err != nil {
				return fmt.Errorf("look up the started App's upstream: %w", err)
			}
			if err := d.deps.Deployments.SetDeploymentUpstream(ctx, dep.ID, dep.Upstream); err != nil {
				return err
			}
			app.RunState = state
			d.deps.Serving.restoreIsolated(ctx, app, dep)
		} else {
			d.deps.Serving.refreshLiveRoute(ctx, appID)
		}
		if store := d.deps.VolumeBackupSchedules; store != nil {
			return store.SetVolumeBackupScheduleHold(ctx, appID, false)
		}
	}
	return nil
}
