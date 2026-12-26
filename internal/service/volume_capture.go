package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	ErrAppVolumeOperation             = fmt.Errorf("%w: an App Volume operation is in progress", domain.ErrConflict)
	ErrVolumeCaptureRestart           = errors.New("could not restore the App's prior run state after Volume capture")
	errVolumeCaptureTimeout           = errors.New("The App Node timed out while stopping or capturing the App.")
	errVolumeCapturePreflight         = fmt.Errorf("%w: the Volume capture prerequisites were not met", domain.ErrConflict)
	errVolumeCaptureWindowUnsupported = fmt.Errorf("%w: the App Node does not support scheduled Volume capture windows", domain.ErrConflict)
)

type VolumeCaptureOptions struct {
	AllowDowntime bool
	// Timeout limits source capture, not preflight, restart or later transfer.
	Timeout  time.Duration
	node     string // a Volume Backup worker already holds this Node's capture turn
	schedule *scheduledVolumeCapture
}

type VolumeCapturePhase string

const (
	VolumeCapturePreparing  VolumeCapturePhase = "preparing"
	VolumeCaptureCapturing  VolumeCapturePhase = "capturing"
	VolumeCaptureRecovering VolumeCapturePhase = "recovering"
	VolumeCaptureStaged     VolumeCapturePhase = "staged"
	VolumeCaptureFailed     VolumeCapturePhase = "failed"
)

type VolumeCapturePriorState string

const (
	VolumeCaptureUnchanged     VolumeCapturePriorState = "unchanged"
	VolumeCaptureRestarted     VolumeCapturePriorState = "restarted"
	VolumeCaptureRestartFailed VolumeCapturePriorState = "restart_failed"
	VolumeCaptureUnverified    VolumeCapturePriorState = "unverified"
)

// VolumeCaptureStatus is the latest capture checkpoint for an App, not
// upload history. Nonzero Bytes identifies complete ciphertext on NodeID,
// even if restarting the App failed. It does not mean the App is protected.
type VolumeCaptureStatus struct {
	ID, AppID, NodeID, DeploymentID, ContainerID, Revision string
	Volumes                                                []VolumeCaptureMount
	Keys                                                   domain.InstallationBackupKeys // public status for sealing on Pantalan
	StartedAt, CapturedAt, StartBefore                     time.Time
	Bytes                                                  int64
	Phase                                                  VolumeCapturePhase
	PriorState                                             VolumeCapturePriorState
	CaptureError, RecoveryError                            string
	WasRunning                                             bool
}

func (s VolumeCaptureStatus) Pending() bool {
	return s.Phase == VolumeCapturePreparing || s.Phase == VolumeCaptureCapturing || s.Phase == VolumeCaptureRecovering
}

// BeginAppVolumeOperation takes exclusive ownership against App power,
// Deployment admission, deletion, Volume changes and other Volume operations.
// A restore must use the same gate before changing anything on its App Node.
func (d *Deployer) BeginAppVolumeOperation(ctx context.Context, appID string) (func(), error) {
	return d.beginAppVolumeOperation(ctx, appID, false)
}

func (d *Deployer) beginAppVolumeOperation(ctx context.Context, appID string, replacement bool) (func(), error) {
	d.starting.Lock()
	defer d.starting.Unlock()
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return nil, err
	}
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return nil, err
	}
	if app.PendingNodeID != "" {
		return nil, errNodeMovePending
	}
	if !replacement && slices.Contains(app.FencedVolumeNodes, recoveryNodeID(app.NodeID)) {
		return nil, ErrVolumeSourceFenced
	}
	if err := d.notInFlight(ctx, app); err != nil {
		return nil, err
	}
	return d.ownAppVolumeOperation(appID), nil
}

// Caller holds starting for writing.
func (d *Deployer) ownAppVolumeOperation(appID string) func() {
	done := make(chan struct{})
	d.volumeOperations[appID] = done
	return func() {
		d.starting.Lock()
		delete(d.volumeOperations, appID)
		close(done)
		d.starting.Unlock()
	}
}

// Caller holds starting.
func (d *Deployer) checkAppVolumeOperation(ctx context.Context, appID string) error {
	if d.volumeOperations[appID] != nil {
		return ErrAppVolumeOperation
	}
	if state, err := d.volumeSet(ctx, appID); err != nil {
		return err
	} else if state.Pending() {
		return ErrVolumeSetReconcile
	}
	if d.deps.VolumeCaptures != nil {
		active, err := d.deps.VolumeCaptures.VolumeCapturePending(ctx, appID)
		if err != nil {
			return err
		}
		if active {
			return ErrAppVolumeOperation
		}
	}
	return nil
}

func (d *Deployer) VolumeCaptureStatus(ctx context.Context, appID string) (VolumeCaptureStatus, error) {
	if d.deps.VolumeCaptures == nil {
		return VolumeCaptureStatus{}, domain.ErrNotFound
	}
	return d.deps.VolumeCaptures.GetVolumeCapture(ctx, appID)
}

// CaptureVolumes stages all active App Volumes on their App Node. It returns
// after prior-state handling, or leaves a durable exclusion if the Node has
// become unreachable. Do not fetch staged bytes while the status is pending.
func (d *Deployer) CaptureVolumes(ctx context.Context, appID string, opts VolumeCaptureOptions) (VolumeCaptureStatus, error) {
	return d.captureVolumes(ctx, appID, domain.NewID(), opts)
}

func (d *Deployer) captureVolumes(ctx context.Context, appID, id string, opts VolumeCaptureOptions) (VolumeCaptureStatus, error) {
	if !opts.AllowDowntime {
		return VolumeCaptureStatus{}, domain.InvalidField("allow_downtime", "Confirm that this Volume Backup may stop the App.")
	}
	if d.deps.Recovery != nil {
		return VolumeCaptureStatus{}, ErrRecoveryConflict
	}
	if opts.Timeout < 0 {
		return VolumeCaptureStatus{}, domain.InvalidField("timeout", "Capture timeout cannot be negative.")
	}
	if opts.Timeout == 0 {
		opts.Timeout = volumeBackupCaptureDefault
	}
	if d.deps.VolumeCaptures == nil || d.deps.VolumeBackupKeys == nil {
		return VolumeCaptureStatus{}, fmt.Errorf("%w: Volume capture is not configured", domain.ErrConflict)
	}

	d.starting.RLock()
	err := d.checkAppVolumeOperation(ctx, appID)
	d.starting.RUnlock()
	if err != nil {
		return VolumeCaptureStatus{}, err
	}
	status, err := d.volumeCapturePlan(ctx, appID, id)
	if err != nil {
		return status, err
	}
	preflight := ctx
	var deadline time.Time
	if s := opts.schedule; s != nil {
		deadline = s.slot.ScheduledAt.Add(volumeBackupWindow)
		status.StartBefore = deadline
		left := deadline.Sub(d.deps.Now())
		if left <= 0 {
			return status, ErrVolumeBackupWindowMissed
		}
		var cancel context.CancelFunc
		preflight, cancel = context.WithTimeout(ctx, left)
		defer cancel()
	}
	reply, err := d.volumeCaptureOnNode(preflight, status, VolumeCaptureCheck, false, 0)
	if err != nil || reply.Problem != "" {
		if opts.schedule != nil && errors.Is(preflight.Err(), context.DeadlineExceeded) {
			return status, ErrVolumeBackupWindowMissed
		}
		return status, errors.Join(errVolumeCapturePreflight, err, captureProblem(reply.Problem))
	}
	if !deadline.IsZero() && !reply.StartBefore.Equal(deadline) {
		return status, errVolumeCaptureWindowUnsupported
	}

	release, err := d.BeginAppVolumeOperation(ctx, appID)
	if err != nil {
		return status, err
	}
	defer release()
	if d.deps.VolumeBackups != nil {
		b, err := d.deps.VolumeBackups.OutstandingVolumeBackup(ctx, appID)
		if err == nil && b.ID != id {
			return status, errVolumeBackupOutstanding
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return status, err
		}
	}
	status, err = d.volumeCapturePlan(ctx, appID, id)
	if err != nil {
		return status, err
	}
	if opts.node == "" {
		release, err := d.takeVolumeCaptureTurn(ctx, status.NodeID)
		if err != nil {
			return status, err
		}
		defer release()
	} else if opts.node != status.NodeID {
		return status, errNodeMovePending
	}
	status.StartBefore = deadline
	node, err := d.deps.Nodes.Get(ctx, status.NodeID)
	if err != nil {
		return status, err
	}
	turn, err := d.deps.Turns.Backup(node)
	if err != nil {
		return status, err
	}
	defer turn()
	status.Phase = VolumeCapturePreparing
	store := d.deps.VolumeCaptures
	if err := store.SaveVolumeCapture(ctx, status); err != nil {
		return status, err
	}
	prepared, opErr := d.volumeCaptureOnNode(preflight, status, VolumeCapturePrepare, false, 0)
	opErr = errors.Join(opErr, captureProblem(prepared.Problem))
	if opErr == nil {
		status.Phase = VolumeCaptureCapturing
		opErr = store.SaveVolumeCapture(ctx, status)
		if opErr == nil && opts.schedule != nil {
			opErr = d.checkVolumeBackupCaptureWindow(ctx, opts.schedule, status.StartBefore)
		}
		if opErr == nil {
			if status.WasRunning && d.deps.ExpectVolumeCaptureStop != nil {
				defer d.deps.ExpectVolumeCaptureStop(status.ContainerID)()
			}
			captured, err := d.volumeCaptureOnNode(ctx, status, VolumeCaptureRun, false, opts.Timeout)
			opErr = err
			switch {
			case captured.Problem == volumeBackupWindowMissedMessage:
				opErr = ErrVolumeBackupWindowMissed
			case captured.TimedOut:
				opErr = errVolumeCaptureTimeout
			case captured.Problem != "":
				opErr = errors.Join(err, errors.New(captured.Problem))
			}
		}
	} else if opts.schedule != nil {
		if errors.Is(preflight.Err(), context.DeadlineExceeded) {
			opErr = ErrVolumeBackupWindowMissed
		} else {
			opErr = errors.Join(errVolumeCapturePreflight, opErr)
		}
	}
	if opErr != nil {
		status.CaptureError = opErr.Error()
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	status, recoverErr := d.finishVolumeCapture(cleanup, status)
	if status.Phase == VolumeCaptureStaged {
		opErr = nil // the durable Node answer supersedes an interrupted RPC
	}
	return status, errors.Join(opErr, recoverErr)
}

func captureProblem(problem string) error {
	if problem == "" {
		return nil
	}
	return fmt.Errorf("%w: %s", domain.ErrConflict, problem)
}

func (d *Deployer) volumeCapturePlan(ctx context.Context, appID, id string) (VolumeCaptureStatus, error) {
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return VolumeCaptureStatus{}, err
	}
	if app.PendingNodeID != "" {
		return VolumeCaptureStatus{}, errNodeMovePending
	}
	if err := d.notInFlight(ctx, app); err != nil {
		return VolumeCaptureStatus{}, err
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return VolumeCaptureStatus{}, errNotLive
	}
	if err != nil {
		return VolumeCaptureStatus{}, err
	}
	status := VolumeCaptureStatus{
		ID: id, AppID: appID, NodeID: cmp.Or(dep.NodeID, domain.FirstNodeID), DeploymentID: dep.ID,
		ContainerID: dep.ContainerID, Revision: dep.Commit, WasRunning: app.RunState != domain.AppStopped, StartedAt: d.deps.Now().UTC(),
	}
	for _, v := range app.Volumes {
		if v.Removed {
			return status, captureProblem("deploy pending Volume changes before taking a Volume Backup")
		}
		status.Volumes = append(status.Volumes, VolumeCaptureMount{ID: v.ID, Name: volumeName(app.ID, v.ID), Path: v.Path})
	}
	if len(status.Volumes) == 0 {
		return status, captureProblem("the App has no active Volumes")
	}
	status.Keys, err = d.deps.VolumeBackupKeys.Status(ctx)
	if err == nil && status.Keys.Recipient == "" {
		err = captureProblem("set up an Installation Backup recipient before taking a Volume Backup")
	}
	return status, err
}

func (d *Deployer) volumeCaptureOnNode(ctx context.Context, status VolumeCaptureStatus, action VolumeCaptureAction, resume bool, limit time.Duration) (VolumeCaptureReply, error) {
	node, err := d.deps.AppNodes.Reach(status.NodeID)
	if err != nil {
		return VolumeCaptureReply{}, err
	}
	return node.VolumeCapture(ctx, VolumeCaptureRequest{
		Action: action, ID: status.ID, AppID: status.AppID, DeploymentID: status.DeploymentID,
		ContainerID: status.ContainerID, Volumes: status.Volumes, Recipient: status.Keys.Recipient, WasRunning: status.WasRunning, Resume: resume, Timeout: limit, StartBefore: status.StartBefore,
	})
}

// finishVolumeCapture runs while this invocation owns the App. The Node
// rechecks its durable reservation and the original container before Resume.
func (d *Deployer) finishVolumeCapture(ctx context.Context, status VolumeCaptureStatus) (VolumeCaptureStatus, error) {
	store := d.deps.VolumeCaptures
	dep, err := d.deps.Deployments.LiveDeployment(ctx, status.AppID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return status, err
	}
	app, err := d.deps.Apps.GetApp(ctx, status.AppID)
	if err != nil {
		return status, err
	}
	match := dep.ID == status.DeploymentID && dep.ContainerID == status.ContainerID && cmp.Or(dep.NodeID, domain.FirstNodeID) == status.NodeID
	// Only a durably admitted Run could have stopped the original container.
	resume := d.deps.Recovery == nil && match && status.WasRunning && app.RunState != domain.AppStopped && status.Phase != VolumeCapturePreparing
	wasPreparing := status.Phase == VolumeCapturePreparing
	if !wasPreparing {
		status.Phase = VolumeCaptureRecovering
		if err := store.SaveVolumeCapture(ctx, status); err != nil {
			return status, err
		}
	}
	reply, err := d.volumeCaptureOnNode(ctx, status, VolumeCaptureFinish, resume, 0)
	if err != nil {
		status.RecoveryError = "prior state could not be verified; waiting for the App Node"
		d.notifyVolumeCaptureRecovery(ctx, status, status.RecoveryError)
		return status, errors.Join(fmt.Errorf("%w: %w", ErrVolumeCaptureRestart, err), store.SaveVolumeCapture(ctx, status))
	}
	pending := status
	status.Bytes, status.CapturedAt = reply.Bytes, reply.CapturedAt
	status.PriorState, status.RecoveryError = reply.PriorState, reply.Problem
	if wasPreparing && match && reply.PriorState == VolumeCaptureUnverified {
		status.PriorState, status.RecoveryError = VolumeCaptureUnchanged, "" // no Run was sent
	}
	if !match {
		status.PriorState, status.RecoveryError = VolumeCaptureUnverified, "the original live Deployment could not be verified"
	}
	if resume && reply.Stopped && status.PriorState != VolumeCaptureRestarted {
		if err := d.deps.Apps.SetAppRunState(ctx, status.AppID, domain.AppStopped, status.DeploymentID); err != nil {
			return status, err
		}
	}
	if match && status.PriorState == VolumeCaptureRestarted {
		d.deps.Serving.refreshLiveRoute(ctx, status.AppID)
	}
	status.Phase = VolumeCaptureFailed
	if status.Bytes > 0 {
		status.Phase = VolumeCaptureStaged
		status.CaptureError = "" // the Node confirmed the capture survived, even if its answer was lost
	} else if status.CaptureError == "" {
		status.CaptureError = "Volume capture was interrupted before staging completed"
	}
	var recoveryErr error
	if status.RecoveryError != "" {
		d.notifyVolumeCaptureRecovery(ctx, status, status.RecoveryError)
		recoveryErr = fmt.Errorf("%w: %s", ErrVolumeCaptureRestart, status.RecoveryError)
	}
	if err := store.SaveVolumeCapture(ctx, status); err != nil {
		return pending, errors.Join(recoveryErr, err)
	}
	return status, recoveryErr
}

func (d *Deployer) recoverVolumeCaptures(ctx context.Context, node string) error {
	if d.deps.Recovery != nil || d.deps.VolumeCaptures == nil {
		return nil
	}
	pending, err := d.deps.VolumeCaptures.PendingVolumeCaptures(ctx, node)
	if err != nil {
		return err
	}
	for _, status := range pending {
		d.starting.Lock()
		for done := d.volumeOperations[status.AppID]; done != nil; done = d.volumeOperations[status.AppID] {
			// A new link may reach us before the failed request releases
			// ownership. Take over only after its own cleanup has ended.
			d.starting.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
			d.starting.Lock()
		}
		// The pending list is a snapshot; don't act on a superseded checkpoint.
		current, err := d.VolumeCaptureStatus(ctx, status.AppID)
		if err != nil || current.ID != status.ID || !current.Pending() {
			d.starting.Unlock()
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			continue
		}
		release := d.ownAppVolumeOperation(status.AppID)
		d.starting.Unlock()
		cleanup, cancel := context.WithTimeout(ctx, time.Minute)
		_, err = d.finishVolumeCapture(cleanup, current)
		cancel()
		release()
		if err != nil {
			d.deps.Log.Warn("recover App Volume capture", "app", status.AppID, "err", err)
		}
	}
	return nil
}

func (d *Deployer) notifyVolumeCaptureRecovery(ctx context.Context, status VolumeCaptureStatus, problem string) {
	if d.deps.Notifications == nil {
		return
	}
	app, err := d.deps.Apps.GetApp(ctx, status.AppID)
	if err != nil {
		return
	}
	subject := domain.NotificationSubject{ID: app.ID, AppID: app.ID, Name: app.Name, ProjectID: app.ProjectID, ProjectName: projectName(ctx, d.deps.Projects, app.ProjectID)}
	if err := d.deps.Notifications.NotifyFailure(ctx, domain.NotificationCrashed, subject, status.ID+problem, "Volume Backup of "+app.Name+": "+problem); err != nil {
		d.deps.Log.Warn("notify of App Volume recovery", "app", app.ID, "err", err)
	}
}
