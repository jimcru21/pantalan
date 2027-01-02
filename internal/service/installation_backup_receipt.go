package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrInstallationBackupVerificationChanged = fmt.Errorf("%w: verifier or Recovery Kit changed; reload and try again", domain.ErrConflict)

type InstallationBackupVerificationRecord struct {
	PublicKey []byte
	Revision  int
	Receipt   *domain.VerificationReceipt
	Keys      domain.InstallationBackupKeyRecord
}

type InstallationBackupVerificationService struct {
	store     InstallationBackupVerificationStore
	verifier  InstallationBackupVerifier
	release   string
	now       func() time.Time
	verifying sync.Mutex // one copy in memory at a time
}

// NewInstallationBackupVerificationService needs a verifier only for VerifyCopy.
func NewInstallationBackupVerificationService(store InstallationBackupVerificationStore, verifier InstallationBackupVerifier, release string, now func() time.Time) *InstallationBackupVerificationService {
	if now == nil {
		now = time.Now
	}
	return &InstallationBackupVerificationService{store: store, verifier: verifier, release: release, now: now}
}

// Status re-evaluates the persisted receipt. Acceptance at import is not durable eligibility.
func (s *InstallationBackupVerificationService) Status(ctx context.Context) (domain.InstallationBackupVerification, error) {
	record, err := s.store.InstallationBackupVerification(ctx)
	if err != nil {
		return domain.InstallationBackupVerification{}, err
	}
	return s.status(record), nil
}

func (s *InstallationBackupVerificationService) SetVerifier(ctx context.Context, previous int, publicPEM string) (domain.InstallationBackupVerification, error) {
	var public ed25519.PublicKey
	if publicPEM != "" {
		block, rest := pem.Decode([]byte(strings.TrimSpace(publicPEM)))
		invalid := domain.InvalidField("public_key", "Supply only the Ed25519 verifier public key in PUBLIC KEY PEM format; never provide a private key.")
		if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 || !strings.HasPrefix(strings.TrimSpace(publicPEM), "-----BEGIN PUBLIC KEY-----") {
			return domain.InstallationBackupVerification{}, invalid
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		var ok bool
		if public, ok = key.(ed25519.PublicKey); err != nil || !ok {
			return domain.InstallationBackupVerification{}, invalid
		}
	}
	record, err := s.store.InstallationBackupVerification(ctx)
	if err != nil {
		return domain.InstallationBackupVerification{}, err
	}
	if previous != record.Revision {
		return domain.InstallationBackupVerification{}, ErrInstallationBackupVerificationChanged
	}
	if installationSigningKey(public, record.Keys.SigningSeed) {
		return domain.InstallationBackupVerification{}, domain.InvalidField("public_key", "Use an independent verifier key, not the installation signing key.")
	}
	if bytes.Equal(public, record.PublicKey) {
		return s.status(record), nil
	}
	if err := s.store.ReplaceInstallationBackupVerifier(ctx, previous, record.Keys.Revision, []byte(public)); err != nil {
		return domain.InstallationBackupVerification{}, err
	}
	return s.Status(ctx)
}

func (s *InstallationBackupVerificationService) Import(ctx context.Context, receipt domain.VerificationReceipt) (domain.InstallationBackupVerification, error) {
	record, err := s.store.InstallationBackupVerification(ctx)
	if err != nil {
		return domain.InstallationBackupVerification{}, err
	}
	if len(record.PublicKey) == 0 {
		// Only VerifyCopy may record evidence that no verifier signed.
		return domain.InstallationBackupVerification{}, domain.InvalidField("receipt", "Register an independent verifier before importing its Verification receipt.")
	}
	record.Receipt = &receipt
	status := s.status(record)
	if !status.Valid {
		return domain.InstallationBackupVerification{}, domain.InvalidField("receipt", status.Message)
	}
	if err := s.store.SaveInstallationBackupReceipt(ctx, record.Revision, record.Keys.Revision, receipt); err != nil {
		return domain.InstallationBackupVerification{}, err
	}
	return status, nil
}

// VerifyCopy checks a copy and Recovery Kit the Admin supplied, and records
// the result without a signature. A registered verifier is the Admin's choice
// of stronger evidence, so this can't stand in for it.
func (s *InstallationBackupVerificationService) VerifyCopy(ctx context.Context, kit string, backup io.Reader) (domain.InstallationBackupVerification, error) {
	var none domain.InstallationBackupVerification
	if !s.verifying.TryLock() {
		return none, fmt.Errorf("%w: another Installation Backup is being verified", domain.ErrConflict)
	}
	defer s.verifying.Unlock()
	record, err := s.store.InstallationBackupVerification(ctx)
	if err != nil {
		return none, err
	}
	if len(record.PublicKey) != 0 {
		return none, fmt.Errorf("%w: an independent verifier is registered; import its receipt, or revoke it to verify here", domain.ErrConflict)
	}
	payload, err := s.verifier.VerifyCopy(ctx, kit, backup, s.release, s.now())
	if err != nil {
		return none, err
	}
	payload.VerifiedAt = s.now().UTC()
	record.Receipt = &domain.VerificationReceipt{Payload: payload}
	status := s.status(record)
	if !status.Valid {
		return none, domain.InvalidField("backup", status.Message)
	}
	if err := s.store.SaveInstallationBackupReceipt(ctx, record.Revision, record.Keys.Revision, *record.Receipt); err != nil {
		return none, err
	}
	return status, nil
}

func (s *InstallationBackupVerificationService) status(record InstallationBackupVerificationRecord) domain.InstallationBackupVerification {
	status := domain.InstallationBackupVerification{VerifierRevision: record.Revision}
	if len(record.PublicKey) != 0 {
		status.VerifierFingerprint = domain.InstallationBackupFingerprint(record.PublicKey)
	}
	if record.Receipt != nil {
		status.Receipt = &record.Receipt.Payload
	}
	status.Reason, status.Message = receiptBlocker(record, s.release, s.now())
	status.Valid = status.Reason == ""
	return status
}

func receiptBlocker(record InstallationBackupVerificationRecord, release string, now time.Time) (reason, message string) {
	// VerifyCopy's own evidence has no signature. Changing the verifier clears it.
	inDashboard := len(record.PublicKey) == 0 && record.Receipt != nil && record.Receipt.Signature == ""
	if !inDashboard && (len(record.PublicKey) != ed25519.PublicKeySize || installationSigningKey(record.PublicKey, record.Keys.SigningSeed)) {
		return "verifier_not_registered", "No verified Installation Backup. Verify a downloaded copy in Settings → System. Register an independent verifier instead to verify off the Node."
	}
	if record.Receipt == nil {
		return "receipt_missing", "Verify a retrieved Installation Backup off the Node and import its Verification receipt."
	}
	p := record.Receipt.Payload
	if p.Version != 1 || !validReceiptDigest(p.ArtifactDigest) || p.CapturedAt.IsZero() || p.VerifiedAt.IsZero() {
		return "invalid_receipt", "Use the complete Verification receipt JSON from a compatible Pantalan verifier."
	}
	if !inDashboard {
		input, err := p.SigningBytes()
		signature, sigErr := base64.StdEncoding.Strict().DecodeString(record.Receipt.Signature)
		if err != nil || sigErr != nil || !ed25519.Verify(record.PublicKey, input, signature) {
			return "untrusted_signature", "The Verification receipt signature does not match the current verifier. Verify the copy again with the registered verifier."
		}
	}
	if record.Keys.InstallationID == "" || p.InstallationID != record.Keys.InstallationID {
		return "installation_mismatch", "This Verification receipt is for a different installation. Verify a copy from this installation."
	}
	if p.Release != release {
		return "release_mismatch", "This Verification receipt is for a different Release. Capture and verify an Installation Backup from the installed Release."
	}
	if record.Keys.Recipient == "" || p.RecipientFingerprint != domain.InstallationBackupFingerprint([]byte(record.Keys.Recipient)) {
		return "recipient_mismatch", "This Verification receipt does not match the current Recovery Kit recipient. Capture and verify a new Installation Backup with the current Recovery Kit."
	}
	if p.CapturedAt.After(p.VerifiedAt) {
		return "capture_after_verification", "The capture time is after verification. Check both clocks, then capture and verify a new Installation Backup."
	}
	if p.CapturedAt.After(now) || p.VerifiedAt.After(now) {
		return "receipt_from_future", "The capture or verification is in the future. Check the installation and verifier clocks."
	}
	if now.Sub(p.CapturedAt) > 24*time.Hour || now.Sub(p.VerifiedAt) > 24*time.Hour {
		return "receipt_expired", "The capture or verification is more than 24 hours old. Capture and verify a new Installation Backup."
	}
	return "", ""
}

func installationSigningKey(public, seed []byte) bool {
	return len(seed) == ed25519.SeedSize && bytes.Equal(public, ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
}

func validReceiptDigest(digest string) bool {
	digest, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(digest) != 2*sha256.Size {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(digest))
	return err == nil
}
