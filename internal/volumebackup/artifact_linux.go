// Package volumebackup captures and verifies a stopped App's Volume Backup.
package volumebackup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	magic       = "PANTALAN-VOLUME-BACKUP\n"
	format      = 1
	maxManifest = 64 << 10
	prefixSize  = len(magic) + 4
	footerSize  = sha256.Size + ed25519.PublicKeySize + ed25519.SignatureSize
)

// Volume binds a Volume ID to its mount path inside the App.
type Volume struct {
	ID        string `json:"id"`
	MountPath string `json:"mount_path"`
}

// Manifest describes the capture, with Volumes ordered by ID in the artifact.
// Seal sets the format, installation ID and fingerprints from the selected keys.
type Manifest struct {
	Format               int       `json:"format"`
	InstallationID       string    `json:"installation_id"`
	AppID                string    `json:"app_id"`
	Volumes              []Volume  `json:"volumes"`
	CapturedAt           time.Time `json:"captured_at"`
	Revision             string    `json:"revision,omitempty"`
	RecipientFingerprint string    `json:"recipient_fingerprint"`
	SigningFingerprint   string    `json:"signing_fingerprint"`
}

// SignFunc is satisfied by (*service.InstallationBackupKeyService).Sign.
type SignFunc func(context.Context, []byte) (ed25519.PublicKey, []byte, error)

// SealCapture adapts the source's capture checkpoint to the signed wire format.
// Its fingerprint is the same one Verify returns, not a provider's ETag.
func SealCapture(ctx context.Context, out io.Writer, ciphertext io.Reader, capture service.VolumeCaptureStatus, keys *service.InstallationBackupKeyService) (string, error) {
	meta := Manifest{AppID: capture.AppID, Revision: capture.Revision, CapturedAt: capture.CapturedAt, Volumes: make([]Volume, len(capture.Volumes))}
	for i, v := range capture.Volumes {
		meta.Volumes[i] = Volume{ID: v.ID, MountPath: v.Path}
	}
	var fingerprint string
	_, err := Seal(ctx, out, ciphertext, meta, capture.Keys, func(ctx context.Context, message []byte) (ed25519.PublicKey, []byte, error) {
		fingerprint = service.InstallationBackupFingerprint(message)
		return keys.Sign(ctx, message)
	})
	return fingerprint, err
}

// Seal runs on Pantalan's Node. It streams the encrypted capture into a fresh
// output and appends the signature using the existing Installation Backup
// signer. Do not retain or publish output if Seal returns an error.
//
// Wire format: magic, big-endian uint32 manifest length, JSON manifest,
// age ciphertext, SHA-256 of ciphertext, Ed25519 public key and signature.
// The signature binds the domain separator, ciphertext digest and manifest.
func Seal(ctx context.Context, out io.Writer, ciphertext io.Reader, meta Manifest, keys domain.InstallationBackupKeys, sign SignFunc) (Manifest, error) {
	meta.Format = format
	meta.InstallationID = keys.InstallationID
	meta.RecipientFingerprint = keys.RecipientFingerprint
	meta.SigningFingerprint = keys.SigningFingerprint
	meta.CapturedAt = meta.CapturedAt.UTC()
	meta.Volumes = slices.Clone(meta.Volumes)
	sortVolumes(meta.Volumes)
	if err := validateManifest(meta); err != nil {
		return Manifest{}, err
	}
	if service.InstallationBackupFingerprint([]byte(keys.Recipient)) != meta.RecipientFingerprint {
		return Manifest{}, errors.New("Volume Backup recipient fingerprint does not match the selected public recipient")
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return Manifest{}, err
	}
	if len(raw) > maxManifest {
		return Manifest{}, errors.New("Volume Backup manifest exceeds size limit")
	}
	var prefix [prefixSize]byte
	copy(prefix[:], magic)
	binary.BigEndian.PutUint32(prefix[len(magic):], uint32(len(raw)))
	if _, err := out.Write(prefix[:]); err != nil {
		return Manifest{}, err
	}
	if _, err := out.Write(raw); err != nil {
		return Manifest{}, err
	}
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, digest), contextReader{ctx, ciphertext})
	if err != nil {
		return Manifest{}, fmt.Errorf("copy encrypted Volume Backup: %w", err)
	}
	if n == 0 {
		return Manifest{}, errors.New("empty encrypted Volume Backup")
	}
	var footer [footerSize]byte
	sum := digest.Sum(footer[:0])
	message := signed(raw, sum)
	pub, sig, err := sign(ctx, message)
	if err != nil {
		return Manifest{}, err
	}
	if !service.VerifyInstallationBackupSignature(meta.SigningFingerprint, pub, message, sig) {
		return Manifest{}, errors.New("Volume Backup signing key does not match the selected Installation Backup key")
	}
	copy(footer[sha256.Size:], pub)
	copy(footer[sha256.Size+ed25519.PublicKeySize:], sig)
	if _, err := out.Write(footer[:]); err != nil {
		return Manifest{}, err
	}
	return meta, nil
}

// Verified holds a verified artifact and its operation-local Recovery Key.
// Keep the input open, private and unchanged for the lifetime of this value.
// Neither the key nor the input is exported or serialized.
type Verified struct {
	meta        Manifest
	fingerprint string
	archiveSize archiveSize
	in          io.ReaderAt
	start, size int64
	digest      [sha256.Size]byte
	key         *age.X25519Identity
}

func (v *Verified) Manifest() Manifest {
	meta := v.meta
	meta.Volumes = slices.Clone(meta.Volumes)
	return meta
}

// Fingerprint binds the exact signed manifest and ciphertext for confirmation.
func (v *Verified) Fingerprint() string { return v.fingerprint }

// DataBytes counts logical regular file bytes, with each hardlinked inode
// counted once. It excludes filesystem allocation and metadata overhead.
func (v *Verified) DataBytes() int64 { return v.archiveSize.dataBytes }

// Verify runs on Pantalan's Node with trust from the independent Recovery Kit.
// It checks the complete artifact, including the archive, without disk writes.
// size is the exact length of the artifact at offset zero.
func Verify(ctx context.Context, in io.ReaderAt, size int64, trust domain.InstallationBackupTrust) (*Verified, error) {
	var prefix [prefixSize]byte
	if size < int64(prefixSize+footerSize) || readAt(in, prefix[:], 0) != nil || string(prefix[:len(magic)]) != magic {
		return nil, errors.New("not a Volume Backup or its header is truncated")
	}
	n := int64(binary.BigEndian.Uint32(prefix[len(magic):]))
	start := int64(prefixSize) + n
	if n == 0 || n > maxManifest || size <= start+footerSize {
		return nil, errors.New("invalid Volume Backup manifest size or truncated artifact")
	}
	raw := make([]byte, n)
	var footer [footerSize]byte
	if err := readAt(in, raw, int64(prefixSize)); err != nil {
		return nil, fmt.Errorf("read Volume Backup manifest: %w", err)
	}
	if err := readAt(in, footer[:], size-footerSize); err != nil {
		return nil, fmt.Errorf("read Volume Backup signature: %w", err)
	}
	sum, pub, sig := footer[:sha256.Size], footer[sha256.Size:sha256.Size+ed25519.PublicKeySize], footer[sha256.Size+ed25519.PublicKeySize:]
	message := signed(raw, sum)
	if !service.VerifyInstallationBackupSignature(trust.SigningFingerprint, pub, message, sig) {
		return nil, errors.New("Volume Backup signature does not match the trusted signing fingerprint; check the independent Recovery Kit and artifact")
	}
	var meta Manifest
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("invalid signed Volume Backup manifest: %w", err)
	}
	if err := validateManifest(meta); err != nil {
		return nil, err
	}
	if meta.InstallationID != trust.InstallationID || meta.SigningFingerprint != trust.SigningFingerprint {
		return nil, errors.New("Volume Backup installation identity does not match the independent Recovery Kit")
	}
	key, err := age.ParseX25519Identity(strings.TrimSpace(trust.RecoveryKey))
	if err != nil {
		return nil, errors.New("invalid Recovery Key; supply the age private key from the Recovery Kit")
	}
	if service.InstallationBackupFingerprint([]byte(key.Recipient().String())) != meta.RecipientFingerprint {
		return nil, fmt.Errorf("wrong Recovery Key: this Volume Backup needs %s", meta.RecipientFingerprint)
	}
	v := &Verified{meta: meta, fingerprint: service.InstallationBackupFingerprint(message), in: in, start: start, size: size - start - footerSize, digest: [sha256.Size]byte(sum), key: key}
	v.archiveSize, err = v.scan(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// WriteArchive streams the verified compressed plaintext archive to isolated
// staging over an authenticated link, without sharing the Recovery Key. The
// consumer must discard its staging if either side fails, and must not expose
// plaintext as a backup object. ExtractArchive consumes this stream.
func (v *Verified) WriteArchive(ctx context.Context, out io.Writer) error {
	_, err := v.scan(ctx, out, nil)
	return err
}

func (v *Verified) scan(ctx context.Context, out io.Writer, target *extractor) (archiveSize, error) {
	digest := sha256.New()
	ciphertext := io.TeeReader(contextReader{ctx, io.NewSectionReader(v.in, v.start, v.size)}, digest)
	plaintext, err := age.Decrypt(ciphertext, v.key)
	if err != nil {
		return archiveSize{}, fmt.Errorf("decrypt Volume Backup: %w", err)
	}
	if out != nil {
		plaintext = io.TeeReader(plaintext, out)
	}
	n, err := scanArchive(ctx, plaintext, v.meta.Volumes, target)
	if err != nil {
		return archiveSize{}, fmt.Errorf("read Volume Backup archive: %w", err)
	}
	if !bytes.Equal(digest.Sum(nil), v.digest[:]) {
		return archiveSize{}, errors.New("Volume Backup ciphertext does not match its signature")
	}
	return n, nil
}

func validateManifest(meta Manifest) error {
	if meta.Format != format {
		return fmt.Errorf("unsupported Volume Backup format %d", meta.Format)
	}
	if meta.InstallationID == "" || meta.AppID == "" || meta.CapturedAt.IsZero() || meta.RecipientFingerprint == "" || meta.SigningFingerprint == "" {
		return errors.New("incomplete Volume Backup manifest")
	}
	return validateVolumes(meta.Volumes)
}

func sortVolumes(volumes []Volume) {
	slices.SortFunc(volumes, func(a, b Volume) int { return strings.Compare(a.ID, b.ID) })
}

func validateVolumes(volumes []Volume) error {
	if len(volumes) == 0 || len(volumes) > 1024 {
		return errors.New("invalid Volume Backup Volume count (expected 1–1024)")
	}
	defs := make([]domain.Volume, 0, len(volumes))
	for i, v := range volumes {
		if !validName(v.ID) || (i > 0 && volumes[i-1].ID >= v.ID) {
			return errors.New("invalid or duplicate Volume Backup Volume ID")
		}
		def := domain.Volume{ID: v.ID, Path: v.MountPath}
		if err := domain.CheckVolume(defs, def); err != nil {
			return err
		}
		defs = append(defs, def)
	}
	return nil
}

func signed(raw, digest []byte) []byte {
	b := make([]byte, 0, len(magic)+len(digest)+len(raw))
	b = append(b, magic...)
	b = append(b, digest...)
	return append(b, raw...)
}

func readAt(in io.ReaderAt, b []byte, offset int64) error {
	_, err := io.ReadFull(io.NewSectionReader(in, offset, int64(len(b))), b)
	return err
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}
