package nodeinfo

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"

	"github.com/pantalan/pantalan/internal/service"
)

// VolumeRestoreSpace reads current free space under the local Docker Volume
// root, not the filesystem holding Pantalan's download scratch file.
func (d *Docker) VolumeRestoreSpace(ctx context.Context) (service.VolumeRestoreSpace, error) {
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return service.VolumeRestoreSpace{}, err
	}
	var info struct{ DockerRootDir string }
	if err := d.engine.Get(ctx, version, "/info", nil, &info); err != nil {
		return service.VolumeRestoreSpace{}, err
	}
	return d.VolumeRestoreSpaceAt(info.DockerRootDir)
}

// VolumeRestoreSpaceAt measures the Docker Volume root on this same Node. The
// root is supplied by Docker; it is never an Admin-supplied path.
func (d *Docker) VolumeRestoreSpaceAt(dockerRoot string) (service.VolumeRestoreSpace, error) {
	if !filepath.IsAbs(dockerRoot) {
		return service.VolumeRestoreSpace{}, errors.New("Docker did not report an absolute root directory")
	}
	root := filepath.Join(dockerRoot, "volumes")
	var st syscall.Statfs_t
	if err := d.statfs(root, &st); err != nil {
		return service.VolumeRestoreSpace{}, fmt.Errorf("statfs Docker Volume root: %w", err)
	}
	blockBytes := uint64(st.Frsize)
	if blockBytes == 0 {
		blockBytes = uint64(st.Bsize)
	}
	return service.VolumeRestoreSpace{
		Root: root, Filesystem: st.Fsid.X__val, BlockBytes: blockBytes,
		FreeBytes: st.Bavail * blockBytes, FreeInodes: st.Ffree, InodesKnown: st.Files != 0,
	}, nil
}
