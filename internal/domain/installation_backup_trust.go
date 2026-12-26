package domain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
)

// InstallationBackupTrust comes from an independent Recovery Kit, never the artifact.
// The age X25519 Recovery Key is operation-local and never included in a report.
type InstallationBackupTrust struct {
	InstallationID     string
	SigningFingerprint string
	RecoveryKey        string `json:"-"`
}

// InstallationBackupFingerprint identifies a signing key or age recipient in a Recovery Kit.
func InstallationBackupFingerprint(key []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(key))
}

// VerifyInstallationBackupSignature checks against the independently trusted kit fingerprint.
func VerifyInstallationBackupSignature(trustedFingerprint string, public ed25519.PublicKey, manifest, signature []byte) bool {
	return len(public) == ed25519.PublicKeySize && InstallationBackupFingerprint(public) == trustedFingerprint && ed25519.Verify(public, manifest, signature)
}
