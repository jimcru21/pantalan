package volumebackup_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

func TestArtifactRoundTrip(t *testing.T) {
	ctx := t.Context()
	sources := []volumebackup.Source{
		{Volume: volumebackup.Volume{ID: "volume-b", MountPath: "/cache"}, Directory: t.TempDir()},
		{Volume: volumebackup.Volume{ID: "volume-a", MountPath: "/data"}, Directory: t.TempDir()},
	}
	src := sources[1].Directory
	must(t, os.Mkdir(filepath.Join(src, "empty"), 0o751))
	must(t, os.WriteFile(filepath.Join(src, "data"), []byte{0, 0x80, 0xff}, 0o641))
	must(t, os.Link(filepath.Join(src, "data"), filepath.Join(src, "hard")))
	must(t, os.Symlink("../data", filepath.Join(src, "empty", "link")))
	must(t, os.Mkdir(filepath.Join(src, "unused"), 0o700))
	mtime := time.Unix(123456789, 123456789)
	atime := mtime.Add(-time.Hour)
	must(t, os.Chtimes(filepath.Join(src, "data"), atime, mtime))
	must(t, os.Chtimes(src, atime, mtime))
	keys, trust, sign := identity(t)
	estimate, err := volumebackup.Estimate(ctx, keys.Recipient, sources)
	must(t, err)
	want := manifest(sources)
	artifact := captureArtifact(t, sources, want, keys, sign)
	if size := fileSize(t, artifact); estimate < uint64(size) {
		t.Fatalf("preflight estimate %d bytes is below the artifact size %d", estimate, size)
	}
	verified, err := volumebackup.Verify(ctx, artifact, fileSize(t, artifact), trust)
	must(t, err)
	got := verified.Manifest()
	if got.InstallationID != keys.InstallationID || got.SigningFingerprint != keys.SigningFingerprint ||
		got.RecipientFingerprint != keys.RecipientFingerprint || got.Format != 1 || got.AppID != want.AppID ||
		got.Revision != want.Revision || !got.CapturedAt.Equal(want.CapturedAt) ||
		!reflect.DeepEqual(got.Volumes, []volumebackup.Volume{sources[1].Volume, sources[0].Volume}) || verified.DataBytes() != 3 {
		t.Fatalf("verified manifest = %+v, data bytes = %d", got, verified.DataBytes())
	}
	out, err := verified.Extract(ctx, t.TempDir())
	must(t, err)
	dst := filepath.Join(out, "volume-a")
	file := filepath.Join(dst, "data")
	info, err := os.Stat(file)
	must(t, err)
	hard, err := os.Stat(filepath.Join(dst, "hard"))
	must(t, err)
	if !os.SameFile(info, hard) || info.Mode().Perm() != 0o641 || !info.ModTime().Equal(mtime) {
		t.Fatalf("file mode/time or hard link did not round-trip: %v", info)
	}
	data, err := os.ReadFile(file)
	must(t, err)
	if !bytes.Equal(data, []byte{0, 0x80, 0xff}) {
		t.Fatalf("restored data = %x", data)
	}
	link, err := os.Readlink(filepath.Join(dst, "empty", "link"))
	must(t, err)
	if link != "../data" {
		t.Fatalf("restored link = %q", link)
	}
	for _, empty := range []string{filepath.Join(dst, "unused"), filepath.Join(out, "volume-b")} {
		entries, err := os.ReadDir(empty)
		must(t, err)
		if len(entries) != 0 {
			t.Fatalf("%s is not empty", empty)
		}
	}
	root, err := os.Stat(dst)
	must(t, err)
	if !root.ModTime().Equal(mtime) {
		t.Fatalf("restored Volume root modification time = %v", root.ModTime())
	}
}

func captureArtifact(t *testing.T, sources []volumebackup.Source, meta volumebackup.Manifest, keys domain.InstallationBackupKeys, sign volumebackup.SignFunc) *os.File {
	t.Helper()
	ciphertext := tempFile(t)
	must(t, volumebackup.Capture(t.Context(), ciphertext, keys.Recipient, sources))
	_, err := ciphertext.Seek(0, io.SeekStart)
	must(t, err)
	artifact := tempFile(t)
	_, err = volumebackup.Seal(t.Context(), artifact, ciphertext, meta, keys, sign)
	must(t, err)
	return artifact
}

func manifest(sources []volumebackup.Source) volumebackup.Manifest {
	meta := volumebackup.Manifest{AppID: "app", Revision: "sha256:example", CapturedAt: time.Unix(1770000000, 123).UTC()}
	for _, source := range sources {
		meta.Volumes = append(meta.Volumes, source.Volume)
	}
	return meta
}

func identity(t *testing.T) (domain.InstallationBackupKeys, domain.InstallationBackupTrust, volumebackup.SignFunc) {
	t.Helper()
	key, err := age.GenerateX25519Identity()
	must(t, err)
	pub, private, err := ed25519.GenerateKey(nil)
	must(t, err)
	keys := domain.InstallationBackupKeys{
		InstallationID: "installation", Recipient: key.Recipient().String(),
		RecipientFingerprint: service.InstallationBackupFingerprint([]byte(key.Recipient().String())),
		SigningFingerprint:   service.InstallationBackupFingerprint(pub),
	}
	return keys, domain.InstallationBackupTrust{
			InstallationID: keys.InstallationID, SigningFingerprint: keys.SigningFingerprint, RecoveryKey: key.String(),
		}, func(_ context.Context, message []byte) (ed25519.PublicKey, []byte, error) {
			return pub, ed25519.Sign(private, message), nil
		}
}

func tempFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "artifact-")
	must(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func fileSize(t *testing.T, f *os.File) int64 {
	t.Helper()
	info, err := f.Stat()
	must(t, err)
	return info.Size()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
