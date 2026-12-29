package domain

import (
	"encoding/json"
	"io"
	"time"
)

// VerificationReceiptPayload is the public evidence signed by the independent verifier.
type VerificationReceiptPayload struct {
	Version              int       `json:"version"`
	ArtifactDigest       string    `json:"artifact_digest"`
	InstallationID       string    `json:"installation_id"`
	Release              string    `json:"release"`
	RecipientFingerprint string    `json:"recipient_fingerprint"`
	CapturedAt           time.Time `json:"captured_at"`
	VerifiedAt           time.Time `json:"verified_at"`
}

// SigningBytes separates receipts from every other use of an Ed25519 key.
func (p VerificationReceiptPayload) SigningBytes() ([]byte, error) {
	p.CapturedAt = p.CapturedAt.UTC()
	p.VerifiedAt = p.VerifiedAt.UTC()
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return append([]byte("pantalan:installation-backup-verification:v1\x00"), b...), nil
}

// VerificationReceipt is the versioned off-Node evidence. Signature is base64 Ed25519.
type VerificationReceipt struct {
	Payload   VerificationReceiptPayload `json:"payload"`
	Signature string                     `json:"signature"`
}

func ReadVerificationReceipt(r io.Reader) (VerificationReceipt, error) {
	var receipt VerificationReceipt
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return VerificationReceipt{}, InvalidField("receipt", "Supply the complete Verification receipt JSON, not the Recovery Kit or a key file.")
	}
	return receipt, nil
}

// InstallationBackupVerification is evaluated against current trust and time on every read.
type InstallationBackupVerification struct {
	VerifierRevision    int                         `json:"verifier_revision"`
	VerifierFingerprint string                      `json:"verifier_fingerprint,omitempty"`
	Receipt             *VerificationReceiptPayload `json:"receipt,omitempty"`
	Valid               bool                        `json:"valid"`
	Reason              string                      `json:"reason,omitempty"`
	Message             string                      `json:"message,omitempty"`
}
