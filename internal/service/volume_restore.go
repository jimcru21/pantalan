package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pantalan/pantalan/internal/domain"
)

// VolumeRestoreRequest accepts either recorded coordinates or coordinates
// entered by the Admin. ReadCredentials overrides saved credentials for this
// operation only, even when the coordinates match the configured destination.
type VolumeRestoreRequest struct {
	Object          domain.BackupObject
	Trust           domain.InstallationBackupTrust
	ReadCredentials *VolumeRestoreCredentials `json:"-"`
	// FencedSourceNodeID confirms this specific source is isolated from traffic and writes.
	ReplacementNodeID  string `json:"replacement_node_id,omitempty"`
	FencedSourceNodeID string `json:"fenced_source_node_id,omitempty"`
}

type VolumeRestoreCredentials struct {
	AccessKey    string `json:"-"`
	SecretKey    string `json:"-"`
	SessionToken string `json:"-"`
}

type VolumeRestoreTarget struct {
	AppID        string `json:"app_id"`
	AppName      string `json:"app_name"`
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name"`
	DeploymentID string `json:"deployment_id,omitempty"`
	ContainerID  string `json:"container_id,omitempty"`
	Revision     string `json:"revision,omitempty"`
}

type VolumeRestoreVolume struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type VolumeRestorePreview struct {
	Confirmation        string                `json:"confirmation"`
	ArtifactFingerprint string                `json:"artifact_fingerprint"`
	Object              domain.BackupObject   `json:"object"`
	Target              VolumeRestoreTarget   `json:"target"`
	SourceNodeID        string                `json:"source_node_id,omitempty"`
	CapturedAt          time.Time             `json:"captured_at"`
	CapturedRevision    string                `json:"captured_revision,omitempty"`
	RevisionDiffers     bool                  `json:"revision_differs"`
	Volumes             []VolumeRestoreVolume `json:"volumes"`
	DownloadBytes       int64                 `json:"download_bytes"`
	DataBytes           int64                 `json:"data_bytes"`
	// RequiredBytes is an estimate on the target filesystem, excluding data
	// already there. Existing data, if present, is kept separately for rollback.
	RequiredBytes     uint64 `json:"required_bytes"`
	RequiredInodes    uint64 `json:"required_inodes"`
	TargetFreeBytes   uint64 `json:"target_free_bytes"`
	KeepsExistingData bool   `json:"keeps_existing_data"`
	DowntimeRequired  bool   `json:"downtime_required"`
	LeavesAppStopped  bool   `json:"leaves_app_stopped"`
}

// VolumeRestoreArchive exposes verified data, never its Recovery Key. Extract
// only to isolated staging. A remote consumer must discard staging on failure
// of either end of WriteArchive and must not expose the plaintext as a backup.
type VolumeRestoreArchive interface {
	Extract(context.Context, string) (string, error)
	WriteArchive(context.Context, io.Writer) error
}

type VolumeRestorePreparer struct{ deps VolumeRestoreDeps }

func NewVolumeRestorePreparer(deps VolumeRestoreDeps) *VolumeRestorePreparer {
	return &VolumeRestorePreparer{deps: deps}
}

// PreparedVolumeRestore pins a private, verified object until confirmation or
// Close. It must not be copied. The owner must close an abandoned preview.
type PreparedVolumeRestore struct {
	mu       sync.Mutex
	preparer *VolumeRestorePreparer
	preview  VolumeRestorePreview
	observed restoreTargetState
	size     restoreSize
	file     *os.File
	archive  VolumeRestoreArchive
}

func (p *PreparedVolumeRestore) Preview() VolumeRestorePreview {
	view := p.preview
	view.Volumes = slices.Clone(view.Volumes)
	return view
}

func (p *PreparedVolumeRestore) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.close()
}

func (p *PreparedVolumeRestore) close() error {
	if p.file == nil {
		return nil
	}
	err := p.file.Close()
	p.file, p.archive = nil, nil
	return err
}

// WithConfirmedArchive rechecks the exact preview's target and capacity, then
// gives the caller exclusive use of the verified bytes for the callback. The
// archive is consumed once the callback starts, even if it fails. The caller
// must already own the App operation and keep ownership through any mutation.
func (p *PreparedVolumeRestore) WithConfirmedArchive(ctx context.Context, confirmation string, use func(VolumeRestoreArchive) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.file == nil || confirmation != p.preview.Confirmation {
		return domain.ConflictingField("confirmation", "Confirm a current Volume Restore preview first.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var replacement string
	if p.preview.SourceNodeID != "" {
		replacement = p.preview.Target.NodeID
	}
	observed, _, _, err := p.preparer.inspect(ctx, p.preview.Target.AppID, p.preview.Volumes, p.size, replacement, p.preview.SourceNodeID)
	if err != nil {
		return err
	}
	if observed != p.observed {
		return domain.ConflictingField("confirmation", "The restore target changed. Prepare another Volume Restore preview.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	defer p.close()
	return use(p.archive)
}

// Prepare retrieves and verifies the object on Pantalan's Node. It works
// without any Backup history and does not edit or interrupt the App.
func (s *VolumeRestorePreparer) Prepare(ctx context.Context, appID string, req VolumeRestoreRequest) (*PreparedVolumeRestore, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (req.ReplacementNodeID == "") != (req.FencedSourceNodeID == "") {
		return nil, domain.InvalidField("fenced_source_node_id", "Choose a replacement and confirm the assigned App Node cannot serve or write.")
	}
	if strings.TrimSpace(req.Trust.RecoveryKey) == "" {
		return nil, domain.InvalidField("recovery_key", "Supply the Recovery Key from the independent Recovery Kit.")
	}
	if req.Trust.InstallationID == "" || req.Trust.SigningFingerprint == "" {
		return nil, domain.InvalidField("trust", "Supply the installation ID and signing fingerprint from the independent Recovery Kit.")
	}
	object := req.Object
	endpoint, err := domain.BackupEndpoint(object.Endpoint)
	if err != nil {
		return nil, err
	}
	object.Endpoint = endpoint
	if !backupBucketName.MatchString(object.Bucket) || !backupRegionName.MatchString(object.Region) {
		return nil, domain.InvalidField("object", "Supply the exact S3 bucket and signing region.")
	}
	if object.Key == "" || len(object.Key) > 1024 || !utf8.ValidString(object.Key) || strings.ContainsRune(object.Key, 0) {
		return nil, domain.InvalidField("key", "Supply the exact S3 object key.")
	}
	creds, err := s.credentials(ctx, object, req.ReadCredentials)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(s.deps.ScratchDir, ".volume-restore-")
	if err != nil {
		return nil, fmt.Errorf("create private Volume Restore scratch file: %w", err)
	}
	// The open file is the only copy; cleanup also happens on a process crash.
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, fmt.Errorf("unlink private Volume Restore scratch file: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	if err := s.deps.Download(ctx, object, creds, f); err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read private Volume Restore scratch size: %w", err)
	}
	verified, err := s.deps.Verify(ctx, f, info.Size(), req.Trust)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, domain.InvalidField("artifact", err.Error())
	}
	if verified.AppID != appID {
		return nil, domain.ConflictingField("app_id", "This Volume Backup belongs to a different App ID.")
	}
	size := restoreSize{data: uint64(verified.DataBytes), entries: verified.Entries, inodes: verified.Inodes}
	observed, required, free, err := s.inspect(ctx, appID, verified.Volumes, size, req.ReplacementNodeID, req.FencedSourceNodeID)
	if err == nil && req.ReplacementNodeID != "" {
		err = s.checkReplacement(ctx, observed, verified.Volumes, required, size.inodes)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	preview := VolumeRestorePreview{
		Confirmation: domain.NewID(), ArtifactFingerprint: verified.Fingerprint, Object: object, Target: observed.target, SourceNodeID: req.FencedSourceNodeID,
		CapturedAt: verified.CapturedAt, CapturedRevision: verified.Revision,
		RevisionDiffers: observed.target.Revision != "" && verified.Revision != "" && observed.target.Revision != verified.Revision,
		Volumes:         verified.Volumes, DownloadBytes: info.Size(), DataBytes: verified.DataBytes,
		RequiredBytes: required, RequiredInodes: size.inodes, TargetFreeBytes: free,
		KeepsExistingData: req.ReplacementNodeID == "", DowntimeRequired: observed.running, LeavesAppStopped: true,
	}
	keep = true
	return &PreparedVolumeRestore{preparer: s, preview: preview, observed: observed, size: size, file: f, archive: verified.Archive}, nil
}

func (s *VolumeRestorePreparer) credentials(ctx context.Context, object domain.BackupObject, override *VolumeRestoreCredentials) (VolumeRestoreCredentials, error) {
	if override != nil {
		if strings.TrimSpace(override.AccessKey) == "" || strings.TrimSpace(override.SecretKey) == "" {
			return VolumeRestoreCredentials{}, domain.InvalidField("read_credentials", "Supply both S3 read keys.")
		}
		return *override, nil
	}
	saved, err := s.deps.Store.BackupDestination(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return VolumeRestoreCredentials{}, errors.New("couldn't read the Backup destination")
	}
	endpoint, _ := domain.BackupEndpoint(saved.Destination.Endpoint)
	if endpoint != object.Endpoint || saved.Destination.Bucket != object.Bucket || saved.Destination.Region != object.Region || saved.AccessKey == "" || saved.SecretKey == "" {
		return VolumeRestoreCredentials{}, domain.InvalidField("read_credentials", "Supply one-operation S3 read credentials for this destination.")
	}
	return VolumeRestoreCredentials{AccessKey: saved.AccessKey, SecretKey: saved.SecretKey}, nil
}

type restoreTargetState struct {
	target     VolumeRestoreTarget
	runState   domain.AppRunState
	present    bool
	running    bool
	root       string
	filesystem [2]int32
}

type restoreSize struct{ data, entries, inodes uint64 }

func (s *VolumeRestorePreparer) inspect(ctx context.Context, appID string, volumes []VolumeRestoreVolume, size restoreSize, replacement, fenced string) (restoreTargetState, uint64, uint64, error) {
	app, err := s.deps.Store.GetApp(ctx, appID)
	if err != nil {
		return restoreTargetState{}, 0, 0, err
	}
	if app.PendingNodeID != "" {
		return restoreTargetState{}, 0, 0, errNodeMovePending
	}
	if len(app.Volumes) != len(volumes) {
		return restoreTargetState{}, 0, 0, volumeRestoreMismatch()
	}
	for _, v := range volumes {
		actual, ok := domain.FindVolume(app.Volumes, v.ID)
		if !ok || actual.Removed || actual.Path != v.Path {
			return restoreTargetState{}, 0, 0, volumeRestoreMismatch()
		}
	}
	deploys, err := s.deps.Store.CurrentDeployments(ctx, appID)
	if err != nil {
		return restoreTargetState{}, 0, 0, err
	}
	if len(deploys.Active) != 0 {
		return restoreTargetState{}, 0, 0, domain.ConflictingField("app_id", "Wait for the App's active Deployments to finish before restoring its Volumes.")
	}
	target := VolumeRestoreTarget{AppID: app.ID, AppName: app.Name, ProjectID: app.ProjectID, NodeID: app.NodeID}
	if domain.IsFirstNode(target.NodeID) {
		target.NodeID = domain.FirstNodeID
	}
	if replacement != "" {
		if fenced != target.NodeID || replacement == target.NodeID || slices.Contains(app.FencedVolumeNodes, replacement) {
			return restoreTargetState{}, 0, 0, domain.InvalidField("replacement_node_id", "Choose a different, unfenced App Node and confirm the current assignment is fenced.")
		}
		if s.deps.ReplacementNodes == nil {
			return restoreTargetState{}, 0, 0, errors.New("replacement Volume Restore is not configured")
		}
		if _, err := s.deps.ReplacementNodes.nodes.SelectAppNode(ctx, replacement); err != nil {
			return restoreTargetState{}, 0, 0, err
		}
	} else if slices.Contains(app.FencedVolumeNodes, target.NodeID) {
		return restoreTargetState{}, 0, 0, ErrVolumeSourceFenced
	}
	containerID := ""
	if live := deploys.Live; live != nil {
		if live.NodeID != target.NodeID && !(domain.IsFirstNode(live.NodeID) && domain.IsFirstNode(target.NodeID)) {
			return restoreTargetState{}, 0, 0, errNodeMovePending
		}
		target.DeploymentID, target.Revision = live.ID, live.Commit
		if replacement == "" {
			target.ContainerID, containerID = live.ContainerID, live.ContainerID
		}
	}
	if replacement != "" {
		target.NodeID = replacement
	}
	state, err := s.deps.Inspect(ctx, target.NodeID, containerID)
	if err != nil {
		return restoreTargetState{}, 0, 0, err
	}
	if state.ContainerPresent {
		count := 0
		for _, m := range state.Mounts {
			id, ok := strings.CutPrefix(m.Volume, volumeName(appID, ""))
			if !ok {
				continue
			}
			v, found := domain.FindVolume(app.Volumes, id)
			if !found || v.Path != m.Path {
				return restoreTargetState{}, 0, 0, volumeRestoreMismatch()
			}
			count++
		}
		if count != len(volumes) {
			return restoreTargetState{}, 0, 0, volumeRestoreMismatch()
		}
	}
	space := state.Space
	if space.BlockBytes == 0 {
		return restoreTargetState{}, 0, 0, errors.New("could not read Volume staging capacity on the target App Node")
	}
	// Allow one allocation block per entry for rounding and basic metadata.
	// This is an estimate; only isolated staging proves actual space use.
	if size.data > space.FreeBytes || size.entries > (space.FreeBytes-size.data)/space.BlockBytes {
		return restoreTargetState{}, 0, 0, domain.ConflictingField("storage", fmt.Sprintf("Not enough space on the target App Node: the Volume Backup needs %d data bytes plus filesystem overhead; %d bytes are available.", size.data, space.FreeBytes))
	}
	if space.InodesKnown && size.inodes > space.FreeInodes {
		return restoreTargetState{}, 0, 0, domain.ConflictingField("storage", fmt.Sprintf("Not enough free inodes on the target App Node: need %d; %d are available.", size.inodes, space.FreeInodes))
	}
	target.NodeName = state.NodeName
	return restoreTargetState{
		target: target, runState: app.RunState, present: state.ContainerPresent, running: state.Running,
		root: space.Root, filesystem: space.Filesystem,
	}, size.data + size.entries*space.BlockBytes, space.FreeBytes, nil
}

func (s *VolumeRestorePreparer) checkReplacement(ctx context.Context, target restoreTargetState, volumes []VolumeRestoreVolume, bytes, inodes uint64) error {
	node, err := s.deps.ReplacementNodes.Reach(target.target.NodeID)
	if err != nil {
		return err
	}
	reply, err := node.VolumeSet(ctx, VolumeSetRequest{
		Action: VolumeSetCheck, ID: domain.NewID(), AppID: target.target.AppID, Volumes: volumes, CleanTarget: true,
		Root: target.root, Filesystem: target.filesystem, RequiredBytes: bytes, RequiredInodes: inodes,
	}, nil)
	if err == nil && reply.Problem != "" {
		err = domain.ConflictingField("volumes", reply.Problem)
	}
	return err
}

func volumeRestoreMismatch() error {
	return domain.ConflictingField("volumes", "The Volume Backup must match the App's exact Volume IDs and paths, with no pending Volume edits.")
}
