package domain

// InstallationBackupTrust comes from an independent Recovery Kit, never the artifact.
// The age X25519 Recovery Key is operation-local and never included in a report.
type InstallationBackupTrust struct {
	InstallationID     string
	SigningFingerprint string
	RecoveryKey        string `json:"-"`
}
