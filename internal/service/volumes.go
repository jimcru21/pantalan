package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

// AddVolume adds a Volume at path to the App with ID appID and returns
// the App. The next Deployment mounts it.
func (s *AppService) AddVolume(ctx context.Context, appID, path string) (domain.App, error) {
	v := domain.Volume{ID: domain.NewID(), Path: path, CreatedAt: s.now().UTC()}
	if err := s.addVolume(ctx, appID, v, false); err != nil {
		return domain.App{}, fmt.Errorf("add volume: %w", err)
	}
	return s.Get(ctx, appID)
}

func (s *AppService) addVolume(ctx context.Context, appID string, v domain.Volume, alreadyCreated bool) error {
	return s.live.ChangeVolumes(ctx, appID, func(app domain.App) error {
		if existing, ok := domain.FindVolume(app.Volumes, v.ID); ok {
			if existing.Path != v.Path || existing.Removed {
				return domain.ConflictingField("path", "The Setup's Volume was changed or removed. Restore it before resuming.")
			}
			return nil
		}
		if alreadyCreated {
			return domain.ConflictingField("path", "The Setup's Volume was deleted. Abandon this Setup and manage the App directly.")
		}
		if err := domain.CheckVolume(app.Volumes, v); err != nil {
			return err
		}
		return s.apps.AddVolume(ctx, appID, v)
	})
}

// UpdateVolume changes the Volume with ID volumeID of the App with ID
// appID and returns the App: a non-nil path moves it there, its files
// with it, and a non-nil removed removes it or undoes its removal. Like
// every Volume change, it takes effect on the next Deployment.
func (s *AppService) UpdateVolume(ctx context.Context, appID, volumeID string, path *string, removed *bool) (domain.App, error) {
	err := s.live.ChangeVolumes(ctx, appID, func(app domain.App) error {
		v, ok := domain.FindVolume(app.Volumes, volumeID)
		if !ok {
			return fmt.Errorf("volume %s of app %s: %w", volumeID, appID, domain.ErrNotFound)
		}
		if path != nil {
			v.Path = *path
		}
		if removed != nil {
			v.Removed = *removed
		}
		if err := domain.CheckVolume(app.Volumes, v); err != nil {
			return err
		}
		return s.apps.UpdateVolume(ctx, appID, v)
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("update volume: %w", err)
	}
	return s.Get(ctx, appID)
}

// RemoveVolume removes the Volume with ID volumeID of the App with ID
// appID and returns the App: the next Deployment doesn't mount it, and
// its files are deleted once that Deployment is live.
func (s *AppService) RemoveVolume(ctx context.Context, appID, volumeID string) (domain.App, error) {
	removed := true
	return s.UpdateVolume(ctx, appID, volumeID, nil, &removed)
}

// VolumeUsage is a Volume and how many bytes its files take.
type VolumeUsage struct {
	domain.Volume
	StorageUsed int64
}

// ChangeVolumes stores a change to the Volumes of the App with ID appID
// (change, given the App as it is before). AppService calls it to add,
// change or remove a Volume.
func (d *Deployer) ChangeVolumes(ctx context.Context, appID string, change func(before domain.App) error) error {
	d.starting.RLock()
	defer d.starting.RUnlock()
	if err := d.checkAppVolumeOperation(ctx, appID); err != nil {
		return err
	}
	if set, err := d.volumeSet(ctx, appID); err != nil {
		return err
	} else if set.ID != "" {
		return ErrVolumeSetRetained
	}
	d.volumes.Lock()
	defer d.volumes.Unlock()
	before, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return err
	}
	if before.PendingNodeID != "" {
		return errNodeMovePending
	}
	if slices.Contains(before.FencedVolumeNodes, recoveryNodeID(before.NodeID)) {
		return ErrVolumeSourceFenced
	}
	return change(before)
}

// Volumes returns the Volumes of the App with ID appID, each with how
// many bytes its files take.
func (d *Deployer) Volumes(ctx context.Context, appID string) ([]VolumeUsage, error) {
	app, err := d.deps.Apps.GetApp(ctx, appID)
	if err != nil {
		return nil, err
	}
	node := app.NodeID
	dep, err := d.deps.Deployments.LiveDeployment(ctx, appID)
	switch {
	case err == nil:
		node = dep.NodeID
	case !errors.Is(err, domain.ErrNotFound):
		return nil, err
	}
	rt, err := d.runtimeOn(ctx, node)
	if err != nil {
		return nil, err
	}
	out := make([]VolumeUsage, 0, len(app.Volumes))
	// shortcut: one docker system df per Volume, about a second each; read them all in one call if Apps get many Volumes.
	for _, v := range app.Volumes {
		size, err := rt.VolumeSize(ctx, volumeName(appID, v.ID))
		if err != nil {
			return nil, fmt.Errorf("storage used by volume %s: %w", v.ID, err)
		}
		out = append(out, VolumeUsage{Volume: v, StorageUsed: size})
	}
	return out, nil
}

// mounts are the Docker mounts of app's Volumes that aren't removed.
func mounts(app domain.App) []Mount {
	var ms []Mount
	for _, v := range app.Volumes {
		if !v.Removed {
			ms = append(ms, Mount{Volume: volumeName(app.ID, v.ID), Path: v.Path, NoCopy: v.Restored})
		}
	}
	return ms
}

// dropRemovedVolumes deletes the files and records of app's Volumes that
// were removed when its new live container started (so it doesn't mount
// them) and still are: the container before it is retired by now. One
// Docker can't remove yet is left for the next go-live. rt is the
// Runtime of the App Node the container started on.
func (d *Deployer) dropRemovedVolumes(ctx context.Context, rt Runtime, started domain.App) {
	d.volumes.Lock()
	defer d.volumes.Unlock()
	now, err := d.deps.Apps.GetApp(ctx, started.ID)
	if err != nil {
		d.deps.Log.Warn("read app volumes after go-live", "app", started.ID, "err", err)
		return
	}
	for _, v := range now.Volumes {
		if was, ok := domain.FindVolume(started.Volumes, v.ID); !ok || !was.Removed || !v.Removed {
			continue
		}
		if err := rt.RemoveVolume(ctx, volumeName(started.ID, v.ID)); err != nil {
			d.deps.Log.Warn("remove volume", "app", started.ID, "volume", v.ID, "err", err)
			continue
		}
		if err := d.deps.Apps.DeleteVolume(ctx, started.ID, v.ID); err != nil {
			d.deps.Log.Warn("delete removed volume", "app", started.ID, "volume", v.ID, "err", err)
		}
	}
}

// volumeName is the Docker volume holding the files of the Volume with
// ID volumeID of the App with ID appID.
func volumeName(appID, volumeID string) string {
	return "pantalan-" + appID + "-volume-" + volumeID
}
