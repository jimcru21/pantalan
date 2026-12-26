package domain

import (
	"fmt"
	"io"
	"strings"

	"filippo.io/age"
)

var ErrInstallationBackupRecipientChanged = fmt.Errorf("%w: the recipient changed; reload and try again", ErrConflict)

// InstallationBackupRecipient validates and normalizes an external age public key.
func InstallationBackupRecipient(input string) (string, error) {
	invalid := InvalidField("recipient", "Supply a valid age public recipient (age1…), not a private Recovery Key.")
	recipient, err := age.ParseX25519Recipient(strings.TrimSpace(input))
	if err != nil {
		return "", invalid
	}
	// Parsing checks encoding; wrapping also rejects unusable X25519 public keys.
	writer, err := age.Encrypt(io.Discard, recipient)
	if err != nil {
		return "", invalid
	}
	if err := writer.Close(); err != nil {
		return "", invalid
	}
	return recipient.String(), nil
}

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
