// Package installationbackup captures and verifies portable Installation Backups.
package installationbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/service"
	"golang.org/x/mod/semver"
)

const (
	magic       = "PANTBK\r\n"
	format      = 1
	maxMetadata = 4096
	// shortcut: the SQLite image and identity files fit in memory; use an encrypted scratch store if installations outgrow this limit.
	maxBytes = 256 << 20
	maxFiles = 10000
)

// State is the SQLite boundary. Check must validate in memory, and when
// forward is true, try forward migrations on that copy only.
type State struct {
	Snapshot func(context.Context, string) ([]byte, error)
	Check    func(context.Context, []byte, bool) (domain.InstallationBackupKeyRecord, error)
}

type Metadata struct {
	Format               int       `json:"format"`
	InstallationID       string    `json:"installation_id"`
	Release              string    `json:"release"`
	CreatedAt            time.Time `json:"created_at"`
	RecipientFingerprint string    `json:"recipient_fingerprint"`
}

// Capture reads Settings under the same lock as the SQLite snapshot and
// identity files. The callback must not acquire the installation lock itself.
type Capture struct {
	DataDir  string
	Release  string
	Settings func() (map[string]string, error)
	State    State
}

// Create publishes a complete encrypted artifact at destination, without
// replacing an existing path. Only ciphertext goes into its temporary file.
func (c Capture) Create(ctx context.Context, destination string, now time.Time) (Metadata, error) {
	meta, files, signer, recipient, err := c.collect(ctx, now)
	if err != nil {
		return Metadata{}, err
	}
	dir := filepath.Dir(destination)
	f, err := os.CreateTemp(dir, ".pantalan-backup-*")
	if err != nil {
		return Metadata{}, err
	}
	defer os.Remove(f.Name())
	err = seal(ctx, f, meta, files, signer, recipient)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return Metadata{}, err
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return Metadata{}, err
	}
	defer d.Close()
	if err := os.Link(f.Name(), destination); err != nil {
		return Metadata{}, fmt.Errorf("publish Installation Backup (destination must not exist): %w", err)
	}
	if err := d.Sync(); err != nil {
		return Metadata{}, errors.Join(fmt.Errorf("sync Installation Backup destination: %w", err), os.Remove(destination))
	}
	return meta, nil
}

func (c Capture) collect(ctx context.Context, now time.Time) (Metadata, files, ed25519.PrivateKey, *age.X25519Recipient, error) {
	fail := func(err error) (Metadata, files, ed25519.PrivateKey, *age.X25519Recipient, error) {
		return Metadata{}, nil, nil, nil, err
	}
	if !validRelease(c.Release) || now.IsZero() {
		return fail(errors.New("Installation Backup needs a valid Release and creation time"))
	}
	files, err := c.read(ctx)
	if err != nil {
		return fail(err)
	}
	keys, err := c.State.Check(ctx, files[databaseName], false)
	if err != nil {
		return fail(err)
	}
	if keys.InstallationID == "" || len(keys.SigningSeed) != ed25519.SeedSize {
		return fail(errors.New("Installation Backup signing identity is missing; configure an Installation Backup recipient"))
	}
	recipient, err := age.ParseX25519Recipient(keys.Recipient)
	if err != nil || recipient.String() != keys.Recipient {
		return fail(errors.New("Installation Backup recipient is missing or invalid; configure an Installation Backup recipient"))
	}
	if _, err := files.validate(now); err != nil {
		return fail(err)
	}
	metadata := Metadata{Format: format, InstallationID: keys.InstallationID, Release: c.Release, CreatedAt: now.UTC(), RecipientFingerprint: fingerprint([]byte(keys.Recipient))}
	return metadata, files, ed25519.NewKeyFromSeed(keys.SigningSeed), recipient, nil
}

func (c Capture) read(ctx context.Context) (files, error) {
	release, err := installationstate.Lock(ctx, c.DataDir)
	if err != nil {
		return nil, fmt.Errorf("coordinate Installation Backup capture: %w", err)
	}
	defer release()
	if err := installationstate.CheckNormalStartup(c.DataDir); err != nil {
		return nil, err
	}
	settings, err := c.Settings()
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(settings)
	if err != nil || len(encoded) > maxSettings {
		return nil, errors.New("Installation Backup settings are too large")
	}
	image, err := c.State.Snapshot(ctx, c.DataDir)
	if err != nil {
		return nil, err
	}
	return readFiles(c.DataDir, files{settingsName: encoded, databaseName: image})
}

// Wire format: magic, metadata size (big-endian), Ed25519 public key and
// signature, SHA-256 of the encrypted payload, JSON metadata, age payload.
// The domain-separated signature binds the ciphertext digest and metadata.
func seal(ctx context.Context, out io.WriteSeeker, meta Metadata, files files, signer ed25519.PrivateKey, recipient *age.X25519Recipient) error {
	raw, err := json.Marshal(meta)
	if err != nil || len(raw) > maxMetadata {
		return errors.New("Installation Backup metadata is too large")
	}
	var prefix [len(magic) + 4]byte
	copy(prefix[:], magic)
	binary.BigEndian.PutUint32(prefix[len(magic):], uint32(len(raw)))
	if _, err := out.Write(prefix[:]); err != nil {
		return err
	}
	var header [ed25519.PublicKeySize + ed25519.SignatureSize + sha256.Size]byte
	if _, err := out.Write(header[:]); err != nil {
		return err
	}
	if _, err := out.Write(raw); err != nil {
		return err
	}
	digest := sha256.New()
	ciphertext, err := age.Encrypt(io.MultiWriter(out, digest), recipient)
	if err != nil {
		return fmt.Errorf("encrypt Installation Backup: %w", err)
	}
	archive := tar.NewWriter(ciphertext)
	if err := files.write(ctx, archive); err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	if err := ciphertext.Close(); err != nil {
		return err
	}
	sum := digest.Sum(nil)
	copy(header[:], signer.Public().(ed25519.PublicKey))
	copy(header[ed25519.PublicKeySize:], ed25519.Sign(signer, signed(sum, raw)))
	copy(header[ed25519.PublicKeySize+ed25519.SignatureSize:], sum)
	if _, err := out.Seek(int64(len(prefix)), io.SeekStart); err != nil {
		return err
	}
	_, err = out.Write(header[:])
	return err
}

// Trust must come from an independent Recovery Kit, not the artifact.
// RecoveryKey is the age X25519 private key; it is never included in a report.
type Trust struct {
	InstallationID     string
	SigningFingerprint string
	RecoveryKey        string
}

type Verified struct {
	Metadata
	ExpiredCertificates []string `json:"expired_certificates,omitempty"`
	files               files
}

// FileNames gives the complete verified inventory in an order independent of
// the artifact. Names are slash-separated and validated before Verify returns.
func (v Verified) FileNames() []string { return slices.Sorted(maps.Keys(v.files)) }

// File returns a verified member for an installer to stage. The caller must
// not modify the returned bytes.
func (v Verified) File(name string) ([]byte, bool) {
	data, ok := v.files[name]
	return data, ok
}

// Verify authenticates the independent identity and the complete payload,
// then checks its contents and migration compatibility without mutating disk.
func (s State) Verify(ctx context.Context, in io.Reader, trust Trust, release string, now time.Time) (Verified, error) {
	meta, digest, public, err := readHeader(in, trust, release)
	if err != nil {
		return Verified{}, err
	}
	key, err := age.ParseX25519Identity(trust.RecoveryKey)
	if err != nil {
		return Verified{}, errors.New("invalid Recovery Key; supply the age private key from the Recovery Kit")
	}
	if fingerprint([]byte(key.Recipient().String())) != meta.RecipientFingerprint {
		return Verified{}, fmt.Errorf("wrong Recovery Key: this Installation Backup needs %s", meta.RecipientFingerprint)
	}
	files, err := decrypt(ctx, in, key, digest)
	if err != nil {
		return Verified{}, err
	}
	expired, err := files.validate(now)
	if err != nil {
		return Verified{}, err
	}
	keys, err := s.Check(ctx, files[databaseName], true)
	if err != nil {
		return Verified{}, err
	}
	if keys.InstallationID != meta.InstallationID || len(keys.SigningSeed) != ed25519.SeedSize ||
		!bytes.Equal(ed25519.NewKeyFromSeed(keys.SigningSeed).Public().(ed25519.PublicKey), public) ||
		fingerprint([]byte(keys.Recipient)) != meta.RecipientFingerprint {
		return Verified{}, errors.New("SQLite Installation Backup identity does not match the signed metadata")
	}
	return Verified{Metadata: meta, ExpiredCertificates: expired, files: files}, nil
}

func readHeader(in io.Reader, trust Trust, release string) (Metadata, []byte, ed25519.PublicKey, error) {
	var prefix [len(magic) + 4 + ed25519.PublicKeySize + ed25519.SignatureSize + sha256.Size]byte
	if _, err := io.ReadFull(in, prefix[:]); err != nil || string(prefix[:len(magic)]) != magic {
		return Metadata{}, nil, nil, errors.New("not an Installation Backup or its header is truncated")
	}
	size := binary.BigEndian.Uint32(prefix[len(magic):])
	if size == 0 || size > maxMetadata {
		return Metadata{}, nil, nil, errors.New("invalid Installation Backup metadata size")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(in, raw); err != nil {
		return Metadata{}, nil, nil, errors.New("truncated Installation Backup metadata")
	}
	header := prefix[len(magic)+4:]
	public := ed25519.PublicKey(header[:ed25519.PublicKeySize])
	sig := header[ed25519.PublicKeySize : ed25519.PublicKeySize+ed25519.SignatureSize]
	digest := header[ed25519.PublicKeySize+ed25519.SignatureSize:]
	if !service.VerifyInstallationBackupSignature(trust.SigningFingerprint, public, signed(digest, raw), sig) {
		return Metadata{}, nil, nil, errors.New("Installation Backup signature does not match the trusted signing fingerprint; check the independent Recovery Kit and artifact")
	}
	var meta Metadata
	if err := json.Unmarshal(raw, &meta); err != nil || meta.CreatedAt.IsZero() || !validRelease(meta.Release) || meta.RecipientFingerprint == "" {
		return Metadata{}, nil, nil, errors.New("invalid signed Installation Backup metadata")
	}
	if meta.Format != format {
		return Metadata{}, nil, nil, errors.New("unsupported Installation Backup format; use a compatible Pantalan Release")
	}
	if trust.InstallationID == "" || meta.InstallationID != trust.InstallationID {
		return Metadata{}, nil, nil, errors.New("Installation Backup installation ID does not match the independent Recovery Kit")
	}
	if !validRelease(release) || (meta.Release == "(devel)") != (release == "(devel)") || semver.Compare(release, meta.Release) < 0 {
		return Metadata{}, nil, nil, errors.New("Installation Backup requires the originating Release or a newer compatible Release")
	}
	return meta, digest, public, nil
}

func decrypt(ctx context.Context, in io.Reader, key *age.X25519Identity, want []byte) (files, error) {
	digest := sha256.New()
	ciphertext := io.TeeReader(io.LimitReader(in, maxBytes+(64<<20)), digest)
	plaintext, err := age.Decrypt(ciphertext, key)
	if err != nil {
		return nil, errors.New("cannot authenticate encrypted Installation Backup; check for damage or truncation")
	}
	files, err := readArchive(ctx, tar.NewReader(plaintext))
	if err != nil {
		return nil, err
	}
	var extra [1]byte
	if n, err := io.ReadFull(plaintext, extra[:]); n != 0 || err != io.EOF || !bytes.Equal(digest.Sum(nil), want) {
		return nil, errors.New("Installation Backup payload is damaged, truncated or does not match its signature")
	}
	return files, nil
}

func validRelease(s string) bool    { return s == "(devel)" || semver.IsValid(s) }
func fingerprint(key []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(key)) }
func signed(digest, metadata []byte) []byte {
	b := make([]byte, 0, len(magic)+len(digest)+len(metadata))
	b = append(b, magic...)
	b = append(b, digest...)
	return append(b, metadata...)
}
