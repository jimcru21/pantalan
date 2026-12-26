package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
)

type InstallationBackupKeyService struct {
	store        InstallationBackupKeyStore
	destinations BackupDestinations
}

func NewInstallationBackupKeyService(store InstallationBackupKeyStore, destinations BackupDestinations) *InstallationBackupKeyService {
	return &InstallationBackupKeyService{store: store, destinations: destinations}
}

func (s *InstallationBackupKeyService) Status(ctx context.Context) (domain.InstallationBackupKeys, error) {
	keys, err := s.store.InstallationBackupKeyRecord(ctx)
	if err != nil || keys.Revision == "" {
		return domain.InstallationBackupKeys{}, err
	}
	return backupKeyStatus(keys), nil
}

// RecoveryKit is returned at setup, never stored. An external recipient has no RecoveryKey here.
type RecoveryKit struct {
	domain.InstallationBackupKeys
	Instructions string `json:"instructions"`
	RecoveryKey  string `json:"recovery_key,omitempty"`
}

func (s *InstallationBackupKeyService) Generate(ctx context.Context, previous string) (RecoveryKit, error) {
	key, err := age.GenerateX25519Identity()
	if err != nil {
		return RecoveryKit{}, err
	}
	kit, err := s.replace(ctx, previous, key.Recipient().String())
	if err == nil {
		kit.RecoveryKey = key.String()
	}
	return kit, err
}

func (s *InstallationBackupKeyService) SetExternal(ctx context.Context, previous, publicKey string) (RecoveryKit, error) {
	invalid := domain.InvalidField("recipient", "Supply a valid age public recipient (age1…), not a private Recovery Key.")
	recipient, err := age.ParseX25519Recipient(strings.TrimSpace(publicKey))
	if err != nil {
		return RecoveryKit{}, invalid
	}
	// Parsing checks encoding; wrapping also rejects unusable X25519 public keys.
	writer, err := age.Encrypt(io.Discard, recipient)
	if err != nil {
		return RecoveryKit{}, invalid
	}
	if err := writer.Close(); err != nil {
		return RecoveryKit{}, invalid
	}
	return s.replace(ctx, previous, recipient.String())
}

func (s *InstallationBackupKeyService) replace(ctx context.Context, previous, recipient string) (RecoveryKit, error) {
	keys, err := s.store.InstallationBackupKeyRecord(ctx)
	if err != nil {
		return RecoveryKit{}, err
	}
	if keys.Revision != previous {
		return RecoveryKit{}, fmt.Errorf("%w: the recipient changed; reload and try again", domain.ErrConflict)
	}
	if keys.Recipient == recipient {
		return RecoveryKit{}, fmt.Errorf("%w: this recipient is already configured", domain.ErrConflict)
	}
	location, err := s.storageInstructions(ctx)
	if err != nil {
		return RecoveryKit{}, err
	}
	if previous == "" {
		_, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			return RecoveryKit{}, err
		}
		keys.InstallationID = domain.NewID()
		keys.SigningSeed = private.Seed()
	}
	keys.Recipient, keys.Revision, keys.Confirmed = recipient, domain.NewID(), false
	if err := s.store.ReplaceInstallationBackupRecipient(ctx, previous, keys); err != nil {
		return RecoveryKit{}, err
	}
	return RecoveryKit{InstallationBackupKeys: backupKeyStatus(keys), Instructions: location + "\n\n" + recoveryInstructions}, nil
}

func (s *InstallationBackupKeyService) Confirm(ctx context.Context, revision string) error {
	if revision == "" {
		return domain.InvalidField("revision", "Supply the revision of the Recovery Kit you saved.")
	}
	return s.store.ConfirmInstallationBackupRecipient(ctx, revision)
}

func (s *InstallationBackupKeyService) storageInstructions(ctx context.Context) (string, error) {
	config, err := s.destinations.BackupDestination(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return "No S3 destination is configured. Keep any local Installation Backup in a separate off-Node location; record where you stored it.", nil
	}
	if err != nil {
		return "", err
	}
	d := config.Destination
	return fmt.Sprintf("Configured S3 destination: bucket %s, endpoint %s, region %s. Retrieve the Installation Backup from this bucket using your provider account or separately stored access credentials.", d.Bucket, d.Endpoint, d.Region), nil
}

const recoveryInstructions = `Keep this kit and the matching Recovery Key offline, separate from Pantalan and the backup destination. If you supplied a public recipient, keep the corresponding private key you already hold; Pantalan does not have it. Store destination access separately. Confirm safekeeping before scheduling Installation Backups.

To recover, retrieve the encrypted copy and the kit for its recipient fingerprint. Use a clean supported Node running the same or a newer compatible Pantalan Release. Use that Release's CLI recovery procedure to verify the copy against this kit's installation ID and signing fingerprint and decrypt with the matching Recovery Key before restoring. Never restore over a running installation. Fence the original Node before activating the replacement. This Release does not provide artifact capture or restore through this setup flow.

After replacing a key, take a fresh Installation Backup once that feature is available. Older copies still require their old Recovery Keys. If both the installation and the matching Recovery Key are lost, the backup cannot be recovered. Pantalan cannot recover your key.`

func backupKeyStatus(keys domain.InstallationBackupKeyRecord) domain.InstallationBackupKeys {
	public := ed25519.NewKeyFromSeed(keys.SigningSeed).Public().(ed25519.PublicKey)
	return domain.InstallationBackupKeys{
		InstallationID: keys.InstallationID, Recipient: keys.Recipient, Revision: keys.Revision, Confirmed: keys.Confirmed,
		RecipientFingerprint: backupKeyFingerprint([]byte(keys.Recipient)), SigningFingerprint: backupKeyFingerprint(public),
	}
}

func backupKeyFingerprint(key []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(key)) }

// Sign signs the supplied Installation Backup manifest bytes, not a caller's arbitrary digest.
func (s *InstallationBackupKeyService) Sign(ctx context.Context, manifest []byte) (ed25519.PublicKey, []byte, error) {
	keys, err := s.store.InstallationBackupKeyRecord(ctx)
	if err != nil {
		return nil, nil, err
	}
	if keys.Revision == "" {
		return nil, nil, domain.ErrNotFound
	}
	signer := ed25519.NewKeyFromSeed(keys.SigningSeed)
	return signer.Public().(ed25519.PublicKey), ed25519.Sign(signer, manifest), nil
}

// VerifyInstallationBackupSignature checks against the independently trusted kit fingerprint.
func VerifyInstallationBackupSignature(trustedFingerprint string, public ed25519.PublicKey, manifest, signature []byte) bool {
	return len(public) == ed25519.PublicKeySize && backupKeyFingerprint(public) == trustedFingerprint && ed25519.Verify(public, manifest, signature)
}
