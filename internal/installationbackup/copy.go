package installationbackup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// MaxArtifactBytes bounds an encrypted artifact, its header included.
const MaxArtifactBytes = maxBytes + (64 << 20) + (64 << 10)

// VerifyAll is Verify for evidence about a whole file: it writes every byte
// to digest and refuses a file with anything after the artifact.
func (s State) VerifyAll(ctx context.Context, in io.Reader, digest io.Writer, trust domain.InstallationBackupTrust, release string, now time.Time) (Verified, error) {
	verified, err := s.Verify(ctx, io.TeeReader(in, digest), trust, release, now)
	if err != nil {
		return Verified{}, err
	}
	// Verify limits encrypted input; the digest must cover the entire file.
	var extra [1]byte
	if _, err := io.ReadFull(in, extra[:]); err != io.EOF {
		return Verified{}, errors.New("Installation Backup has unread or trailing bytes")
	}
	return verified, nil
}

// VerifyCopy checks a copy the Admin supplied with its Recovery Kit. Both
// stay in memory. Its errors name the file to correct and never quote it.
func (s State) VerifyCopy(ctx context.Context, kit string, backup io.Reader, release string, now time.Time) (domain.VerificationReceiptPayload, error) {
	var payload domain.VerificationReceiptPayload
	trust, err := ParseRecoveryKit(kit)
	if err != nil {
		return payload, domain.InvalidField("recovery_kit", "This is not a complete Recovery Kit. Choose the pantalan-recovery file you downloaded from Settings.")
	}
	if trust.RecoveryKey == "" {
		return payload, domain.InvalidField("recovery_kit", "This Recovery Kit has no Recovery Key. If you keep your own key, verify the copy off the Node with an independent verifier.")
	}
	digest := sha256.New()
	verified, err := s.VerifyAll(ctx, backup, digest, trust, release, now)
	if ctx.Err() != nil {
		return payload, ctx.Err()
	}
	if errors.Is(err, errWrongRecoveryKey) {
		return payload, domain.InvalidField("recovery_kit", "This Recovery Kit is for a different Installation Backup. Choose the kit that was current when you created this copy.")
	}
	if err != nil {
		return payload, domain.InvalidField("backup", "Could not verify this copy: "+err.Error()+".")
	}
	return domain.VerificationReceiptPayload{
		Version: 1, ArtifactDigest: fmt.Sprintf("sha256:%x", digest.Sum(nil)),
		InstallationID: verified.InstallationID, Release: verified.Release,
		RecipientFingerprint: verified.RecipientFingerprint, CapturedAt: verified.CreatedAt,
	}, nil
}

// ParseRecoveryKit reads the Dashboard's text kit or the key-management JSON.
func ParseRecoveryKit(body string) (domain.InstallationBackupTrust, error) {
	var trust domain.InstallationBackupTrust
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		// The key-management CLI emits JSON for an external recipient.
		var kit struct {
			InstallationID     string `json:"installation_id"`
			SigningFingerprint string `json:"signing_fingerprint"`
			RecoveryKey        string `json:"recovery_key"`
		}
		if err := json.Unmarshal([]byte(body), &kit); err != nil {
			return trust, errors.New("invalid Recovery Kit JSON")
		}
		trust = domain.InstallationBackupTrust{InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint, RecoveryKey: kit.RecoveryKey}
	} else {
		// The Dashboard downloads an age-compatible key with trusted metadata in comments.
		for line := range strings.SplitSeq(body, "\n") {
			if id, ok := strings.CutPrefix(line, "# Installation ID: "); ok {
				trust.InstallationID = strings.TrimSpace(id)
			}
			if fingerprint, ok := strings.CutPrefix(line, "# Trusted signing fingerprint: "); ok {
				trust.SigningFingerprint = strings.TrimSpace(fingerprint)
			}
		}
		key, err := ReadAgeKey(body)
		if err != nil {
			return trust, err
		}
		trust.RecoveryKey = key
	}
	if trust.InstallationID == "" || trust.SigningFingerprint == "" {
		return trust, errors.New("Recovery Kit must provide the independent installation ID and trusted signing fingerprint")
	}
	return trust, nil
}

// ReadAgeKey returns the only key in an age key file, or "" when it has none.
func ReadAgeKey(body string) (string, error) {
	key := ""
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key != "" {
			return "", errors.New("Recovery Key file must contain one age private key")
		}
		key = line
	}
	return key, nil
}
