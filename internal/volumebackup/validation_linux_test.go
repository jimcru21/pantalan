package volumebackup_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"github.com/pantalan/pantalan/internal/volumebackup"
	"golang.org/x/sys/unix"
)

func TestVerifyVolumeBackupTrustAndRotation(t *testing.T) {
	sources := []volumebackup.Source{{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: t.TempDir()}}
	ctx := t.Context()
	store, err := sqlite.Open(ctx, t.TempDir())
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	keys := service.NewInstallationBackupKeyService(store, store)
	original, err := keys.Generate(ctx, "")
	must(t, err)
	trusted := domain.InstallationBackupTrust{
		InstallationID: original.InstallationID, SigningFingerprint: original.SigningFingerprint, RecoveryKey: original.RecoveryKey,
	}
	sign := keys.Sign
	data := filepath.Join(sources[0].Directory, "test")
	must(t, os.WriteFile(data, []byte("old-data"), 0o600))
	old := captureArtifact(t, sources, manifest(sources), original.InstallationBackupKeys, sign)
	oldVerified, err := volumebackup.Verify(ctx, old, fileSize(t, old), trusted)
	must(t, err)
	raw := readArtifact(t, old)

	rotated, err := keys.Generate(ctx, original.Revision)
	must(t, err)
	rotatedTrust := trusted
	rotatedTrust.RecoveryKey = rotated.RecoveryKey
	must(t, os.WriteFile(data, []byte("new-data"), 0o600))
	newBackup := captureArtifact(t, sources, manifest(sources), rotated.InstallationBackupKeys, sign)
	newVerified, err := volumebackup.Verify(ctx, newBackup, fileSize(t, newBackup), rotatedTrust)
	must(t, err)
	if newVerified.Fingerprint() == oldVerified.Fingerprint() || newVerified.Manifest().SigningFingerprint != oldVerified.Manifest().SigningFingerprint {
		t.Fatal("rotation did not retain the signing identity and distinguish the artifacts")
	}
	kept, err := volumebackup.Verify(ctx, old, fileSize(t, old), trusted)
	must(t, err)
	staged, err := kept.Extract(ctx, t.TempDir())
	must(t, err)
	oldData, err := os.ReadFile(filepath.Join(staged, "volume", "test"))
	must(t, err)
	if string(oldData) != "old-data" {
		t.Fatalf("retained key did not restore old data: %q", oldData)
	}
	if _, err := volumebackup.Verify(ctx, newBackup, fileSize(t, newBackup), trusted); err == nil || !strings.Contains(err.Error(), "wrong Recovery Key") {
		t.Fatalf("old key opened the new backup: %v", err)
	}

	// Both ciphertexts use the same recipient and signer; only the signed digest
	// distinguishes a substituted valid ciphertext from the original.
	other := captureArtifact(t, sources, manifest(sources), original.InstallationBackupKeys, sign)
	otherRaw := readArtifact(t, other)
	start, end := payloadBounds(raw)
	otherStart, otherEnd := payloadBounds(otherRaw)
	swapped := append(bytes.Clone(raw[:start]), otherRaw[otherStart:otherEnd]...)
	swapped = append(swapped, raw[end:]...)
	corrupt := bytes.Clone(raw)
	corrupt[(start+end)/2] ^= 0x80
	manifestChanged := bytes.Replace(raw, []byte(`"app_id":"app"`), []byte(`"app_id":"new"`), 1)
	badSignature := bytes.Clone(raw)
	badSignature[len(badSignature)-1] ^= 1
	_, unrelated, _ := identity(t)
	unrelated.RecoveryKey = trusted.RecoveryKey
	missingFingerprint := trusted
	missingFingerprint.SigningFingerprint = ""
	wrongInstallation := trusted
	wrongInstallation.InstallationID = "other"
	wrongVersion := oldVerified.Manifest()
	wrongVersion.Format++
	wrongMount := oldVerified.Manifest()
	wrongMount.Volumes[0].MountPath = "/other"
	for _, tc := range []struct {
		name, reason string
		artifact     []byte
		trust        domain.InstallationBackupTrust
	}{
		{"ciphertext corruption", "Volume Backup", corrupt, trusted},
		{"truncated header", "truncated", raw[:8], trusted},
		{"truncated payload", "Volume Backup", append(bytes.Clone(raw[:end-16]), raw[end:]...), trusted},
		{"truncated footer", "signature", raw[:len(raw)-1], trusted},
		{"substituted ciphertext", "ciphertext does not match", swapped, trusted},
		{"substituted manifest", "signature", manifestChanged, trusted},
		{"signed manifest with inconsistent mount", "inventory does not match", wireArtifact(t, wrongMount, raw[start:end], sign), trusted},
		{"unsupported signed version", "unsupported Volume Backup format", wireArtifact(t, wrongVersion, raw[start:end], sign), trusted},
		{"wrong Recovery Key", "wrong Recovery Key", raw, rotatedTrust},
		{"untrusted signing fingerprint", "trusted signing fingerprint", raw, unrelated},
		{"missing independent fingerprint", "trusted signing fingerprint", raw, missingFingerprint},
		{"corrupt signature", "signature", badSignature, trusted},
		{"wrong installation", "installation identity", raw, wrongInstallation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := volumebackup.Verify(t.Context(), bytes.NewReader(tc.artifact), int64(len(tc.artifact)), tc.trust)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("wanted %q, got %v", tc.reason, err)
			}
		})
	}
}

func TestVerifiedExtractionRejectsChangedCiphertext(t *testing.T) {
	sources := []volumebackup.Source{{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: t.TempDir()}}
	keys, trust, sign := identity(t)
	raw := readArtifact(t, captureArtifact(t, sources, manifest(sources), keys, sign))
	verified, err := volumebackup.Verify(t.Context(), bytes.NewReader(raw), int64(len(raw)), trust)
	must(t, err)
	start, end := payloadBounds(raw)
	raw[end-(end-start)/6] ^= 0x80
	parent := t.TempDir()
	if _, err := verified.Extract(t.Context(), parent); err == nil {
		t.Fatal("extract accepted ciphertext changed after verification")
	}
	entries, err := os.ReadDir(parent)
	must(t, err)
	if len(entries) != 0 {
		t.Fatal("failed extraction left staging")
	}
}

func TestVolumeArchiveRejectsInvalidMembers(t *testing.T) {
	volumes := []volumebackup.Volume{{ID: "volume-a", MountPath: "/data"}, {ID: "volume-b", MountPath: "/cache"}}
	dir := header("0", tar.TypeDir, "")
	dir2 := header("1", tar.TypeDir, "")
	file := header("0/file", tar.TypeReg, "")
	file.PAXRecords = map[string]string{"PANTALAN.linkable": "1"}
	changedLink := header("0/link", tar.TypeLink, file.Name)
	changedLink.Uid = 123
	for _, tc := range []struct {
		name    string
		members []tar.Header
	}{
		{"parent traversal", []tar.Header{dir, header("0/../outside", tar.TypeReg, ""), dir2}},
		{"absolute path", []tar.Header{dir, header("/outside", tar.TypeReg, ""), dir2}},
		{"absolute symlink", []tar.Header{dir, header("0/link", tar.TypeSymlink, "/outside"), dir2}},
		{"escaping symlink", []tar.Header{dir, header("0/link", tar.TypeSymlink, "../outside"), dir2}},
		{"symlink with internal parent step", []tar.Header{dir, header("0/link", tar.TypeSymlink, "sub/../outside"), dir2}},
		{"symlink ancestor", []tar.Header{dir, header("0/link", tar.TypeSymlink, "somewhere"), header("0/link/file", tar.TypeReg, ""), dir2}},
		{"escaping hard link", []tar.Header{dir, header("0/link", tar.TypeLink, "../outside"), dir2}},
		{"cross-Volume hard link", []tar.Header{dir, file, dir2, header("1/link", tar.TypeLink, file.Name)}},
		{"hard link with conflicting metadata", []tar.Header{dir, file, changedLink, dir2}},
		{"duplicate member", []tar.Header{dir, file, file, dir2}},
		{"missing Volume root", []tar.Header{dir}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compressed := compressedFixture(t, volumes, tc.members)
			parent := t.TempDir()
			stageParent := filepath.Join(parent, "staging")
			must(t, os.Mkdir(stageParent, 0o700))
			outside := filepath.Join(parent, "outside")
			must(t, os.WriteFile(outside, []byte("keep"), 0o600))
			if _, err := volumebackup.ExtractArchive(t.Context(), bytes.NewReader(compressed), volumes, stageParent); err == nil {
				t.Fatal("unsafe archive was extracted")
			}
			entries, err := os.ReadDir(stageParent)
			must(t, err)
			original, err := os.ReadFile(outside)
			must(t, err)
			if len(entries) != 0 || string(original) != "keep" {
				t.Fatal("failed extraction left staging or touched unrelated data")
			}

			keys, trust, sign := identity(t)
			var encrypted, sealed bytes.Buffer
			recipient, err := age.ParseX25519Recipient(keys.Recipient)
			must(t, err)
			w, err := age.Encrypt(&encrypted, recipient)
			must(t, err)
			_, err = w.Write(compressed)
			must(t, err)
			must(t, w.Close())
			meta := volumebackup.Manifest{AppID: "app", CapturedAt: time.Unix(1, 0), Volumes: volumes}
			_, err = volumebackup.Seal(t.Context(), &sealed, &encrypted, meta, keys, sign)
			must(t, err)
			if _, err := volumebackup.Verify(t.Context(), bytes.NewReader(sealed.Bytes()), int64(sealed.Len()), trust); err == nil {
				t.Fatal("valid signature bypassed archive checks")
			}
		})
	}
}

func TestCaptureRejectsOutsideSymlinkAndUnsupportedMetadata(t *testing.T) {
	keys, _, _ := identity(t)
	t.Run("FIFO", func(t *testing.T) {
		root := t.TempDir()
		must(t, unix.Mkfifo(filepath.Join(root, "pipe"), 0o600))
		source := volumebackup.Source{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: root}
		if err := volumebackup.Capture(t.Context(), io.Discard, keys.Recipient, []volumebackup.Source{source}); err == nil || !strings.Contains(err.Error(), "unsupported Volume entry type") {
			t.Fatalf("captured unsupported source FIFO: %v", err)
		}
	})
	for _, target := range []string{"../outside", "/etc", "sub/../outside"} {
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			must(t, os.Symlink(target, filepath.Join(root, "link")))
			source := volumebackup.Source{Volume: volumebackup.Volume{ID: "volume", MountPath: "/data"}, Directory: root}
			if err := volumebackup.Capture(t.Context(), io.Discard, keys.Recipient, []volumebackup.Source{source}); err == nil || !strings.Contains(err.Error(), "symlink target") {
				t.Fatalf("captured unsafe source link: %v", err)
			}
		})
	}
}

func header(name string, typ byte, link string) tar.Header {
	h := tar.Header{Name: name, Typeflag: typ, Linkname: link, Format: tar.FormatPAX}
	if typ != tar.TypeLink {
		h.Uid, h.Gid = os.Getuid(), os.Getgid()
		h.Mode, h.ModTime, h.AccessTime = 0o700, time.Unix(100, 0), time.Unix(100, 0)
		if typ == tar.TypeSymlink {
			h.Mode = 0o777
		}
	}
	return h
}

func compressedFixture(t *testing.T, volumes []volumebackup.Volume, members []tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	archive := tar.NewWriter(z)
	inventory, err := json.Marshal(volumes)
	must(t, err)
	must(t, archive.WriteHeader(&tar.Header{Name: "volumes.json", Typeflag: tar.TypeReg, Size: int64(len(inventory))}))
	_, err = archive.Write(inventory)
	must(t, err)
	for _, member := range members {
		must(t, archive.WriteHeader(&member))
	}
	must(t, archive.Close())
	must(t, z.Close())
	return out.Bytes()
}

// wireArtifact creates a correctly signed fixture for a version Seal cannot emit.
func wireArtifact(t *testing.T, meta volumebackup.Manifest, ciphertext []byte, sign volumebackup.SignFunc) []byte {
	t.Helper()
	const magic = "PANTALAN-VOLUME-BACKUP\n"
	raw, err := json.Marshal(meta)
	must(t, err)
	var out bytes.Buffer
	out.WriteString(magic)
	must(t, binary.Write(&out, binary.BigEndian, uint32(len(raw))))
	out.Write(raw)
	out.Write(ciphertext)
	digest := sha256.Sum256(ciphertext)
	message := append([]byte(magic), digest[:]...)
	message = append(message, raw...)
	pub, sig, err := sign(t.Context(), message)
	must(t, err)
	out.Write(digest[:])
	out.Write(pub)
	out.Write(sig)
	return out.Bytes()
}

func payloadBounds(artifact []byte) (int, int) {
	prefix := len("PANTALAN-VOLUME-BACKUP\n")
	return prefix + 4 + int(binary.BigEndian.Uint32(artifact[prefix:])), len(artifact) - 128
}

func readArtifact(t *testing.T, f *os.File) []byte {
	t.Helper()
	data, err := io.ReadAll(io.NewSectionReader(f, 0, fileSize(t, f)))
	must(t, err)
	return data
}
