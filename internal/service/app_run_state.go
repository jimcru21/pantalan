package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

var errNotLive = fmt.Errorf("%w: the App has no live Deployment", domain.ErrConflict)

// StopApp stops the App's live Deployment's container, then records the
// App as stopped. Docker's unless-stopped policy keeps the container
// stopped when the Node restarts, and Recover still routes its Domains,
// which the proxy answers with a 502.
func (d *Deployer) StopApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "stop", domain.AppStopped, d.deps.Runtime.Stop)
}

// StartApp starts the App's live Deployment's container again, the same
// one with the same revision, env vars and Limits, then records the App
// as running.
func (d *Deployer) StartApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "start", domain.AppRunning, d.deps.Runtime.Resume)
}

// RestartApp stops the App's live Deployment's container and starts the
// same one again, with no new Deployment, then records the App as
// running, also when it was stopped.
func (d *Deployer) RestartApp(ctx context.Context, appID string) error {
	return d.setRunState(ctx, appID, "restart", domain.AppRunning, func(ctx context.Context, id string) error {
		if err := d.deps.Runtime.Stop(ctx, id); err != nil {
			return err
		}
		return d.deps.Runtime.Resume(ctx, id)
	})
}

// setRunState runs act on the App's live container, then records state;
// an error from act, named by verb, leaves the stored state as it was. It
// doesn't wait for a Deployment of the App that is building: the state is
// recorded only while the Deployment acted on is still live, and a conflict
// once another went live (which records the App running itself). Both run
// uncancelled, so a caller leaving can't split the container from its state.
func (d *Deployer) setRunState(ctx context.Context, appID, verb string, state domain.AppRunState, act func(context.Context, string) error) error {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return err
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return errNotLive
	}
	if err != nil {
		return fmt.Errorf("find live deployment: %w", err)
	}
	ctx = context.WithoutCancel(ctx)
	if err := act(ctx, dep.ContainerID); err != nil {
		return fmt.Errorf("%s the container: %w", verb, err)
	}
	return d.deps.Apps.SetAppRunState(ctx, appID, state, dep.ID)
}
