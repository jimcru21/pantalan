package volumebackup_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pantalan/pantalan/internal/volumebackup"
	"golang.org/x/sys/unix"
)

func TestVolumeBackupPreservesLinuxMetadata(t *testing.T) {
	source := volumebackup.Source{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: t.TempDir()}
	uid, gid := os.Getuid(), os.Getgid()
	if uid == 0 {
		uid, gid = 12345, 23456
	} else {
		groups, err := os.Getgroups()
		must(t, err)
		for _, group := range groups {
			if group != gid {
				gid = group
				break
			}
		}
		t.Logf("unprivileged: checking original numeric UID %d and GID %d", uid, gid)
	}
	file := filepath.Join(source.Directory, "file")
	must(t, os.WriteFile(file, []byte("file-data"), 0o600))
	must(t, os.Chown(file, uid, gid))
	must(t, unix.Chmod(file, 0o4640))
	must(t, os.Symlink("file", filepath.Join(source.Directory, "link")))
	must(t, os.Lchown(filepath.Join(source.Directory, "link"), uid, gid))
	// Linux POSIX ACL xattr v2: owner rw, named user 12000 r, group r, mask r, other none.
	acl := []byte{
		2, 0, 0, 0,
		1, 0, 6, 0, 255, 255, 255, 255,
		2, 0, 4, 0, 224, 46, 0, 0,
		4, 0, 4, 0, 255, 255, 255, 255,
		16, 0, 4, 0, 255, 255, 255, 255,
		32, 0, 0, 0, 255, 255, 255, 255,
	}
	attrs := map[string][]byte{"user.bytes": {0, 0xff, '\n', 1}, "user.empty": {}, "system.posix_acl_access": acl}
	for name, data := range attrs {
		if err := unix.Setxattr(file, name, data, 0); errors.Is(err, unix.ENOTSUP) {
			t.Skipf("test filesystem does not support %s", name)
		} else {
			must(t, err)
		}
	}
	must(t, os.WriteFile(filepath.Join(source.Directory, "no-acl"), nil, 0o640))
	must(t, unix.Setxattr(source.Directory, "system.posix_acl_default", acl, 0))
	must(t, unix.Chmod(file, 0o4640))
	at, mt := unix.Timespec{Sec: 1000000000, Nsec: 123}, unix.Timespec{Sec: 1000000001, Nsec: 789}
	for _, name := range []string{file, filepath.Join(source.Directory, "link")} {
		must(t, unix.UtimesNanoAt(unix.AT_FDCWD, name, []unix.Timespec{at, mt}, unix.AT_SYMLINK_NOFOLLOW))
	}
	sources := []volumebackup.Source{source}
	keys, trusted, sign := identity(t)
	f := captureArtifact(t, sources, manifest(sources), keys, sign)
	verified, err := volumebackup.Verify(t.Context(), f, fileSize(t, f), trusted)
	must(t, err)
	stagingParent := t.TempDir()
	must(t, unix.Setxattr(stagingParent, "system.posix_acl_default", acl, 0))
	out, err := verified.Extract(t.Context(), stagingParent)
	must(t, err)
	volDir := filepath.Join(out, source.ID)
	if _, err := unix.Getxattr(filepath.Join(volDir, "no-acl"), "system.posix_acl_access", nil); !errors.Is(err, unix.ENODATA) {
		t.Fatalf("restored file unexpectedly inherited an ACL: %v", err)
	}
	defaultACL := make([]byte, len(acl))
	n, err := unix.Getxattr(volDir, "system.posix_acl_default", defaultACL)
	must(t, err)
	if n != len(acl) || !bytes.Equal(defaultACL, acl) {
		t.Fatalf("restored directory default ACL = %x, want %x", defaultACL, acl)
	}
	file = filepath.Join(volDir, "file")
	for name, mode := range map[string]uint32{file: 0o4640, filepath.Join(out, source.ID, "link"): 0o777} {
		var st unix.Stat_t
		must(t, unix.Lstat(name, &st))
		if st.Uid != uint32(uid) || st.Gid != uint32(gid) || st.Mode&0o7777 != mode || st.Atim != at || st.Mtim != mt {
			t.Fatalf("metadata for %s: %d:%d %o, atime %v, mtime %v", name, st.Uid, st.Gid, st.Mode, st.Atim, st.Mtim)
		}
	}
	for name, want := range attrs {
		got := make([]byte, len(want))
		n, err := unix.Getxattr(file, name, got)
		must(t, err)
		if n != len(want) || !bytes.Equal(got, want) {
			t.Fatalf("%s = %x, want %x", name, got, want)
		}
	}
}

func TestVolumeBackupStreamsToAddedNodeStaging(t *testing.T) {
	const logicalBytes = 64 << 20
	const maxAlloc = 16 << 20
	source := volumebackup.Source{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: t.TempDir()}
	f, err := os.Create(filepath.Join(source.Directory, "large"))
	must(t, err)
	data := []byte("data at the end")
	_, err = f.WriteAt(data, logicalBytes-int64(len(data)))
	must(t, err)
	must(t, f.Close())
	sources := []volumebackup.Source{source}
	keys, trusted, sign := identity(t)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	artifact := captureArtifact(t, sources, manifest(sources), keys, sign)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > maxAlloc {
		t.Fatalf("capture and seal allocated %d bytes for %d logical bytes", got, logicalBytes)
	} else {
		t.Logf("capture and seal allocated %d bytes for %d logical bytes", got, logicalBytes)
	}
	size := fileSize(t, artifact)
	runtime.ReadMemStats(&before)
	verified, err := volumebackup.Verify(t.Context(), artifact, size, trusted)
	must(t, err)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > maxAlloc {
		t.Fatalf("verify allocated %d bytes for %d logical bytes", got, logicalBytes)
	} else {
		t.Logf("verify allocated %d bytes for %d logical bytes", got, logicalBytes)
	}
	if verified.DataBytes() != logicalBytes {
		t.Fatalf("reported data size = %d, want %d", verified.DataBytes(), logicalBytes)
	}

	parent := t.TempDir()
	reader, writer := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := verified.WriteArchive(t.Context(), writer)
		_ = writer.CloseWithError(err)
		sent <- err
	}()
	staging, err := volumebackup.ExtractArchive(t.Context(), reader, verified.Manifest().Volumes, parent)
	_ = reader.Close()
	sendErr := <-sent
	must(t, err)
	must(t, sendErr)
	restored, err := os.Open(filepath.Join(staging, "volume", "large"))
	must(t, err)
	defer restored.Close()
	got := make([]byte, len(data))
	_, err = restored.ReadAt(got, logicalBytes-int64(len(data)))
	must(t, err)
	if fileSize(t, restored) != logicalBytes || !bytes.Equal(got, data) {
		t.Fatalf("staging did not receive the complete file: %q", got)
	}
}
