package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

// VolumeSets operates on ordinary Docker local volumes. Docker names and
// mountpoints stay fixed; the controller fences the whole App while the
// Node exchanges its directories and records a single durable selection.
type VolumeSets struct {
	runtime  *Runtime
	exchange func(string, string) error
}

func NewVolumeSets(r *Runtime) *VolumeSets {
	return &VolumeSets{runtime: r, exchange: func(a, b string) error {
		return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	}}
}

func (n *VolumeSets) VolumeSet(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
	if req.Action == service.VolumeSetStage && archive == nil {
		return service.VolumeSetReply{}, errors.New("missing Volume Restore archive")
	}
	var extract func(context.Context, string) (string, error)
	if archive != nil {
		extract = archive.Extract
	}
	return n.volumeSet(ctx, req, extract)
}

// ReceiveVolumeSet runs a command received over an authenticated App Node
// transport. Only the stage command reads the compressed plaintext archive.
func (n *VolumeSets) ReceiveVolumeSet(ctx context.Context, req service.VolumeSetRequest, in io.Reader) (service.VolumeSetReply, error) {
	var extract func(context.Context, string) (string, error)
	if req.Action == service.VolumeSetStage {
		if in == nil {
			return service.VolumeSetReply{}, errors.New("missing Volume Restore stream")
		}
		extract = func(ctx context.Context, parent string) (string, error) {
			volumes := make([]volumebackup.Volume, 0, len(req.Volumes))
			for _, v := range req.Volumes {
				volumes = append(volumes, volumebackup.Volume{ID: v.ID, MountPath: v.Path})
			}
			return volumebackup.ExtractArchive(ctx, in, volumes, parent)
		}
	}
	return n.volumeSet(ctx, req, extract)
}

type volumeSetEntry struct {
	Original, Restored uint64 // directory inodes on the same filesystem
}

type volumeSetJournal struct {
	Volumes              []service.VolumeRestoreVolume
	Entries              []volumeSetEntry
	Sequence             uint64
	Restored, Discarding bool
}

func (n *VolumeSets) volumeSet(ctx context.Context, req service.VolumeSetRequest, extract func(context.Context, string) (string, error)) (service.VolumeSetReply, error) {
	reply, err := n.runVolumeSet(ctx, req, extract)
	if ctx.Err() != nil {
		return reply, ctx.Err()
	}
	if err != nil {
		reply.Problem = err.Error()
	}
	return reply, nil
}

func (n *VolumeSets) runVolumeSet(ctx context.Context, req service.VolumeSetRequest, extract func(context.Context, string) (string, error)) (service.VolumeSetReply, error) {
	var reply service.VolumeSetReply
	if req.Action == service.VolumeSetSpace {
		root, err := n.volumeRoot(ctx)
		if err != nil {
			return reply, err
		}
		reply.Space, err = volumeSetSpace(root)
		return reply, err
	}
	if err := checkVolumeSetRequest(req); err != nil {
		return reply, err
	}
	root, err := n.volumeRoot(ctx)
	if err != nil {
		return reply, err
	}
	base := filepath.Join(root, ".pantalan-volume-sets")
	lock, err := lockCaptureApp(ctx, base, req.AppID)
	if err != nil {
		return reply, err
	}
	defer lock.Close()
	dir := filepath.Join(base, req.AppID, req.ID)
	dataDir := filepath.Join(dir, "data")
	if err := checkVolumeSetSpace(root, req); err != nil {
		return reply, err
	}
	capture := &VolumeCapturer{runtime: n.runtime}
	reqMounts := service.VolumeCaptureRequest{AppID: req.AppID, DeploymentID: req.DeploymentID, ContainerID: req.ContainerID}
	if req.Action == service.VolumeSetCheck || req.Action == service.VolumeSetStop {
		if err := n.checkSetContainer(ctx, capture, req); err != nil {
			return reply, err
		}
	}
	switch req.Action {
	case service.VolumeSetCheck, service.VolumeSetStop, service.VolumeSetReserve, service.VolumeSetStage, service.VolumeSetSwitch, service.VolumeSetReconcile:
		if req.Action == service.VolumeSetStop && req.ContainerID != "" {
			if err := n.stopSetContainer(ctx, capture, req); err != nil {
				return reply, err
			}
		}
		create := req.Action == service.VolumeSetReserve
		tolerateMissing := req.Action == service.VolumeSetCheck || req.Action == service.VolumeSetStop
		paths, err := n.setVolumePaths(ctx, root, req, create, tolerateMissing)
		if err != nil {
			return reply, err
		}
		if req.CleanTarget && req.Action != service.VolumeSetReconcile {
			if err := n.checkCleanTarget(ctx, req, paths, tolerateMissing); err != nil {
				return reply, err
			}
		}
		sources := make([]volumebackup.Source, 0, len(paths)+1)
		for i, p := range paths {
			v := req.Volumes[i]
			reqMounts.Volumes = append(reqMounts.Volumes, service.VolumeCaptureMount{ID: v.ID, Path: v.Path, Name: setVolumeName(req.AppID, v.ID)})
			sources = append(sources, volumebackup.Source{Volume: volumebackup.Volume{ID: v.ID, MountPath: v.Path}, Directory: p})
		}
		reqMounts.Volumes = append(reqMounts.Volumes, service.VolumeCaptureMount{})
		sources = append(sources, volumebackup.Source{Volume: volumebackup.Volume{MountPath: "retained storage"}, Directory: base})
		if err := capture.checkVolumeWriters(ctx, reqMounts, sources, req.Action == service.VolumeSetCheck); err != nil {
			return reply, err
		}
		switch req.Action {
		case service.VolumeSetReserve:
			if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
				return reply, err
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				return reply, err
			}
			return reply, errors.Join(syncCaptureDir(filepath.Dir(dir)), syncCaptureDir(base), syncCaptureDir(root))
		case service.VolumeSetStage:
			return reply, stageVolumeSet(ctx, dir, paths, req, extract)
		case service.VolumeSetSwitch, service.VolumeSetReconcile:
			return n.selectVolumeSet(ctx, dir, paths, req)
		default:
			return reply, nil
		}
	case service.VolumeSetMeasure:
		journal, err := loadVolumeSet(dir, req)
		if err != nil {
			return reply, err
		}
		if journal.Discarding || journal.Sequence != req.Sequence || journal.Restored != req.Restored {
			return reply, service.ErrVolumeSetReconcile
		}
		reply.Restored = journal.Restored
		reply.RetainedBytes, err = measureVolumeSet(dataDir)
		return reply, err
	case service.VolumeSetDiscard:
		journal, err := loadVolumeSet(dir, req)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return reply, err
		}
		if err == nil && !journal.Discarding {
			if journal.Sequence != req.Sequence || journal.Restored != req.Restored {
				return reply, service.ErrVolumeSetReconcile
			}
			paths, err := n.setVolumePaths(ctx, root, req, false, false)
			if err != nil {
				return reply, err
			}
			for i, p := range paths {
				current, err := journal.position(p, filepath.Join(dataDir, req.Volumes[i].ID), i)
				if err != nil || current != journal.Restored {
					return reply, errors.Join(err, service.ErrVolumeSetReconcile)
				}
			}
			journal.Discarding = true
			if err := writeVolumeJournal(dir, journal); err != nil {
				return reply, err
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			return reply, err
		}
		if err := syncCaptureDir(filepath.Dir(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return reply, err
		}
		return reply, nil
	default:
		return reply, errors.New("unknown Volume Restore action")
	}
}

func (n *VolumeSets) checkCleanTarget(ctx context.Context, req service.VolumeSetRequest, paths []string, tolerateMissing bool) error {
	for _, filter := range []string{"label=" + domain.AppLabel + "=" + req.AppID, "name=^/pantalan-" + req.AppID + "-"} {
		out, err := execx.Output(n.runtime.command(ctx, "ps", "-aq", "--filter", filter))
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "" {
			return errors.New("the replacement already has an App container; reconcile it before restoring")
		}
	}
	for i, path := range paths {
		if _, err := directoryInode(path); err != nil {
			if tolerateMissing && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = f.Readdirnames(1)
		f.Close()
		if err == nil {
			return fmt.Errorf("the replacement Volume at %s is not empty", req.Volumes[i].Path)
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
	}
	return nil
}

func checkVolumeSetRequest(req service.VolumeSetRequest) error {
	if !captureIdentifier.MatchString(req.ID) || !captureIdentifier.MatchString(req.AppID) || len(req.Volumes) == 0 ||
		req.ContainerID != "" && (!captureIdentifier.MatchString(req.ContainerID) || !captureIdentifier.MatchString(req.DeploymentID)) {
		return errors.New("invalid Volume Restore identity")
	}
	ids := make(map[string]bool, len(req.Volumes))
	for _, v := range req.Volumes {
		if !captureIdentifier.MatchString(v.ID) || !filepath.IsAbs(v.Path) || ids[v.ID] {
			return errors.New("invalid Volume Restore Volume identity")
		}
		ids[v.ID] = true
	}
	return nil
}

func (n *VolumeSets) volumeRoot(ctx context.Context) (string, error) {
	out, err := execx.Output(n.runtime.command(ctx, "info", "--format", "{{.DockerRootDir}}"))
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(out)
	if !filepath.IsAbs(root) {
		return "", errors.New("Docker did not report an absolute Volume root")
	}
	return filepath.Join(root, "volumes"), nil
}

func volumeSetSpace(root string) (*service.VolumeRestoreSpace, error) {
	var disk unix.Statfs_t
	if err := unix.Statfs(root, &disk); err != nil {
		return nil, err
	}
	block := uint64(disk.Frsize)
	if block == 0 {
		block = uint64(disk.Bsize)
	}
	return &service.VolumeRestoreSpace{
		Root: root, Filesystem: disk.Fsid.Val, BlockBytes: block,
		FreeBytes: disk.Bavail * block, InodesKnown: disk.Files != 0, FreeInodes: disk.Ffree,
	}, nil
}

func checkVolumeSetSpace(root string, req service.VolumeSetRequest) error {
	space, err := volumeSetSpace(root)
	if err != nil {
		return err
	}
	if req.Root != "" && (req.Root != root || req.Filesystem != space.Filesystem) {
		return errors.New("the Volume Restore filesystem changed")
	}
	if (req.Action == service.VolumeSetCheck || req.Action == service.VolumeSetReserve || req.Action == service.VolumeSetStage) &&
		(req.RequiredBytes > space.FreeBytes || space.InodesKnown && req.RequiredInodes > space.FreeInodes) {
		return errors.New("not enough free space or inodes to stage the Volume Restore")
	}
	return nil
}

func setVolumeName(app, volume string) string { return "pantalan-" + app + "-volume-" + volume }

func (n *VolumeSets) setVolumePaths(ctx context.Context, root string, req service.VolumeSetRequest, create, tolerateMissing bool) ([]string, error) {
	paths := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		name := setVolumeName(req.AppID, v.ID)
		p := filepath.Join(root, name, "_data")
		if create {
			if _, err := execx.Output(n.runtime.command(ctx, "volume", "create", name)); err != nil {
				return nil, err
			}
		}
		const format = `{"Driver":{{json .Driver}},"Mountpoint":{{json .Mountpoint}},"Options":{{json (index . "Options")}}}`
		out, err := execx.Output(n.runtime.command(ctx, "volume", "inspect", "--format", format, name))
		if err != nil {
			if tolerateMissing && strings.Contains(err.Error(), "no such volume") {
				paths = append(paths, p)
				continue
			}
			return nil, err
		}
		var vol struct {
			Driver, Mountpoint string
			Options            map[string]string
		}
		if err := json.Unmarshal([]byte(out), &vol); err != nil {
			return nil, err
		}
		if vol.Driver != "local" || len(vol.Options) != 0 || vol.Mountpoint != p {
			return nil, fmt.Errorf("the Volume at %s is not standard local Docker storage", v.Path)
		}
		paths = append(paths, p)
	}
	return paths, nil
}

func (n *VolumeSets) checkSetContainer(ctx context.Context, c *VolumeCapturer, req service.VolumeSetRequest) error {
	if req.ContainerID == "" {
		return nil
	}
	ctr, err := c.inspectCaptureContainer(ctx, req.ContainerID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if ctr.ID != req.ContainerID || ctr.Config.Labels[domain.AppLabel] != req.AppID || ctr.Config.Labels[domain.DeploymentLabel] != req.DeploymentID {
		return errors.New("the live container is not the expected App Deployment")
	}
	count := 0
	for _, m := range ctr.Mounts {
		if m.Type != "volume" || !strings.HasPrefix(m.Name, setVolumeName(req.AppID, "")) {
			continue
		}
		if !slices.ContainsFunc(req.Volumes, func(v service.VolumeRestoreVolume) bool {
			return m.Name == setVolumeName(req.AppID, v.ID) && m.Destination == v.Path
		}) {
			return errors.New("deploy pending Volume changes before restoring Volumes")
		}
		count++
	}
	if count != len(req.Volumes) {
		return errors.New("the App's live Deployment does not mount the expected Volume set")
	}
	return nil
}

func (n *VolumeSets) stopSetContainer(ctx context.Context, c *VolumeCapturer, req service.VolumeSetRequest) error {
	// Disable daemon startup before stopping, even for an already exited
	// container. An explicitly requested start restores the normal policy.
	if _, err := execx.Output(n.runtime.command(ctx, "update", "--restart=no", req.ContainerID)); err != nil {
		if _, inspectErr := c.inspectCaptureContainer(ctx, req.ContainerID); errors.Is(inspectErr, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	return n.runtime.Stop(ctx, req.ContainerID)
}

func stageVolumeSet(ctx context.Context, dir string, paths []string, req service.VolumeSetRequest, extract func(context.Context, string) (string, error)) error {
	if _, err := os.Stat(filepath.Join(dir, "operation.json")); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(err, errors.New("the Volume Restore has already been staged"))
	}
	data, err := extract(ctx, dir)
	if err != nil {
		return err
	}
	defer os.RemoveAll(data)
	journal := volumeSetJournal{Volumes: req.Volumes, Entries: make([]volumeSetEntry, len(paths))}
	for i, p := range paths {
		original, err := directoryInode(p)
		if err != nil {
			return err
		}
		restored, err := directoryInode(filepath.Join(data, req.Volumes[i].ID))
		if err != nil {
			return err
		}
		if original.Dev != restored.Dev {
			return errors.New("all Volume Restore directories must be on the same filesystem")
		}
		journal.Entries[i] = volumeSetEntry{Original: original.Ino, Restored: restored.Ino}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(data, filepath.Join(dir, "data")); err != nil {
		return err
	}
	// Make all restored file contents and metadata durable before any switch.
	if err := syncSetData(dir); err != nil {
		return err
	}
	return writeVolumeJournal(dir, journal)
}

func syncSetData(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(unix.Syncfs(int(f.Fd())), f.Close())
}

func directoryInode(path string) (st unix.Stat_t, err error) {
	err = unix.Lstat(path, &st)
	if err == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR {
		err = fmt.Errorf("not a Volume directory: %s", path)
	}
	return
}

func loadVolumeSet(dir string, req service.VolumeSetRequest) (j volumeSetJournal, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "operation.json"))
	if err != nil {
		return j, err
	}
	if err := json.Unmarshal(data, &j); err != nil {
		return j, err
	}
	if !slices.Equal(j.Volumes, req.Volumes) || len(j.Entries) != len(req.Volumes) {
		return j, errors.New("the stored Volume set does not match the request")
	}
	return j, nil
}

func (j volumeSetJournal) position(live, retained string, i int) (bool, error) {
	a, err := directoryInode(live)
	if err != nil {
		return false, err
	}
	b, err := directoryInode(retained)
	if err != nil {
		return false, err
	}
	if a.Dev == b.Dev {
		e := j.Entries[i]
		if a.Ino == e.Original && b.Ino == e.Restored {
			return false, nil
		}
		if a.Ino == e.Restored && b.Ino == e.Original {
			return true, nil
		}
	}
	return false, errors.New("could not identify both Volume sets; leave the App stopped")
}

func (n *VolumeSets) selectVolumeSet(ctx context.Context, dir string, paths []string, req service.VolumeSetRequest) (service.VolumeSetReply, error) {
	var reply service.VolumeSetReply
	journal, err := loadVolumeSet(dir, req)
	if err != nil {
		return reply, err
	}
	if journal.Discarding {
		return reply, service.ErrVolumeSetReconcile
	}
	desired := journal.Restored
	if req.Action == service.VolumeSetSwitch {
		if req.Sequence != journal.Sequence+1 || req.Restored == journal.Restored {
			return reply, service.ErrVolumeSetReconcile
		}
		if journal.Sequence != 0 {
			// A rollback can displace an App's new writes since the last switch.
			if err := syncSetData(dir); err != nil {
				return reply, err
			}
		}
		desired = req.Restored
	} else if req.Sequence != journal.Sequence && req.Sequence != journal.Sequence+1 {
		return reply, service.ErrVolumeSetReconcile
	}
	// Persist the sequence before exchange. A canceled or stale switch can
	// never run later after reconciliation has consumed its sequence.
	if journal.Sequence != req.Sequence {
		journal.Sequence = req.Sequence
		if err := writeVolumeJournal(dir, journal); err != nil {
			return reply, err
		}
	}
	retained := filepath.Join(dir, "data")
	for i, live := range paths {
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		other := filepath.Join(retained, req.Volumes[i].ID)
		selected, err := journal.position(live, other, i)
		if err != nil {
			return reply, err
		}
		if selected != desired {
			if err := n.exchange(live, other); err != nil {
				return reply, fmt.Errorf("switch Volume %s: %w", req.Volumes[i].Path, err)
			}
		}
		// Reconciliation syncs both parents even if this process didn't rename
		// them: the previous process may have died before syncing them.
		if err := syncCaptureDir(filepath.Dir(live)); err != nil {
			return reply, err
		}
	}
	if err := errors.Join(ctx.Err(), syncCaptureDir(retained)); err != nil {
		return reply, err
	}
	journal.Restored = desired
	if err := writeVolumeJournal(dir, journal); err != nil {
		return reply, err
	}
	reply.Restored = desired
	reply.RetainedBytes, err = measureVolumeSet(retained)
	return reply, err
}

func measureVolumeSet(dir string) (bytes int64, err error) {
	links := map[uint64]bool{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			return err
		}
		if !d.IsDir() && st.Nlink > 1 {
			if links[st.Ino] {
				return nil
			}
			links[st.Ino] = true
		}
		bytes += st.Blocks * 512
		return nil
	})
	return
}
