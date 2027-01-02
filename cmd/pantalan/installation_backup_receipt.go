package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func issueInstallationBackupReceipt(ctx context.Context, inv invocation, state installationbackup.State, privatePath string) (domain.VerificationReceipt, error) {
	var receipt domain.VerificationReceipt
	body, err := readRecoveryInput(privatePath, "verifier private key")
	if err != nil {
		return receipt, err
	}
	private, err := parseVerifierPrivateKey(body)
	if err != nil {
		return receipt, err
	}
	digest := sha256.New()
	fingerprint := domain.InstallationBackupFingerprint(private.Public().(ed25519.PublicKey))
	verified, err := verifyInstallationBackup(ctx, inv, state, digest, fingerprint)
	if err != nil {
		return receipt, err
	}
	now := inv.world.now().UTC()
	if verified.CreatedAt.After(now) {
		return receipt, errors.New("the signed capture time is in the future; check the installation and verifier clocks")
	}
	receipt.Payload = domain.VerificationReceiptPayload{
		Version: 1, ArtifactDigest: fmt.Sprintf("sha256:%x", digest.Sum(nil)),
		InstallationID: verified.InstallationID, Release: verified.Release,
		RecipientFingerprint: verified.RecipientFingerprint, CapturedAt: verified.CreatedAt,
		VerifiedAt: now,
	}
	input, err := receipt.Payload.SigningBytes()
	if err != nil {
		return receipt, err
	}
	receipt.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, input))
	return receipt, nil
}

func parseVerifierPrivateKey(body string) (ed25519.PrivateKey, error) {
	body = strings.TrimSpace(body)
	block, rest := pem.Decode([]byte(body))
	invalid := errors.New("supply a separate Ed25519 verifier private key in PKCS#8 PRIVATE KEY PEM format")
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 || !strings.HasPrefix(body, "-----BEGIN PRIVATE KEY-----") {
		return nil, invalid
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	private, ok := key.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, invalid
	}
	return private, nil
}

func installationBackupVerificationCLI(ctx context.Context, inv invocation, out *json.Encoder) error {
	args := inv.args
	var publicKey string
	var receipt domain.VerificationReceipt
	if args[0] == "import-receipt" || args[0] == "set-verifier" {
		body, err := readRecoveryInput(args[1], "Verification receipt or verifier public key")
		if err != nil {
			return err
		}
		if args[0] == "import-receipt" {
			receipt, err = domain.ReadVerificationReceipt(strings.NewReader(body))
			if err != nil {
				return err
			}
		} else {
			publicKey = strings.TrimSpace(body)
			if publicKey == "" {
				return errors.New("verifier public key file is empty")
			}
		}
	}
	dataDir := config.DataDir(inv.getenv)
	if err := becomeDataDirOwner(dataDir); err != nil {
		return err
	}
	if err := installationstate.CheckNormalStartup(dataDir); err != nil {
		return err
	}
	store, err := sqlite.OpenCurrent(ctx, dataDir)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := checkNormalStore(ctx, store); err != nil {
		return err
	}
	verification := service.NewInstallationBackupVerificationService(store, nil, buildInfo().Version, inv.world.now)
	switch args[0] {
	case "import-receipt":
		status, err := verification.Import(ctx, receipt)
		if err != nil {
			return err
		}
		return out.Encode(status)
	case "set-verifier", "revoke-verifier":
		status, err := verification.Status(ctx)
		if err != nil {
			return err
		}
		status, err = verification.SetVerifier(ctx, status.VerifierRevision, publicKey)
		if err != nil {
			return err
		}
		return out.Encode(status)
	default:
		status, err := verification.Status(ctx)
		if err != nil {
			return err
		}
		if args[0] == "require-receipt" {
			if !status.Valid {
				return errors.New(status.Message)
			}
			return nil
		}
		return out.Encode(status)
	}
}
