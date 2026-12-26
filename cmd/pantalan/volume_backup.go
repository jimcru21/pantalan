package main

import (
	"context"
	"io"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

func sealVolumeBackup(ctx context.Context, out io.Writer, ciphertext io.Reader, capture service.VolumeCaptureStatus, keys *service.InstallationBackupKeyService) (string, error) {
	meta := volumebackup.Manifest{AppID: capture.AppID, Revision: capture.Revision, CapturedAt: capture.CapturedAt, Volumes: make([]volumebackup.Volume, len(capture.Volumes))}
	for i, v := range capture.Volumes {
		meta.Volumes[i] = volumebackup.Volume{ID: v.ID, MountPath: v.Path}
	}
	return volumebackup.Seal(ctx, out, ciphertext, meta, capture.Keys, keys.Sign)
}

func verifyVolumeRestore(ctx context.Context, in io.ReaderAt, size int64, trust domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
	v, err := volumebackup.Verify(ctx, in, size, trust)
	if err != nil {
		return service.VolumeRestoreArtifact{}, err
	}
	meta := v.Manifest()
	volumes := make([]service.VolumeRestoreVolume, len(meta.Volumes))
	for i, volume := range meta.Volumes {
		volumes[i] = service.VolumeRestoreVolume{ID: volume.ID, Path: volume.MountPath}
	}
	entries, inodes := v.ArchiveCounts()
	return service.VolumeRestoreArtifact{
		AppID: meta.AppID, Volumes: volumes, CapturedAt: meta.CapturedAt, Revision: meta.Revision, Fingerprint: v.Fingerprint(),
		DataBytes: v.DataBytes(), Entries: entries, Inodes: inodes, Archive: v,
	}, nil
}
