package volumebackup

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"

	"golang.org/x/sys/unix"
)

// Extract restores the verified backup locally into a new private directory
// in stagingParent. It returns that directory, with one child per Volume ID.
// The caller owns staging on success; this never activates or replaces data.
func (v *Verified) Extract(ctx context.Context, stagingParent string) (string, error) {
	return stage(stagingParent, func(target *extractor) error {
		_, err := v.scan(ctx, nil, target)
		return err
	})
}

// ExtractArchive stages the compressed stream from Verified.WriteArchive on
// an added App Node. It assumes an authenticated transport from Pantalan's
// Node. Do not retain or activate staging unless the sender also succeeded.
func ExtractArchive(ctx context.Context, in io.Reader, volumes []Volume, stagingParent string) (string, error) {
	volumes = slices.Clone(volumes)
	sortVolumes(volumes)
	if err := validateVolumes(volumes); err != nil {
		return "", err
	}
	return stage(stagingParent, func(target *extractor) error {
		_, err := scanArchive(ctx, in, volumes, target)
		return err
	})
}

type extractor struct {
	root *os.Root
	fd   int
}

func stage(parent string, restore func(*extractor) error) (result string, err error) {
	dir, err := os.MkdirTemp(parent, ".volume-backup-")
	if err != nil {
		return "", err
	}
	defer func() {
		if result == "" {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	// A parent's default ACL must neither restrict staging nor leak onto restored files.
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	if err := unix.Removexattr(dir, "system.posix_acl_default"); err != nil && !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	anchor, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer anchor.Close()
	if err := restore(&extractor{root: root, fd: int(anchor.Fd())}); err != nil {
		return "", err
	}
	return dir, nil
}

func (e *extractor) file(name string, body io.Reader, meta metadata) error {
	f, err := e.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, body)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return e.restore(name, meta, false)
}

func (e *extractor) restore(name string, meta metadata, symlink bool) error {
	return meta.restore(e.root, fdPath(e.fd, name), name, symlink)
}
