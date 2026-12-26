package volumebackup

import (
	"context"
	"io"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// VerifyForRestore adapts the artifact verifier to the restore preparation port.
func VerifyForRestore(ctx context.Context, in io.ReaderAt, size int64, trust domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
	v, err := Verify(ctx, in, size, trust)
	if err != nil {
		return service.VolumeRestoreArtifact{}, err
	}
	meta := v.Manifest()
	volumes := make([]service.VolumeRestoreVolume, len(meta.Volumes))
	for i, volume := range meta.Volumes {
		volumes[i] = service.VolumeRestoreVolume{ID: volume.ID, Path: volume.MountPath}
	}
	return service.VolumeRestoreArtifact{
		AppID: meta.AppID, Volumes: volumes, CapturedAt: meta.CapturedAt, Revision: meta.Revision, Fingerprint: v.Fingerprint(),
		DataBytes: v.DataBytes(), Entries: v.archiveSize.entries, Inodes: v.archiveSize.inodes, Archive: v,
	}, nil
}
