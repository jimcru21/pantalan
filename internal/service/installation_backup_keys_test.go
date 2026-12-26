package service_test

import (
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestInstallationBackupSignatureTrustIsIndependentOfRecipient(t *testing.T) {
	newKeys := func() *service.InstallationBackupKeyService {
		store, err := sqlite.Open(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return service.NewInstallationBackupKeyService(store, store)
	}
	ctx := t.Context()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	a, b := newKeys(), newKeys()
	aKit, err := a.SetExternal(ctx, "", identity.Recipient().String())
	if err != nil {
		t.Fatal(err)
	}
	bKit, err := b.SetExternal(ctx, "", identity.Recipient().String())
	if err != nil {
		t.Fatal(err)
	}
	if aKit.InstallationID == bKit.InstallationID || aKit.SigningFingerprint == bKit.SigningFingerprint || aKit.RecipientFingerprint != bKit.RecipientFingerprint {
		t.Fatal("trust depends on the recipient rather than the installation")
	}
	manifest := []byte("fixture manifest")
	public, signature, err := b.Sign(ctx, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !domain.VerifyInstallationBackupSignature(bKit.SigningFingerprint, public, manifest, signature) {
		t.Fatal("own installation signature rejected")
	}
	if domain.VerifyInstallationBackupSignature(aKit.SigningFingerprint, public, manifest, signature) {
		t.Fatal("foreign installation signature accepted")
	}
	if domain.VerifyInstallationBackupSignature(bKit.SigningFingerprint, public, []byte("altered manifest"), signature) {
		t.Fatal("modified manifest accepted")
	}
}
