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

type VolumeSetPhase string

const (
	VolumeSetStaging    VolumeSetPhase = "staging"
	VolumeSetSwitching  VolumeSetPhase = "switching"
	VolumeSetRetained   VolumeSetPhase = "retained"
	VolumeSetDiscarding VolumeSetPhase = "discarding"
)

// VolumeSetStatus is the durable checkpoint for an App's restore and retained set.
// A non-retained checkpoint needs explicit reconciliation; it never auto-resumes.
// Restored identifies the selected set (false selects the pre-restore set).
type VolumeSetStatus struct {
	ID            string                `json:"id"`
	AppID         string                `json:"app_id"`
	NodeID        string                `json:"node_id"`
	Phase         VolumeSetPhase        `json:"phase"`
	Restored      bool                  `json:"restored"`
	Sequence      uint64                `json:"sequence"`
	Volumes       []VolumeRestoreVolume `json:"volumes"`
	RetainedBytes int64                 `json:"retained_bytes"`
	Root          string                `json:"root,omitempty"`
	Filesystem    [2]int32              `json:"filesystem"`
}

func (s VolumeSetStatus) Pending() bool { return s.ID != "" && s.Phase != VolumeSetRetained }

type VolumeSetAction string

const (
	VolumeSetSpace     VolumeSetAction = "space"
	VolumeSetCheck     VolumeSetAction = "check"
	VolumeSetStop      VolumeSetAction = "stop"
	VolumeSetReserve   VolumeSetAction = "reserve"
	VolumeSetStage     VolumeSetAction = "stage"
	VolumeSetSwitch    VolumeSetAction = "switch"
	VolumeSetReconcile VolumeSetAction = "reconcile"
	VolumeSetDiscard   VolumeSetAction = "discard"
	VolumeSetMeasure   VolumeSetAction = "measure"
)

// VolumeSetRequest carries identities and capacity, never credentials or keys.
// Only Stage receives archive data, through its separate authenticated stream.
type VolumeSetRequest struct {
	Action                               VolumeSetAction
	ID, AppID, DeploymentID, ContainerID string
	Volumes                              []VolumeRestoreVolume
	Restored                             bool
	Sequence                             uint64
	Root                                 string
	Filesystem                           [2]int32
	RequiredBytes, RequiredInodes        uint64
}

type VolumeSetReply struct {
	Space         *VolumeRestoreSpace
	Restored      bool
	RetainedBytes int64
	Problem       string
}

var (
	ErrVolumeSetRetained  = fmt.Errorf("%w: resolve the retained Volume set first", domain.ErrConflict)
	ErrVolumeSetReconcile = fmt.Errorf("%w: reconcile the interrupted Volume Restore on its App Node", domain.ErrConflict)
)

func (d *Deployer) volumeSet(ctx context.Context, appID string) (VolumeSetStatus, error) {
	if d.deps.VolumeSets != nil {
		s, err := d.deps.VolumeSets.GetVolumeSet(ctx, appID)
		if !errors.Is(err, domain.ErrNotFound) {
			return s, err
		}
	}
	return VolumeSetStatus{}, nil
}

// VolumeSetStatus reports the checkpoint even when the retained data's Node
// cannot be reached to measure its current disk usage.
func (d *Deployer) VolumeSetStatus(ctx context.Context, appID string) (VolumeSetStatus, error) {
	if _, err := d.deps.Apps.GetApp(ctx, appID); err != nil {
		return VolumeSetStatus{}, err
	}
	s, err := d.volumeSet(ctx, appID)
	if err != nil || s.Phase != VolumeSetRetained {
		return s, err
	}
	req := s.request(VolumeSetMeasure)
	reply, err := d.volumeSetCall(ctx, s.NodeID, req, nil)
	s.RetainedBytes = reply.RetainedBytes
	return s, err
}

func (s VolumeSetStatus) request(action VolumeSetAction) VolumeSetRequest {
	return VolumeSetRequest{Action: action, ID: s.ID, AppID: s.AppID, Volumes: s.Volumes, Restored: s.Restored, Sequence: s.Sequence, Root: s.Root, Filesystem: s.Filesystem}
}

func (d *Deployer) volumeSetCall(ctx context.Context, nodeID string, req VolumeSetRequest, archive VolumeRestoreArchive) (VolumeSetReply, error) {
	node, err := d.deps.AppNodes.Reach(nodeID)
	if err != nil {
		return VolumeSetReply{}, err
	}
	reply, err := node.VolumeSet(ctx, req, archive)
	if err == nil && reply.Problem != "" {
		err = domain.ConflictingField("volumes", reply.Problem)
	}
	return reply, err
}

// RestoreVolumes consumes an explicitly confirmed preparation. It never
// starts the App, changes assignment, or publishes a partly switched set.
func (d *Deployer) RestoreVolumes(ctx context.Context, p *PreparedVolumeRestore, confirmation string) (s VolumeSetStatus, err error) {
	if p == nil {
		return s, domain.InvalidField("confirmation", "Prepare a Volume Restore first.")
	}
	if d.deps.VolumeSets == nil {
		return s, errors.New("Volume Restore is not configured")
	}
	preview := p.Preview()
	release, err := d.BeginAppVolumeOperation(ctx, preview.Target.AppID)
	if err != nil {
		return s, err
	}
	defer release()
	if previous, err := d.volumeSet(ctx, preview.Target.AppID); err != nil || previous.ID != "" {
		if err != nil {
			return previous, err
		}
		return previous, ErrVolumeSetRetained
	}
	turn, err := d.volumeSetTurn(ctx, preview.Target.NodeID)
	if err != nil {
		return s, err
	}
	defer turn()
	err = p.WithConfirmedArchive(ctx, confirmation, func(archive VolumeRestoreArchive) error {
		s = VolumeSetStatus{
			ID: domain.NewID(), AppID: preview.Target.AppID, NodeID: preview.Target.NodeID, Volumes: preview.Volumes,
			Phase: VolumeSetStaging, Root: p.observed.root, Filesystem: p.observed.filesystem,
		}
		req := s.request(VolumeSetCheck)
		req.ContainerID, req.DeploymentID = preview.Target.ContainerID, preview.Target.DeploymentID
		req.RequiredBytes, req.RequiredInodes = preview.RequiredBytes, preview.RequiredInodes
		if _, err := d.volumeSetCall(ctx, s.NodeID, req, nil); err != nil {
			s = VolumeSetStatus{}
			return err
		}
		if err := d.deps.VolumeSets.SaveVolumeSet(ctx, s); err != nil {
			return err
		}
		if err := d.stopForVolumeSet(ctx, s, req); err != nil {
			return errors.Join(err, ErrVolumeSetReconcile)
		}
		req.Action = VolumeSetReserve
		_, err := d.volumeSetCall(ctx, s.NodeID, req, nil)
		if err == nil {
			req.Action = VolumeSetStage
			_, err = d.volumeSetCall(ctx, s.NodeID, req, archive)
		}
		if err = errors.Join(err, ctx.Err()); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if e := d.discardVolumeSet(cleanup, s); e != nil {
				return errors.Join(err, e, ErrVolumeSetReconcile)
			}
			s = VolumeSetStatus{}
			return err
		}
		s, err = d.switchVolumeSet(ctx, s, req)
		return err
	})
	return s, err
}

// RollbackVolumes trades the selected set for the retained one, preserving
// the displaced data even if it includes writes made after the restore.
func (d *Deployer) RollbackVolumes(ctx context.Context, appID, setID string, confirmLossOfActiveWrites bool) (s VolumeSetStatus, err error) {
	if !confirmLossOfActiveWrites {
		return s, domain.InvalidField("confirmation", "Confirm replacing the active Volume set, including any new writes.")
	}
	release, err := d.BeginAppVolumeOperation(ctx, appID)
	if err != nil {
		return s, err
	}
	defer release()
	s, err = d.matchesVolumeSet(ctx, appID, setID, false)
	if err != nil {
		return s, err
	}
	turn, req, err := d.volumeSetTarget(ctx, s, VolumeSetCheck)
	if err != nil {
		return s, err
	}
	defer turn()
	if _, err = d.volumeSetCall(ctx, s.NodeID, req, nil); err != nil {
		return s, err
	}
	s.Phase = VolumeSetSwitching
	s.Sequence++
	if err = d.deps.VolumeSets.SaveVolumeSet(ctx, s); err != nil {
		return s, err
	}
	if err = d.stopForVolumeSet(ctx, s, req); err != nil {
		return s, errors.Join(err, ErrVolumeSetReconcile)
	}
	return d.applyVolumeSetSwitch(ctx, s, req)
}

func (d *Deployer) switchVolumeSet(ctx context.Context, s VolumeSetStatus, req VolumeSetRequest) (VolumeSetStatus, error) {
	s.Phase = VolumeSetSwitching
	s.Sequence++
	if err := d.deps.VolumeSets.SaveVolumeSet(ctx, s); err != nil {
		return s, errors.Join(err, ErrVolumeSetReconcile)
	}
	return d.applyVolumeSetSwitch(ctx, s, req)
}

func (d *Deployer) applyVolumeSetSwitch(ctx context.Context, s VolumeSetStatus, req VolumeSetRequest) (VolumeSetStatus, error) {
	req.Action, req.Sequence, req.Restored = VolumeSetSwitch, s.Sequence, !s.Restored
	reply, err := d.volumeSetCall(ctx, s.NodeID, req, nil)
	if err != nil {
		return s, errors.Join(err, ErrVolumeSetReconcile)
	}
	if reply.Restored != req.Restored {
		return s, ErrVolumeSetReconcile
	}
	return d.finishVolumeSetSwitch(ctx, s, reply)
}

func (d *Deployer) finishVolumeSetSwitch(ctx context.Context, s VolumeSetStatus, reply VolumeSetReply) (VolumeSetStatus, error) {
	completed := s
	completed.Phase, completed.Restored = VolumeSetRetained, reply.Restored
	if err := d.deps.VolumeSets.SaveVolumeSet(context.WithoutCancel(ctx), completed); err != nil {
		return s, errors.Join(err, ErrVolumeSetReconcile)
	}
	completed.RetainedBytes = reply.RetainedBytes
	return completed, nil
}

// DiscardRetainedVolumes deletes only the unselected set, never the active mounts.
func (d *Deployer) DiscardRetainedVolumes(ctx context.Context, appID, setID string, confirm bool) error {
	if !confirm {
		return domain.InvalidField("confirmation", "Confirm permanent deletion of the retained Volume set.")
	}
	release, err := d.BeginAppVolumeOperation(ctx, appID)
	if err != nil {
		return err
	}
	defer release()
	s, err := d.matchesVolumeSet(ctx, appID, setID, false)
	if err != nil {
		return err
	}
	turn, err := d.volumeSetTurn(ctx, s.NodeID)
	if err != nil {
		return err
	}
	defer turn()
	s.Phase = VolumeSetDiscarding
	if err := d.deps.VolumeSets.SaveVolumeSet(ctx, s); err != nil {
		return err
	}
	if err := d.discardVolumeSet(ctx, s); err != nil {
		return errors.Join(err, ErrVolumeSetReconcile)
	}
	return nil
}

func (d *Deployer) discardVolumeSet(ctx context.Context, s VolumeSetStatus) error {
	if _, err := d.volumeSetCall(ctx, s.NodeID, s.request(VolumeSetDiscard), nil); err != nil {
		return err
	}
	return d.deps.VolumeSets.DeleteVolumeSet(context.WithoutCancel(ctx), s.AppID)
}

// ReconcileVolumeRestore is an explicit resolution, not a retry of the restore.
// It adopts a completed switch or undoes a partial one; staging is discarded.
func (d *Deployer) ReconcileVolumeRestore(ctx context.Context, appID, setID string) (s VolumeSetStatus, err error) {
	d.starting.Lock()
	s, err = d.matchesVolumeSet(ctx, appID, setID, true)
	if err == nil && d.volumeOperations[appID] != nil {
		err = ErrAppVolumeOperation
	}
	if err != nil {
		d.starting.Unlock()
		return s, err
	}
	release := d.ownAppVolumeOperation(appID)
	d.starting.Unlock()
	defer release()
	turn, req, err := d.volumeSetTarget(ctx, s, VolumeSetReconcile)
	if err != nil {
		return s, err
	}
	defer turn()
	if s.Phase == VolumeSetDiscarding {
		if err := d.discardVolumeSet(ctx, s); err != nil {
			return s, err
		}
		return VolumeSetStatus{}, nil
	}
	if err := d.stopForVolumeSet(ctx, s, req); err != nil {
		return s, err
	}
	if s.Phase == VolumeSetSwitching {
		reply, err := d.volumeSetCall(ctx, s.NodeID, req, nil)
		if err != nil {
			return s, err
		}
		// An aborted first switch has no previous retained set. Later aborted
		// switches keep the already retained data.
		if s.Sequence != 1 || reply.Restored {
			return d.finishVolumeSetSwitch(ctx, s, reply)
		}
		s.Phase = VolumeSetStaging
		if err := d.deps.VolumeSets.SaveVolumeSet(ctx, s); err != nil {
			return s, err
		}
	}
	if err := d.discardVolumeSet(ctx, s); err != nil {
		return s, err
	}
	return VolumeSetStatus{}, nil
}

func (d *Deployer) matchesVolumeSet(ctx context.Context, appID, setID string, pending bool) (VolumeSetStatus, error) {
	s, err := d.volumeSet(ctx, appID)
	if err != nil {
		return s, err
	}
	if s.ID == "" || s.ID != setID || s.Pending() != pending {
		return s, domain.ConflictingField("id", "The Volume set changed. Read the App's Volume Restore status again.")
	}
	return s, nil
}

func (d *Deployer) volumeSetTurn(ctx context.Context, nodeID string) (func(), error) {
	node, err := d.deps.Nodes.Get(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if node.Role != domain.NodeRoleApp {
		return nil, volumeRestoreMismatch()
	}
	return d.deps.Turns.Backup(node)
}

func (d *Deployer) volumeSetTarget(ctx context.Context, s VolumeSetStatus, action VolumeSetAction) (func(), VolumeSetRequest, error) {
	req := s.request(action)
	app, err := d.deps.Apps.GetApp(ctx, s.AppID)
	if err != nil {
		return nil, req, err
	}
	if cmp.Or(app.NodeID, domain.FirstNodeID) != s.NodeID || app.PendingNodeID != "" || len(app.Volumes) != len(s.Volumes) {
		return nil, req, volumeRestoreMismatch()
	}
	for _, v := range app.Volumes {
		if v.Removed || !slices.Contains(s.Volumes, VolumeRestoreVolume{ID: v.ID, Path: v.Path}) {
			return nil, req, volumeRestoreMismatch()
		}
	}
	if err := d.notInFlight(ctx, app); err != nil {
		return nil, req, err
	}
	dep, err := d.deps.Deployments.LiveDeployment(ctx, app.ID)
	if err == nil {
		if cmp.Or(dep.NodeID, domain.FirstNodeID) != s.NodeID {
			return nil, req, errNodeMovePending
		}
		req.DeploymentID, req.ContainerID = dep.ID, dep.ContainerID
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, req, err
	}
	turn, err := d.volumeSetTurn(ctx, s.NodeID)
	return turn, req, err
}

func (d *Deployer) stopForVolumeSet(ctx context.Context, s VolumeSetStatus, req VolumeSetRequest) error {
	// Once isolated, leave the App stopped even when the requester goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if store := d.deps.VolumeBackupSchedules; store != nil {
		if err := store.SetVolumeBackupScheduleHold(ctx, s.AppID, true); err != nil {
			return err
		}
	}
	if err := d.deps.Serving.isolateVolumes(ctx, s.AppID, s.NodeID); err != nil {
		return err
	}
	if req.ContainerID != "" && d.deps.ExpectVolumeCaptureStop != nil {
		defer d.deps.ExpectVolumeCaptureStop(req.ContainerID)()
	}
	req.Action = VolumeSetStop
	if _, err := d.volumeSetCall(ctx, s.NodeID, req, nil); err != nil {
		return err
	}
	return d.deps.Apps.SetAppRunState(ctx, s.AppID, domain.AppStopped, req.DeploymentID)
}
