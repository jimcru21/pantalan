package domain

// InstallationBackupKeys is the public status of the current recipient.
// An empty revision means no recipient has been set up.
type InstallationBackupKeys struct {
	InstallationID       string `json:"installation_id"`
	Recipient            string `json:"recipient"`
	RecipientFingerprint string `json:"recipient_fingerprint"`
	SigningFingerprint   string `json:"signing_fingerprint"`
	Revision             string `json:"revision"`
	Confirmed            bool   `json:"confirmed"`
}

// InstallationBackupKeyRecord never holds the private Recovery Key.
type InstallationBackupKeyRecord struct {
	InstallationID string
	Recipient      string
	Revision       string
	Confirmed      bool
	SigningSeed    []byte `json:"-"`
}
