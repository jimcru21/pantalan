package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

const volumeCaptureDir = "volume-captures"

// StagedVolumeCapturePath is the source Node's ciphertext path. The file is
// complete or absent; transfer must wait for Pantalan's non-pending status.
func StagedVolumeCapturePath(dataDir, id string) (string, error) {
	if !captureIdentifier.MatchString(id) {
		return "", errors.New("invalid Volume capture ID")
	}
	return filepath.Join(dataDir, volumeCaptureDir, id, "capture.age"), nil
}

// VolumeCapturer lives alongside Docker and its Volume directories, on
// Pantalan's Node or on an added App Node's Node agent.
type VolumeCapturer struct {
	runtime *Runtime
	dataDir string
}

func NewVolumeCapturer(r *Runtime, dataDir string) *VolumeCapturer {
	return &VolumeCapturer{runtime: r, dataDir: dataDir}
}

var captureIdentifier = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,127}$`)

type captureJournal struct {
	Request service.VolumeCaptureRequest
	// The original start time rules out an unrelated restart of the same ID.
	StartedAt string
	Phase     string
	Result    service.VolumeCaptureReply
}

const (
	capturePrepared   = "prepared"
	captureStopping   = "stopping"
	captureStopped    = "stopped"
	captureRestarting = "restarting"
	captureFinished   = "finished"
)

func (c *VolumeCapturer) VolumeCapture(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
	final, err := StagedVolumeCapturePath(c.dataDir, req.ID)
	if err != nil || !captureIdentifier.MatchString(req.AppID) || !captureIdentifier.MatchString(req.DeploymentID) || !captureIdentifier.MatchString(req.ContainerID) {
		return captureRefusal(errors.New("invalid Volume capture identity")), nil
	}
	dir := filepath.Dir(final)
	base := filepath.Dir(dir)
	lock, err := lockCaptureApp(ctx, base, req.AppID)
	if err != nil {
		return service.VolumeCaptureReply{}, err
	}
	defer lock.Close()

	switch req.Action {
	case service.VolumeCaptureCheck, service.VolumeCapturePrepare:
		ctr, err := c.preflight(ctx, req, base)
		if err != nil {
			return captureRefusal(err), nil
		}
		if req.Action == service.VolumeCaptureCheck {
			return service.VolumeCaptureReply{StartBefore: req.StartBefore}, nil
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			return captureRefusal(fmt.Errorf("reserve Volume staging: %w", err)), nil
		}
		journal := captureJournal{Request: req, StartedAt: ctr.State.StartedAt, Phase: capturePrepared}
		if err := writeVolumeJournal(dir, journal); err != nil {
			return captureRefusal(fmt.Errorf("reserve Volume capture: %w", err)), nil
		}
		if err := syncCaptureDir(base); err != nil {
			return captureRefusal(fmt.Errorf("sync Volume capture reservation: %w", err)), nil
		}
		return service.VolumeCaptureReply{}, nil
	case service.VolumeCaptureRun, service.VolumeCaptureFinish:
		journal, err := readCaptureJournal(dir)
		if errors.Is(err, os.ErrNotExist) || err == nil && !ownsCapture(journal.Request, req) {
			return service.VolumeCaptureReply{PriorState: service.VolumeCaptureUnverified, Problem: "the App Node could not verify the capture reservation"}, nil
		}
		if err != nil {
			return service.VolumeCaptureReply{}, err
		}
		if req.Action == service.VolumeCaptureRun {
			return captureRefusal(c.capture(ctx, dir, final, req, journal)), nil
		}
		return c.finish(ctx, dir, final, req, journal)
	default:
		return captureRefusal(errors.New("unknown Volume capture action")), nil
	}
}

// Use a file lock: the installed first Node has one helper process per
// request, and a reconnected agent must not race an older capture/stop.
func lockCaptureApp(ctx context.Context, base, app string) (_ *os.File, err error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(base, app+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
			return f, nil
		} else if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, err
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func captureRefusal(err error) (reply service.VolumeCaptureReply) {
	if err != nil {
		reply.Problem = err.Error()
		reply.TimedOut = errors.Is(err, context.DeadlineExceeded)
	}
	return reply
}

func ownsCapture(a, b service.VolumeCaptureRequest) bool {
	return a.ID == b.ID && a.AppID == b.AppID && a.DeploymentID == b.DeploymentID && a.ContainerID == b.ContainerID &&
		a.WasRunning == b.WasRunning && a.Recipient == b.Recipient && slices.Equal(a.Volumes, b.Volumes)
}

func (c *VolumeCapturer) preflight(ctx context.Context, req service.VolumeCaptureRequest, base string) (captureContainer, error) {
	ctr, sources, err := c.captureSources(ctx, req)
	if err != nil {
		return ctr, err
	}
	if err := verifyCaptureState(ctr, req.WasRunning); err != nil {
		return ctr, err
	}
	if err := c.checkVolumeWriters(ctx, req, sources, req.WasRunning); err != nil {
		return ctr, err
	}
	// Verify the staging directory is writable without writing any source data.
	f, err := os.CreateTemp(base, ".preflight-")
	if err != nil {
		return ctr, err
	}
	if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
		return ctr, err
	}
	needed, err := volumebackup.Estimate(ctx, req.Recipient, sources)
	if err != nil {
		return ctr, err
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(base, &disk); err != nil {
		return ctr, err
	}
	if block := uint64(disk.Bsize); disk.Bavail < (needed+block-1)/block {
		return ctr, errors.New("not enough free space to stage the encrypted Volume Backup")
	}
	return ctr, nil
}

func (c *VolumeCapturer) capture(ctx context.Context, dir, final string, req service.VolumeCaptureRequest, journal captureJournal) error {
	if journal.Phase != capturePrepared || req.Timeout <= 0 {
		return errors.New("the Volume capture reservation is not available")
	}
	ctr, sources, err := c.captureSources(ctx, req)
	if err != nil {
		return err
	}
	if ctr.State.StartedAt != journal.StartedAt {
		return errors.New("the original container restarted after Volume capture preflight")
	}
	if err := verifyCaptureState(ctr, req.WasRunning); err != nil {
		return err
	}
	if err := c.checkVolumeWriters(ctx, req, sources, req.WasRunning); err != nil {
		return err
	}
	if !journal.Request.StartBefore.IsZero() && !time.Now().Before(journal.Request.StartBefore) {
		return service.ErrVolumeBackupWindowMissed
	}
	if req.WasRunning {
		if err := ctx.Err(); err != nil {
			return err
		}
		journal.Phase = captureStopping
		if err := writeVolumeJournal(dir, journal); err != nil {
			return err
		}
		if !journal.Request.StartBefore.IsZero() && !time.Now().Before(journal.Request.StartBefore) {
			return service.ErrVolumeBackupWindowMissed
		}
		// Let Docker finish its bounded stop even when the link or requester
		// leaves: a cancelled CLI does not cancel the daemon's stop.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		_, err := execx.Output(c.runtime.command(stopCtx, "stop", "--time", "10", req.ContainerID))
		cancel()
		if err != nil {
			return fmt.Errorf("stop the App for Volume capture: %w", err)
		}
		journal.Phase = captureStopped
		if err := writeVolumeJournal(dir, journal); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	if err := c.verifyStoppedWriters(ctx, req, journal, sources); err != nil {
		return err
	}
	partial := filepath.Join(dir, "capture.partial")
	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(partial)
	if err = volumebackup.Capture(ctx, f, req.Recipient, sources); err == nil {
		err = c.verifyStoppedWriters(ctx, req, journal, sources)
	}
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	if err := os.Rename(partial, final); err != nil {
		return err
	}
	return syncCaptureDir(dir)
}

func (c *VolumeCapturer) verifyStoppedWriters(ctx context.Context, req service.VolumeCaptureRequest, journal captureJournal, sources []volumebackup.Source) error {
	ctr, err := c.originalCaptureContainer(ctx, req)
	if err != nil {
		return err
	}
	if ctr.State.StartedAt != journal.StartedAt || ctr.State.Status != "exited" || ctr.State.Pid != 0 {
		return errors.New("the App's original container is not stopped")
	}
	if req.WasRunning && (ctr.State.ExitCode == 137 || ctr.State.OOMKilled) {
		return errors.New("the App did not shut down gracefully; no Volume Backup was captured")
	}
	return c.checkVolumeWriters(ctx, req, sources, false)
}

func (c *VolumeCapturer) finish(ctx context.Context, dir, final string, req service.VolumeCaptureRequest, journal captureJournal) (service.VolumeCaptureReply, error) {
	if journal.Phase == captureFinished {
		return journal.Result, nil
	}
	if err := os.Remove(filepath.Join(dir, "capture.partial")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return service.VolumeCaptureReply{}, err
	}
	reply := service.VolumeCaptureReply{PriorState: service.VolumeCaptureUnchanged}
	if info, err := os.Stat(final); err == nil {
		reply.Bytes, reply.CapturedAt = info.Size(), info.ModTime().UTC()
	} else if !errors.Is(err, os.ErrNotExist) {
		return reply, err
	}
	if journal.Phase != capturePrepared && req.WasRunning {
		var err error
		reply.PriorState, reply.Stopped, reply.Problem, err = c.resumeCapture(ctx, dir, req, journal)
		if err != nil {
			return reply, err
		}
	}
	journal.Phase, journal.Result = captureFinished, reply
	return reply, writeVolumeJournal(dir, journal)
}

func (c *VolumeCapturer) resumeCapture(ctx context.Context, dir string, req service.VolumeCaptureRequest, journal captureJournal) (service.VolumeCapturePriorState, bool, string, error) {
	if !req.Resume {
		return service.VolumeCaptureUnverified, false, "restart was not authorized for the original Deployment", nil
	}
	ctr, err := c.originalCaptureContainer(ctx, req)
	if err != nil {
		return service.VolumeCaptureUnverified, false, "the original container could not be verified", nil
	}
	if ctr.State.Status == "running" && journal.Phase == captureRestarting && ctr.State.StartedAt != journal.StartedAt {
		return service.VolumeCaptureRestarted, false, "", nil
	}
	if ctr.State.Status != "exited" || ctr.State.Pid != 0 || ctr.State.StartedAt != journal.StartedAt {
		return service.VolumeCaptureUnverified, false, "the original container's stopped state could not be verified", nil
	}
	_, sources, err := c.captureSources(ctx, req)
	if err == nil {
		err = c.checkVolumeWriters(ctx, req, sources, false)
	}
	if err != nil {
		return service.VolumeCaptureRestartFailed, true, fmt.Sprintf("cannot safely restart the App: %v", err), nil
	}
	journal.Phase = captureRestarting
	if err := writeVolumeJournal(dir, journal); err != nil {
		return "", true, "", err
	}
	if err := c.runtime.Resume(ctx, req.ContainerID); err != nil {
		if ctx.Err() != nil {
			return "", true, "", ctx.Err()
		}
		return service.VolumeCaptureRestartFailed, true, fmt.Sprintf("restart the App: %v", err), nil
	}
	ctr, err = c.originalCaptureContainer(ctx, req)
	if err != nil || ctr.State.Status != "running" || ctr.State.Pid == 0 {
		return service.VolumeCaptureRestartFailed, err == nil && ctr.State.Status == "exited", "the original container did not return to running", nil
	}
	return service.VolumeCaptureRestarted, false, "", nil
}

func readCaptureJournal(dir string) (journal captureJournal, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "operation.json"))
	if err == nil {
		err = json.Unmarshal(data, &journal)
	}
	return journal, err
}

func writeVolumeJournal(dir string, journal any) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".operation-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, "operation.json")); err != nil {
		return err
	}
	return syncCaptureDir(dir)
}

func syncCaptureDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

type captureContainer struct {
	ID     string
	Config struct {
		Labels     map[string]string
		StopSignal string
	}
	State struct {
		Status, StartedAt string
		Pid, ExitCode     int
		OOMKilled         bool
	}
	Mounts []struct{ Type, Name, Source, Destination string }
}

func (c *VolumeCapturer) inspectCaptureContainer(ctx context.Context, id string) (ctr captureContainer, err error) {
	const format = `{"ID":{{json .Id}},"Config":{"Labels":{{json (index .Config "Labels")}},"StopSignal":{{json (index .Config "StopSignal")}}},"State":{{json .State}},"Mounts":{{json .Mounts}}}`
	out, err := c.runtime.inspectState(ctx, id, format)
	if err == nil {
		err = json.Unmarshal([]byte(out), &ctr)
	}
	return ctr, err
}

func (c *VolumeCapturer) originalCaptureContainer(ctx context.Context, req service.VolumeCaptureRequest) (captureContainer, error) {
	ctr, err := c.inspectCaptureContainer(ctx, req.ContainerID)
	if err != nil {
		return ctr, fmt.Errorf("inspect the original App container: %w", err)
	}
	if ctr.ID != req.ContainerID || ctr.Config.Labels[domain.AppLabel] != req.AppID || ctr.Config.Labels[domain.DeploymentLabel] != req.DeploymentID {
		return ctr, errors.New("the container is not the App's original Deployment")
	}
	return ctr, nil
}

func verifyCaptureState(ctr captureContainer, running bool) error {
	if running {
		if ctr.State.Status != "running" || ctr.State.Pid == 0 {
			return errors.New("the original App container is not running as expected")
		}
		switch strings.TrimPrefix(strings.ToUpper(ctr.Config.StopSignal), "SIG") {
		case "KILL", "9":
			return errors.New("the App's stop signal would force shutdown")
		}
	} else if ctr.State.Status != "exited" || ctr.State.Pid != 0 {
		return errors.New("the original App container is not stopped as expected")
	}
	return nil
}

func (c *VolumeCapturer) captureSources(ctx context.Context, req service.VolumeCaptureRequest) (captureContainer, []volumebackup.Source, error) {
	ctr, err := c.originalCaptureContainer(ctx, req)
	if err != nil {
		return ctr, nil, err
	}
	prefix := "pantalan-" + req.AppID + "-volume-"
	sources := make([]volumebackup.Source, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		if !captureIdentifier.MatchString(v.ID) || v.Name != prefix+v.ID {
			return ctr, nil, errors.New("invalid App Volume identity")
		}
		mounted := ""
		for _, m := range ctr.Mounts {
			if m.Type == "volume" && m.Name == v.Name && m.Destination == v.Path {
				mounted = m.Source
				break
			}
		}
		if mounted == "" {
			return ctr, nil, errors.New("deploy pending Volume changes before taking a Volume Backup")
		}
		const format = `{"Driver":{{json .Driver}},"Mountpoint":{{json .Mountpoint}},"Options":{{json (index . "Options")}}}`
		out, err := execx.Output(c.runtime.command(ctx, "volume", "inspect", "--format", format, v.Name))
		if err != nil {
			return ctr, nil, fmt.Errorf("the App's source Volume at %s is unavailable: %w", v.Path, err)
		}
		var vol struct {
			Driver, Mountpoint string
			Options            map[string]string
		}
		if err := json.Unmarshal([]byte(out), &vol); err != nil {
			return ctr, nil, err
		}
		if vol.Driver != "local" || len(vol.Options) != 0 || !filepath.IsAbs(vol.Mountpoint) {
			return ctr, nil, fmt.Errorf("the Volume at %s is not local Docker storage", v.Path)
		}
		if mounted != vol.Mountpoint {
			return ctr, nil, fmt.Errorf("the source of the Volume at %s changed", v.Path)
		}
		sources = append(sources, volumebackup.Source{Volume: volumebackup.Volume{ID: v.ID, MountPath: v.Path}, Directory: vol.Mountpoint})
	}
	for _, m := range ctr.Mounts {
		if strings.HasPrefix(m.Name, prefix) && !slices.ContainsFunc(req.Volumes, func(v service.VolumeCaptureMount) bool { return m.Name == v.Name && m.Destination == v.Path }) {
			return ctr, nil, errors.New("deploy pending Volume changes before taking a Volume Backup")
		}
	}
	return ctr, sources, nil
}

func (c *VolumeCapturer) checkVolumeWriters(ctx context.Context, req service.VolumeCaptureRequest, sources []volumebackup.Source, allowOriginal bool) error {
	out, err := execx.Output(c.runtime.command(ctx, "ps", "--no-trunc", "--quiet"))
	if err != nil {
		return fmt.Errorf("check active Volume mounts: %w", err)
	}
	for id := range strings.FieldsSeq(out) {
		if id == req.ContainerID && allowOriginal {
			continue
		}
		ctr, err := c.inspectCaptureContainer(ctx, id)
		if err != nil {
			return fmt.Errorf("verify active Volume mounts: %w", err)
		}
		for _, m := range ctr.Mounts {
			realSource := m.Source
			if m.Type == "bind" && filepath.IsAbs(m.Source) {
				if resolved, err := filepath.EvalSymlinks(m.Source); err == nil {
					realSource = resolved
				}
			}
			for i, source := range sources {
				if m.Name != "" && m.Name == req.Volumes[i].Name || pathContains(realSource, source.Directory) || pathContains(source.Directory, realSource) {
					return fmt.Errorf("a container still mounts the App's Volume at %s", source.MountPath)
				}
			}
		}
	}
	return nil
}

func pathContains(parent, child string) bool {
	if !filepath.IsAbs(parent) || !filepath.IsAbs(child) {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
