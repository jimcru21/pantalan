package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	errVolumeBackupOutstanding = fmt.Errorf("%w: resolve the outstanding Volume Backup before taking another or deleting the App", domain.ErrConflict)
	errVolumeBackupDestination = fmt.Errorf("%w: configure an S3 Backup destination before uploading a Volume Backup", domain.ErrConflict)
)

type VolumeBackupOptions struct {
	AllowDowntime  bool
	CaptureTimeout time.Duration
	Origin         domain.VolumeBackupOrigin // empty means manual
	schedule       *scheduledVolumeCapture
}

// StartVolumeBackup reserves durable history before starting a worker. The
// capture timeout applies only on the source Node, never to the transfer.
func (d *Deployer) StartVolumeBackup(ctx context.Context, app string, opts VolumeBackupOptions) (domain.VolumeBackup, error) {
	if !opts.AllowDowntime {
		return domain.VolumeBackup{}, domain.InvalidField("allow_downtime", "Confirm that this Volume Backup may stop the App.")
	}
	if opts.CaptureTimeout < 0 {
		return domain.VolumeBackup{}, domain.InvalidField("capture_timeout", "Capture timeout cannot be negative.")
	}
	if err := d.allowVolumeBackup(); err != nil {
		return domain.VolumeBackup{}, err
	}
	if opts.Origin == "" {
		opts.Origin = domain.VolumeBackupManual
	}
	// Reserve against App deletion before a worker can take over capture.
	d.starting.RLock()
	defer d.starting.RUnlock()
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	if d.volumeBackupActive[app] {
		return domain.VolumeBackup{}, errVolumeBackupOutstanding
	}
	if b, err := d.outstandingVolumeBackup(ctx, app); err == nil && b.Outstanding() {
		return domain.VolumeBackup{}, errVolumeBackupOutstanding
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.VolumeBackup{}, err
	}
	if err := d.checkAppVolumeOperation(ctx, app); err != nil {
		return domain.VolumeBackup{}, err
	}
	if s := opts.schedule; s != nil {
		if err := d.checkVolumeBackupCaptureWindow(ctx, s, s.slot.ScheduledAt.Add(volumeBackupWindow)); err != nil {
			return domain.VolumeBackup{}, err
		}
	}
	cfg, err := d.volumeBackupDestination(ctx)
	if err != nil {
		return domain.VolumeBackup{}, err
	}
	plan, err := d.volumeCapturePlan(ctx, app, domain.NewID())
	if err != nil {
		return domain.VolumeBackup{}, err
	}
	release, err := d.takeVolumeCaptureTurn(ctx, plan.NodeID)
	if err != nil {
		return domain.VolumeBackup{}, err
	}
	if s := opts.schedule; s != nil {
		s.slot.Status, s.slot.BackupID = domain.VolumeBackupSlotRunning, plan.ID
		claimed, err := d.deps.VolumeBackupSchedules.ClaimVolumeBackupSlot(ctx, s.schedule, s.slot)
		if err != nil {
			release()
			return domain.VolumeBackup{}, err
		}
		if !claimed {
			release()
			return domain.VolumeBackup{}, errVolumeBackupSlotChanged
		}
	}
	dest := cfg.Destination
	b := domain.VolumeBackup{
		ID: plan.ID, AppID: app, Origin: opts.Origin, StartedAt: plan.StartedAt,
		Phase: domain.VolumeBackupCapturing, Status: domain.VolumeBackupRunning, Provider: dest.Provider,
		Object: domain.BackupObject{Endpoint: dest.Endpoint, Bucket: dest.Bucket, Region: dest.Region, Key: "volume-backups/" + app + "/" + plan.ID + ".pantalan-volume-backup"},
	}
	setVolumeCaptureDetails(&b, plan)
	b, err = d.startVolumeBackupWorker(ctx, b, func(ctx context.Context, b domain.VolumeBackup) {
		capture, captureErr := func() (VolumeCaptureStatus, error) {
			defer release()
			return d.captureVolumes(ctx, app, b.ID, VolumeCaptureOptions{AllowDowntime: true, Timeout: opts.CaptureTimeout, node: plan.NodeID, schedule: opts.schedule})
		}()
		if capture.Pending() {
			b.Phase = domain.VolumeBackupRecovering
			b.RecoveryError = "Waiting for the App Node to verify the App's prior run state."
			d.recordVolumeBackup(ctx, b)
			return
		}
		if capture.NodeID != "" {
			setVolumeCaptureDetails(&b, capture)
		}
		if b.StagedBytes == 0 {
			b.Status, b.Phase = domain.VolumeBackupFailed, domain.VolumeBackupDone
			b.Error = "The App Node did not finish staging the encrypted Volume Backup. Check the original Deployment and space on the App Node."
			if opts.schedule != nil {
				switch {
				case errors.Is(captureErr, ErrVolumeBackupWindowMissed):
					b.Status, b.Error = domain.VolumeBackupMissed, volumeBackupWindowMissedMessage
				case errors.Is(captureErr, errVolumeCaptureTimeout):
					b.Error = errVolumeCaptureTimeout.Error()
				case errors.Is(captureErr, domain.ErrConflict):
					b.Status, b.Error = domain.VolumeBackupSkipped, volumeBackupScheduleReason(captureErr)
				}
			}
			d.completeVolumeBackup(ctx, &b)
			return
		}
		d.uploadVolumeBackup(ctx, b, capture, cfg)
	})
	if err != nil {
		release()
	}
	return b, err
}

// VolumeBackup returns one App's history entry, including coordinates for
// exact-object restore. History is still readable after App deletion.
func (d *Deployer) VolumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error) {
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	return d.volumeBackup(ctx, app, id)
}

func (d *Deployer) VolumeBackups(ctx context.Context, app string) ([]domain.VolumeBackup, error) {
	if d.deps.VolumeBackups == nil {
		return nil, domain.ErrNotFound
	}
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	if _, err := d.outstandingVolumeBackup(ctx, app); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	return d.deps.VolumeBackups.ListVolumeBackups(ctx, app)
}

func (d *Deployer) volumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error) {
	if d.deps.VolumeBackups == nil {
		return domain.VolumeBackup{}, domain.ErrNotFound
	}
	b, err := d.deps.VolumeBackups.GetVolumeBackup(ctx, app, id)
	if err != nil {
		return b, err
	}
	return d.reconcileVolumeBackup(ctx, b)
}

func (d *Deployer) outstandingVolumeBackup(ctx context.Context, app string) (domain.VolumeBackup, error) {
	b, err := d.deps.VolumeBackups.OutstandingVolumeBackup(ctx, app)
	if err != nil {
		return b, err
	}
	return d.reconcileVolumeBackup(ctx, b)
}

func (d *Deployer) recoverVolumeBackups(ctx context.Context) error {
	if d.deps.VolumeBackups == nil {
		return nil
	}
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	backups, err := d.deps.VolumeBackups.OutstandingVolumeBackups(ctx)
	if err != nil {
		return err
	}
	for _, b := range backups {
		if _, err := d.reconcileVolumeBackup(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

// The capture checkpoint is authoritative about whether prior-state handling
// finished and what survived a crash. Never replay downtime after restart.
// This also promotes pending capture recovery when an added Node reconnects.
func (d *Deployer) reconcileVolumeBackup(ctx context.Context, b domain.VolumeBackup) (domain.VolumeBackup, error) {
	if d.volumeBackupActive[b.AppID] || b.Phase == domain.VolumeBackupDone {
		return b, nil
	}
	switch b.Phase {
	case domain.VolumeBackupCapturing, domain.VolumeBackupRecovering:
		s, err := d.VolumeCaptureStatus(ctx, b.AppID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return b, err
		}
		if s.ID == b.ID {
			if s.Pending() {
				if b.Phase == domain.VolumeBackupRecovering {
					return b, nil
				}
				b.Phase = domain.VolumeBackupRecovering
				b.RecoveryError = "Waiting for the App Node to verify the App's prior run state."
				return b, d.deps.VolumeBackups.SaveVolumeBackup(ctx, b)
			}
			setVolumeCaptureDetails(&b, s)
		}
		if b.StagedBytes == 0 {
			b.Status, b.Error = domain.VolumeBackupFailed, "Volume capture was interrupted before staging completed."
		} else {
			b.Status, b.Error = domain.VolumeBackupUnprotected, "Encrypted staging survived the interrupted backup. Retry the upload or discard staging."
		}
	case domain.VolumeBackupTransferring:
		b.Status, b.Error = domain.VolumeBackupUnprotected, "Transfer from the App Node was interrupted. Retry the upload or discard staging."
	case domain.VolumeBackupUploading:
		b.Status, b.Error = domain.VolumeBackupUnprotected, "S3 upload was interrupted without a recorded confirmation. Retry the upload or discard staging."
	case domain.VolumeBackupCleaning:
		b.CleanupError = "Staging cleanup was interrupted. Try again when the App Node is reachable."
	}
	if b.CompletedAt == nil {
		now := d.deps.Now().UTC()
		b.CompletedAt = &now
	}
	b.Phase = domain.VolumeBackupDone
	return b, d.deps.VolumeBackups.SaveVolumeBackup(ctx, b)
}

func setVolumeCaptureDetails(b *domain.VolumeBackup, s VolumeCaptureStatus) {
	b.NodeID, b.Revision = s.NodeID, s.Revision
	b.Volumes = make([]domain.VolumeBackupVolume, len(s.Volumes))
	for i, v := range s.Volumes {
		b.Volumes[i] = domain.VolumeBackupVolume{ID: v.ID, MountPath: v.Path}
	}
	b.SigningFingerprint, b.RecipientFingerprint = s.Keys.SigningFingerprint, s.Keys.RecipientFingerprint
	b.StagedBytes = s.Bytes
	if !s.CapturedAt.IsZero() {
		b.CapturedAt = &s.CapturedAt
	}
	b.RecoveryError = ""
	if s.RecoveryError != "" {
		b.RecoveryError = "The App's prior run state could not be restored or verified. Check the App before starting it."
	}
}

// RetryVolumeBackup never stops the App. A protected entry retries only local
// cleanup; otherwise the same ciphertext is sent to its original coordinates.
func (d *Deployer) RetryVolumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error) {
	if err := d.allowVolumeBackup(); err != nil {
		return domain.VolumeBackup{}, err
	}
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	b, err := d.volumeBackup(ctx, app, id)
	if err != nil {
		return b, err
	}
	if d.volumeBackupActive[app] || b.StagedBytes == 0 {
		return b, fmt.Errorf("%w: there is no idle encrypted Volume Backup staging to retry", domain.ErrConflict)
	}
	if b.Status == domain.VolumeBackupProtected {
		b.Phase, b.CleanupError = domain.VolumeBackupCleaning, ""
		return d.startVolumeBackupWorker(ctx, b, d.cleanVolumeBackup)
	}
	cfg, err := d.volumeBackupDestination(ctx)
	if err != nil {
		return b, err
	}
	if dest := cfg.Destination; dest.Endpoint != b.Object.Endpoint || dest.Bucket != b.Object.Bucket || dest.Region != b.Object.Region {
		return b, fmt.Errorf("%w: configure the original S3 endpoint, bucket and region to retry this Volume Backup", domain.ErrConflict)
	}
	capture, err := d.VolumeCaptureStatus(ctx, app)
	if err != nil {
		return b, err
	}
	if capture.ID != id || capture.Pending() || capture.Bytes != b.StagedBytes {
		return b, fmt.Errorf("%w: the original Volume Backup staging could not be verified", domain.ErrConflict)
	}
	b.Phase, b.Status, b.Error, b.CleanupError, b.CompletedAt = domain.VolumeBackupTransferring, domain.VolumeBackupRunning, "", "", nil
	return d.startVolumeBackupWorker(ctx, b, func(ctx context.Context, b domain.VolumeBackup) {
		d.uploadVolumeBackup(ctx, b, capture, cfg)
	})
}

// DiscardVolumeBackup removes unprotected staging, not its history or S3 object.
func (d *Deployer) DiscardVolumeBackup(ctx context.Context, app, id string) (domain.VolumeBackup, error) {
	if err := d.allowVolumeBackup(); err != nil {
		return domain.VolumeBackup{}, err
	}
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	b, err := d.volumeBackup(ctx, app, id)
	if err != nil {
		return b, err
	}
	if d.volumeBackupActive[app] || b.Status != domain.VolumeBackupUnprotected || b.StagedBytes == 0 {
		return b, fmt.Errorf("%w: there is no idle, unprotected Volume Backup staging to discard", domain.ErrConflict)
	}
	b.Phase, b.CleanupError = domain.VolumeBackupCleaning, ""
	return d.startVolumeBackupWorker(ctx, b, d.cleanVolumeBackup)
}

func (d *Deployer) RemoveVolumeBackup(ctx context.Context, app, id string) error {
	d.volumeBackupMu.Lock()
	defer d.volumeBackupMu.Unlock()
	b, err := d.volumeBackup(ctx, app, id)
	if err != nil {
		return err
	}
	if b.Outstanding() {
		return errVolumeBackupOutstanding
	}
	return d.deps.VolumeBackups.DeleteVolumeBackup(ctx, app, id)
}

func (d *Deployer) allowVolumeBackup() error {
	if d.deps.Recovery != nil {
		return ErrRecoveryConflict
	}
	if d.deps.VolumeBackups == nil || d.deps.VolumeCaptures == nil || d.deps.VolumeBackupKeys == nil ||
		d.deps.BackupDestinations == nil || d.deps.VolumeBackupUpload == nil || d.deps.SealVolumeBackup == nil || d.deps.VolumeBackupWorker == nil {
		return fmt.Errorf("%w: Volume Backup uploads are unavailable", domain.ErrConflict)
	}
	return nil
}

func (d *Deployer) volumeBackupDestination(ctx context.Context) (domain.BackupDestinationConfig, error) {
	cfg, err := d.deps.BackupDestinations.BackupDestination(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return cfg, errVolumeBackupDestination
	}
	return cfg, err
}

// Caller holds volumeBackupMu. Worker context belongs to Pantalan, not HTTP.
func (d *Deployer) startVolumeBackupWorker(ctx context.Context, b domain.VolumeBackup, run func(context.Context, domain.VolumeBackup)) (domain.VolumeBackup, error) {
	if err := d.deps.VolumeBackups.SaveVolumeBackup(ctx, b); err != nil {
		return b, err
	}
	d.volumeBackupActive[b.AppID] = true
	if !d.deps.VolumeBackupWorker(func(ctx context.Context) {
		defer func() {
			d.volumeBackupMu.Lock()
			delete(d.volumeBackupActive, b.AppID)
			d.volumeBackupMu.Unlock()
		}()
		run(ctx, b)
	}) {
		delete(d.volumeBackupActive, b.AppID)
		return b, fmt.Errorf("%w: Pantalan is stopping; retry when it is back", domain.ErrConflict)
	}
	return b, nil
}

func (d *Deployer) uploadVolumeBackup(ctx context.Context, b domain.VolumeBackup, capture VolumeCaptureStatus, cfg domain.BackupDestinationConfig) {
	turn, err := d.deps.Turns.startCountedWork(workBackup)
	if err != nil {
		b.Error = "An Upgrade is running. Retry after it completes."
	} else {
		defer turn()
		b.Phase = domain.VolumeBackupTransferring
		if !d.recordVolumeBackup(ctx, b) {
			return
		}
		b.Error = d.sendVolumeBackup(ctx, &b, capture, cfg)
	}
	if b.Error != "" {
		b.Status, b.Phase = domain.VolumeBackupUnprotected, domain.VolumeBackupDone
		d.completeVolumeBackup(ctx, &b)
		return
	}
	b.Status, b.Phase = domain.VolumeBackupProtected, domain.VolumeBackupCleaning
	// The receipt must be durable before the only on-Node copy can be removed.
	if d.completeVolumeBackup(ctx, &b) {
		d.cleanVolumeBackup(ctx, b)
	}
}

func (d *Deployer) sendVolumeBackup(ctx context.Context, b *domain.VolumeBackup, capture VolumeCaptureStatus, cfg domain.BackupDestinationConfig) string {
	node, err := d.deps.AppNodes.Reach(b.NodeID)
	if err != nil {
		return "Cannot reach the App Node to read staged ciphertext."
	}
	f, err := os.CreateTemp(d.deps.DataDir, ".volume-backup-*")
	if err != nil {
		return "Cannot create encrypted upload staging on Pantalan's Node. Check available disk space."
	}
	defer f.Close()
	// Unlink immediately: only the source Node's ciphertext survives interruption.
	if err := os.Remove(f.Name()); err != nil {
		return "Cannot unlink temporary upload staging on Pantalan's Node."
	}
	source, err := node.OpenVolumeCapture(ctx, b.AppID, b.ID)
	if err != nil {
		return "Cannot open the staged ciphertext on the App Node. Check that the Node and encrypted staging are available."
	}
	limited := &io.LimitedReader{R: source, N: capture.Bytes}
	fingerprint, err := d.deps.SealVolumeBackup(ctx, f, limited, capture, d.deps.VolumeBackupKeys)
	if err == nil {
		var extra [1]byte
		if n, end := io.ReadFull(source, extra[:]); n != 0 || !errors.Is(end, io.EOF) {
			err = errors.New("staged ciphertext length changed")
		}
	}
	_ = source.Close()
	if limited.N != 0 || ctx.Err() != nil {
		return "Transfer of staged ciphertext was interrupted. Check the App Node connection and space on Pantalan's Node, then retry."
	}
	if err != nil {
		return "Could not seal the encrypted Volume Backup. Check staging, disk space and the installation signing identity."
	}
	if b.Fingerprint != "" && b.Fingerprint != fingerprint {
		return "The staged ciphertext no longer matches the original sealed Volume Backup."
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return "Could not read the sealed Volume Backup size."
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "Could not read the sealed Volume Backup."
	}
	b.Size, b.Fingerprint, b.Phase = size, fingerprint, domain.VolumeBackupUploading
	// Pin the exact bytes before an upload whose response might be lost.
	if !d.recordVolumeBackup(ctx, *b) {
		return "Could not record the sealed Volume Backup before upload."
	}
	version, err := d.deps.VolumeBackupUpload(ctx, cfg, b.Object.Key, f)
	if err != nil {
		return "S3 did not confirm the upload. Check the destination, credentials, provider limits and connection, then retry."
	}
	b.Object.VersionID = version
	return ""
}

func (d *Deployer) cleanVolumeBackup(ctx context.Context, b domain.VolumeBackup) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	b.Phase = domain.VolumeBackupDone
	node, err := d.deps.AppNodes.Reach(b.NodeID)
	if err == nil {
		err = node.DiscardVolumeCapture(ctx, b.AppID, b.ID)
	}
	if err != nil {
		b.CleanupError = "Could not remove encrypted staging. Check the App Node and retry cleanup."
	} else {
		b.StagedBytes, b.CleanupError = 0, ""
		if b.Status != domain.VolumeBackupProtected {
			b.Status = domain.VolumeBackupDiscarded
		}
	}
	d.recordVolumeBackup(ctx, b)
}

func (d *Deployer) completeVolumeBackup(ctx context.Context, b *domain.VolumeBackup) bool {
	now := d.deps.Now().UTC()
	b.CompletedAt = &now
	return d.recordVolumeBackup(ctx, *b)
}

func (d *Deployer) recordVolumeBackup(ctx context.Context, b domain.VolumeBackup) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := d.deps.VolumeBackups.SaveVolumeBackup(ctx, b); err != nil {
		if d.deps.Log != nil {
			d.deps.Log.Error("record Volume Backup", "app", b.AppID, "backup", b.ID, "phase", b.Phase, "err", err)
		}
		return false
	}
	return true
}
