package service_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

var restoreCaptureTime = time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)

func verifyVolumeRestoreFixture(ctx context.Context, in io.ReaderAt, size int64, trust domain.InstallationBackupTrust) (service.VolumeRestoreArtifact, error) {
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
		AppID: meta.AppID, Volumes: volumes, CapturedAt: meta.CapturedAt, Revision: meta.Revision,
		Fingerprint: v.Fingerprint(), DataBytes: v.DataBytes(), Entries: entries, Inodes: inodes, Archive: v,
	}, nil
}

func TestPrepareVolumeRestoreFromExactObject(t *testing.T) {
	f := newRestoreFixture(t)
	prepared, err := f.prepare()
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	preview := prepared.Preview()
	if preview.Target.AppID != "app-1" || preview.Target.NodeID != "node-1" || preview.DowntimeRequired || !preview.RevisionDiffers ||
		preview.DataBytes != 5 || preview.RequiredBytes != 12293 || preview.RequiredInodes != 3 || !preview.CapturedAt.Equal(restoreCaptureTime) ||
		len(preview.Volumes) != 1 || preview.Volumes[0].ID != "volume-1" || preview.Volumes[0].Path != "/data" || !preview.KeepsExistingData || !preview.LeavesAppStopped {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if f.requested != f.request.Object {
		t.Fatalf("retrieved %+v, want exact coordinates %+v", f.requested, f.request.Object)
	}
	if f.credential.AccessKey != "saved-access" || f.credential.SecretKey != "saved-secret" {
		t.Fatal("matching destination did not use its saved credentials")
	}
	// Changing the object at the same coordinates must not change the bytes
	// available to the later operation after the Admin sees the preview.
	f.artifact = []byte("replacement object")
	if err := prepared.WithConfirmedArchive(t.Context(), preview.Confirmation, func(archive service.VolumeRestoreArchive) error {
		dir, err := archive.Extract(t.Context(), t.TempDir())
		if err != nil {
			return err
		}
		got, err := os.ReadFile(filepath.Join(dir, "volume-1", "message"))
		if err != nil || string(got) != "hello" {
			t.Fatalf("staged message = %q, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := prepared.WithConfirmedArchive(t.Context(), preview.Confirmation, func(service.VolumeRestoreArchive) error {
		t.Fatal("replayed a consumed confirmation")
		return nil
	}); err == nil {
		t.Fatal("accepted a consumed confirmation")
	}
}

func TestPrepareVolumeRestoreRejectsUnsafeInput(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*restoreFixture)
	}{
		{"missing Recovery Key", "Recovery Key", func(f *restoreFixture) { f.request.Trust.RecoveryKey = "" }},
		{"wrong Recovery Key", "wrong Recovery Key", func(f *restoreFixture) {
			key, err := age.GenerateX25519Identity()
			if err != nil {
				f.t.Fatal(err)
			}
			f.request.Trust.RecoveryKey = key.String()
		}},
		{"untrusted signer", "trusted signing fingerprint", func(f *restoreFixture) { f.request.Trust.SigningFingerprint = "untrusted" }},
		{"wrong installation", "installation identity", func(f *restoreFixture) { f.request.Trust.InstallationID = "another-installation" }},
		{"invalid header", "not a Volume Backup", func(f *restoreFixture) { f.artifact[0] ^= 1 }},
		{"truncated", "signature", func(f *restoreFixture) { f.artifact = f.artifact[:len(f.artifact)-20] }},
		{"changed ciphertext", "Volume Backup archive", func(f *restoreFixture) { f.artifact[len(f.artifact)-160] ^= 1 }},
		{"same name clone", "different App ID", func(f *restoreFixture) { f.app.ID = "clone" }},
		{"incompatible path", "exact Volume IDs and paths", func(f *restoreFixture) { f.app.Volumes[0].Path = "/different" }},
		{"incompatible Volume ID", "exact Volume IDs and paths", func(f *restoreFixture) { f.app.Volumes[0].ID = "different-volume" }},
		{"pending removal", "pending Volume edits", func(f *restoreFixture) { f.app.Volumes[0].Removed = true }},
		{"pending path change", "pending Volume edits", func(f *restoreFixture) {
			f.target.ContainerPresent = true
			f.target.Mounts = []service.Mount{{Volume: "pantalan-app-1-volume-volume-1", Path: "/old"}}
		}},
		{"pending addition", "pending Volume edits", func(f *restoreFixture) { f.target.ContainerPresent = true }},
		{"short on space", "Not enough space", func(f *restoreFixture) { f.target.Space.FreeBytes = 4 }},
		{"file allocation overhead", "Not enough space", func(f *restoreFixture) { f.target.Space.FreeBytes = 4096 }},
		{"short on inodes", "Not enough free inodes", func(f *restoreFixture) { f.target.Space.FreeInodes = 2 }},
		{"active Deployment", "active Deployments", func(f *restoreFixture) { f.deploys.Active = []domain.Deployment{{ID: "queued"}} }},
		{"changed endpoint", "one-operation S3 read credentials", func(f *restoreFixture) { f.request.Object.Endpoint = "https://other.example.test" }},
		{"changed bucket", "one-operation S3 read credentials", func(f *restoreFixture) { f.request.Object.Bucket = "other" }},
		{"changed region", "one-operation S3 read credentials", func(f *restoreFixture) { f.request.Object.Region = "other" }},
		{"partial read credentials", "both S3 read keys", func(f *restoreFixture) {
			f.request.ReadCredentials = &service.VolumeRestoreCredentials{AccessKey: "read-access"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRestoreFixture(t)
			tc.change(f)
			p, err := f.prepare()
			if p != nil {
				p.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want rejection %q, got %v", tc.reason, err)
			}
			for _, secret := range []string{f.request.Trust.RecoveryKey, f.saved.AccessKey, f.saved.SecretKey} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Fatal("restore error disclosed a secret")
				}
			}
			if (strings.Contains(tc.reason, "credentials") || strings.Contains(tc.reason, "read keys") || tc.name == "missing Recovery Key") && f.requested.Key != "" {
				t.Fatal("unsafe request reached S3")
			}
			if entries, err := os.ReadDir(f.scratch); err != nil || len(entries) != 0 {
				t.Fatalf("restore left a scratch file: %v, %v", entries, err)
			}
		})
	}
}

func TestPrepareVolumeRestoreCredentialsAndDowntime(t *testing.T) {
	for _, changeDestination := range []bool{false, true} {
		f := newRestoreFixture(t)
		if changeDestination {
			f.request.Object.Endpoint = "https://replacement.example.test"
		}
		f.request.ReadCredentials = &service.VolumeRestoreCredentials{AccessKey: "read-access", SecretKey: "read-secret", SessionToken: "read-session"}
		f.target.ContainerPresent, f.target.Running = true, true
		f.target.Mounts = []service.Mount{{Volume: "pantalan-app-1-volume-volume-1", Path: "/data"}}
		prepared, err := f.prepare()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { prepared.Close() })
		if f.credential != *f.request.ReadCredentials || !prepared.Preview().DowntimeRequired {
			t.Fatal("preview did not use operation-only credentials or disclose downtime")
		}
		for _, public := range []any{prepared.Preview(), f.request} {
			encoded, err := json.Marshal(public)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"read-access", "read-secret", "read-session", "saved-secret", f.request.Trust.RecoveryKey} {
				if bytes.Contains(encoded, []byte(secret)) {
					t.Fatal("restore data disclosed a secret in JSON")
				}
			}
		}
	}
}

func TestPreparedVolumeRestoreCancellationDoesNotExposeArchive(t *testing.T) {
	f := newRestoreFixture(t)
	p, err := f.prepare()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.WithConfirmedArchive(ctx, p.Preview().Confirmation, func(service.VolumeRestoreArchive) error {
		t.Fatal("canceled restore exposed the archive")
		return nil
	}); err != context.Canceled {
		t.Fatalf("canceled confirmation returned %v", err)
	}
}

func TestPreparedVolumeRestoreRejectsStaleConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*restoreFixture, *string)
	}{
		{"changed placement", func(f *restoreFixture, _ *string) { f.app.NodeID, f.deploys.Live.NodeID = "node-2", "node-2" }},
		{"changed App", func(f *restoreFixture, _ *string) { f.app.ProjectID = "new-project" }},
		{"changed Deployment", func(f *restoreFixture, _ *string) { f.deploys.Live.ID = "new-deployment" }},
		{"changed mounts", func(f *restoreFixture, _ *string) { f.app.Volumes[0].Path = "/new" }},
		{"capacity changed", func(f *restoreFixture, _ *string) { f.target.Space.FreeBytes = 0 }},
		{"target filesystem changed", func(f *restoreFixture, _ *string) { f.target.Space.Filesystem = [2]int32{2, 0} }},
		{"container recreated", func(f *restoreFixture, _ *string) {
			f.target.ContainerPresent = true
			f.target.Mounts = []service.Mount{{Volume: "pantalan-app-1-volume-volume-1", Path: "/data"}}
		}},
		{"confirmation from another preview", func(f *restoreFixture, token *string) {
			other, err := f.prepare()
			if err != nil {
				f.t.Fatal(err)
			}
			defer other.Close()
			*token = other.Preview().Confirmation
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRestoreFixture(t)
			prepared, err := f.prepare()
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.Close()
			token := prepared.Preview().Confirmation
			tc.edit(f, &token)
			if err := prepared.WithConfirmedArchive(t.Context(), token, func(service.VolumeRestoreArchive) error {
				t.Fatal("stale confirmation exposed the restore archive")
				return nil
			}); err == nil {
				t.Fatal("accepted a stale confirmation")
			}
		})
	}
}

func TestPrepareVolumeRestoreReadsAssignedAppNode(t *testing.T) {
	for _, added := range []bool{false, true} {
		nodeID := domain.FirstNodeID
		if added {
			nodeID = "node-1"
		}
		t.Run(nodeID, func(t *testing.T) {
			f := newRestoreFixture(t)
			f.app.NodeID, f.deploys.Live.NodeID = nodeID, nodeID
			f.deploys.Live.ContainerID = "existing-container"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			store := &pollingUsageStore{nodes: []domain.Node{{ID: nodeID, Name: "assigned", Role: domain.NodeRoleApp}}}
			nodes := service.NewNodeService(store, service.NodeAgentVersion{}, nil, nil)
			link := &restoreNodeLink{done: ctx.Done()}
			link.free.Store(1 << 20)
			container := func(_ context.Context, id string) (service.VolumeRestoreContainer, error) {
				if id != "existing-container" {
					t.Fatalf("inspected the wrong Deployment container: %q", id)
				}
				return service.VolumeRestoreContainer{
					ContainerPresent: true, Running: true,
					Mounts: []service.Mount{{Volume: "pantalan-app-1-volume-volume-1", Path: "/data"}},
				}, nil
			}
			appNodes := service.NewAppNodes(service.AppNodeDeps{
				Nodes: nodes,
				Docker: service.NodeDocker{RestoreContainer: container, RestoreSpace: func(context.Context) (service.VolumeRestoreSpace, error) {
					if added {
						t.Fatal("looked up added App Node space locally")
					}
					return service.VolumeRestoreSpace{FreeBytes: 2 << 20, BlockBytes: 4096}, nil
				}},
				AddedDocker: func(id string) (service.NodeDocker, error) {
					if id != nodeID {
						t.Fatalf("looked up Docker on the wrong Node: %q", id)
					}
					return service.NodeDocker{RestoreContainer: container, RestoreSpace: func(ctx context.Context) (service.VolumeRestoreSpace, error) {
						return nodes.ReadVolumeRestoreSpace(ctx, id)
					}}, nil
				},
			})
			if added {
				if err := nodes.Connect(ctx, nodeID, "", "added", "", link); err != nil {
					t.Fatal(err)
				}
			}
			f.preparer = service.NewVolumeRestorePreparer(service.VolumeRestoreDeps{Store: f, Download: f.download, Verify: verifyVolumeRestoreFixture, Inspect: appNodes.InspectVolumeRestore, ScratchDir: f.scratch})
			p, err := f.prepare()
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			free := uint64(2 << 20)
			if added {
				free = 1 << 20
			}
			if preview := p.Preview(); preview.Target.NodeID != nodeID || preview.TargetFreeBytes != free || !preview.DowntimeRequired {
				t.Fatalf("preview did not use assigned App Node: %+v", preview)
			}
			if added {
				link.free.Store(0)
				if err := p.WithConfirmedArchive(ctx, p.Preview().Confirmation, func(service.VolumeRestoreArchive) error {
					t.Fatal("confirmed despite changed space on the added App Node")
					return nil
				}); err == nil || !strings.Contains(err.Error(), "Not enough space") {
					t.Fatalf("expected current added App Node space to be checked, got %v", err)
				}
			}
		})
	}
}

type restoreNodeLink struct {
	service.NodeLink
	done <-chan struct{}
	free atomic.Uint64
}

func (l *restoreNodeLink) Done() <-chan struct{} { return l.done }

func (l *restoreNodeLink) Read(context.Context) (service.NodeAgentReading, error) {
	return service.NodeAgentReading{RestoreSpace: &service.VolumeRestoreSpace{FreeBytes: l.free.Load(), BlockBytes: 4096}}, nil
}

type restoreFixture struct {
	t          *testing.T
	preparer   *service.VolumeRestorePreparer
	app        domain.App
	deploys    domain.AppDeployments
	target     service.VolumeRestoreNodeState
	saved      domain.BackupDestinationConfig
	request    service.VolumeRestoreRequest
	artifact   []byte
	requested  domain.BackupObject
	credential service.VolumeRestoreCredentials
	scratch    string
}

func newRestoreFixture(t *testing.T) *restoreFixture {
	object := domain.BackupObject{Endpoint: "https://s3.example.test", Bucket: "backups", Region: "region-1", Key: "volumes/app-1/newer-than-history", VersionID: "version-1"}
	artifact, trust := restoreArtifact(t, "app-1", "/data")
	f := &restoreFixture{
		t: t, scratch: t.TempDir(), artifact: artifact,
		app:     domain.App{ID: "app-1", NodeID: "node-1", Name: "example", Volumes: []domain.Volume{{ID: "volume-1", Path: "/data"}}},
		deploys: domain.AppDeployments{Live: &domain.Deployment{ID: "deployment-1", NodeID: "node-1", ContainerID: "missing-container", Commit: "current"}},
		target:  service.VolumeRestoreNodeState{NodeName: "replacement", Space: service.VolumeRestoreSpace{FreeBytes: 1 << 20, BlockBytes: 4096, InodesKnown: true, FreeInodes: 100, Filesystem: [2]int32{1, 0}}},
		saved:   domain.BackupDestinationConfig{Destination: domain.BackupDestination{Endpoint: object.Endpoint + "/", Region: object.Region, Bucket: object.Bucket}, AccessKey: "saved-access", SecretKey: "saved-secret"},
		request: service.VolumeRestoreRequest{Object: object, Trust: trust},
	}
	f.preparer = service.NewVolumeRestorePreparer(service.VolumeRestoreDeps{Store: f, Download: f.download, Inspect: f.inspect, Verify: verifyVolumeRestoreFixture, ScratchDir: f.scratch})
	return f
}

func (f *restoreFixture) prepare() (*service.PreparedVolumeRestore, error) {
	return f.preparer.Prepare(f.t.Context(), f.app.ID, f.request)
}

func (f *restoreFixture) GetApp(_ context.Context, id string) (domain.App, error) {
	if f.app.ID != id {
		return domain.App{}, domain.ErrNotFound
	}
	return f.app, nil
}

func (f *restoreFixture) CurrentDeployments(context.Context, string) (domain.AppDeployments, error) {
	return f.deploys, nil
}

func (f *restoreFixture) BackupDestination(context.Context) (domain.BackupDestinationConfig, error) {
	return f.saved, nil
}

func (f *restoreFixture) download(_ context.Context, object domain.BackupObject, cfg service.VolumeRestoreCredentials, out io.Writer) error {
	f.requested, f.credential = object, cfg
	_, err := out.Write(f.artifact)
	return err
}

func (f *restoreFixture) inspect(context.Context, string, string) (service.VolumeRestoreNodeState, error) {
	return f.target, nil
}

func restoreArtifact(t *testing.T, appID, path string) ([]byte, domain.InstallationBackupTrust) {
	t.Helper()
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := domain.InstallationBackupKeys{
		InstallationID: "installation-1", SigningFingerprint: domain.InstallationBackupFingerprint(pub),
		Recipient: key.Recipient().String(), RecipientFingerprint: domain.InstallationBackupFingerprint([]byte(key.Recipient().String())),
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "message"), []byte("hello"), 0o640); err != nil {
		t.Fatal(err)
	}
	volume := volumebackup.Volume{ID: "volume-1", MountPath: path}
	var ciphertext, artifact bytes.Buffer
	if err := volumebackup.Capture(t.Context(), &ciphertext, keys.Recipient, []volumebackup.Source{{Volume: volume, Directory: dir}}); err != nil {
		t.Fatal(err)
	}
	_, err = volumebackup.Seal(t.Context(), &artifact, &ciphertext, volumebackup.Manifest{AppID: appID, Volumes: []volumebackup.Volume{volume}, CapturedAt: restoreCaptureTime, Revision: "captured"}, keys,
		func(_ context.Context, message []byte) (ed25519.PublicKey, []byte, error) {
			return pub, ed25519.Sign(priv, message), nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return artifact.Bytes(), domain.InstallationBackupTrust{InstallationID: keys.InstallationID, SigningFingerprint: keys.SigningFingerprint, RecoveryKey: key.String()}
}
