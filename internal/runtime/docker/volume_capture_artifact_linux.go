package docker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errCaptureArtifact = errors.New("the App's completed Volume capture could not be verified")

func (c *VolumeCapturer) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	path, lock, err := c.lockCaptureArtifact(ctx, app, id)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	journal, err := readCaptureJournal(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if journal.Phase != captureFinished || journal.Request.AppID != app || journal.Request.ID != id || journal.Result.Bytes <= 0 {
		return nil, errCaptureArtifact
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != journal.Result.Bytes {
		f.Close()
		return nil, errCaptureArtifact
	}
	return f, nil
}

func (c *VolumeCapturer) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	path, lock, err := c.lockCaptureArtifact(ctx, app, id)
	if err != nil {
		return err
	}
	defer lock.Close()
	dir := filepath.Dir(path)
	journal, err := readCaptureJournal(dir)
	if errors.Is(err, os.ErrNotExist) {
		// Idempotent after a lost reply. An empty directory can remain if
		// cleanup was interrupted after unlinking the journal.
		if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		if err != nil {
			return err
		}
		if journal.Phase != captureFinished || journal.Request.AppID != app || journal.Request.ID != id {
			return errCaptureArtifact
		}
		// Remove and sync the payload before its ownership record, so retry
		// never finds retained ciphertext without a record authorizing removal.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := syncCaptureDir(dir); err != nil {
			return err
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return syncCaptureDir(filepath.Dir(dir))
}

func (c *VolumeCapturer) lockCaptureArtifact(ctx context.Context, app, id string) (string, *os.File, error) {
	path, err := StagedVolumeCapturePath(c.dataDir, id)
	if err != nil || !captureIdentifier.MatchString(app) {
		return "", nil, errCaptureArtifact
	}
	lock, err := lockCaptureApp(ctx, filepath.Dir(filepath.Dir(path)), app)
	return path, lock, err
}
