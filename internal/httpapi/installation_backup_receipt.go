package httpapi

import (
	"io"
	"mime/multipart"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationbackup"
)

// SetInstallationBackupVerifierRequest replaces trust; an explicitly empty key revokes it.
type SetInstallationBackupVerifierRequest struct {
	PreviousRevision int     `json:"previous_revision"`
	PublicKey        *string `json:"public_key"`
}

func (h *handler) installationBackupVerification(w http.ResponseWriter, r *http.Request) {
	status, err := h.deps.BackupVerification.Status(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}

func (h *handler) setInstallationBackupVerifier(w http.ResponseWriter, r *http.Request) {
	var input SetInstallationBackupVerifierRequest
	if err := decodeJSON(w, r, &input); err != nil || input.PublicKey == nil {
		h.writeError(w, domain.InvalidField("public_key", "Send a verifier public key, or an explicitly empty public_key to revoke it."))
		return
	}
	status, err := h.deps.BackupVerification.SetVerifier(r.Context(), input.PreviousRevision, *input.PublicKey)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}

func (h *handler) importInstallationBackupReceipt(w http.ResponseWriter, r *http.Request) {
	receipt, err := domain.ReadVerificationReceipt(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		h.writeError(w, err)
		return
	}
	status, err := h.deps.BackupVerification.Import(r.Context(), receipt)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}

// verifyInstallationBackupCopy takes multipart parts in order: recovery_kit,
// then backup. The kit holds the Recovery Key, so neither part may be parsed
// in a way that spills to disk (ParseMultipartForm) or be logged.
func (h *handler) verifyInstallationBackupCopy(w http.ResponseWriter, r *http.Request) {
	const maxKit = 64 << 10
	r.Body = http.MaxBytesReader(w, r.Body, installationbackup.MaxArtifactBytes+2*maxKit)
	// An early answer over HTTP/1.1 would otherwise reset the browser's upload.
	defer io.Copy(io.Discard, r.Body)
	parts, err := r.MultipartReader()
	if err != nil {
		h.writeError(w, domain.InvalidField("recovery_kit", "Send the Recovery Kit and the Installation Backup as multipart form data."))
		return
	}
	part := func(name string) *multipart.Part {
		p, err := parts.NextPart()
		if err != nil || p.FormName() != name {
			return nil
		}
		return p
	}
	kitPart := part("recovery_kit")
	if kitPart == nil {
		h.writeError(w, domain.InvalidField("recovery_kit", "Choose your Recovery Kit file."))
		return
	}
	kit, err := io.ReadAll(io.LimitReader(kitPart, maxKit+1))
	if err != nil || len(kit) > maxKit {
		h.writeError(w, domain.InvalidField("recovery_kit", "This file is too large to be a Recovery Kit."))
		return
	}
	backup := part("backup")
	if backup == nil {
		h.writeError(w, domain.InvalidField("backup", "Choose the Installation Backup file you downloaded."))
		return
	}
	status, err := h.deps.BackupVerification.VerifyCopy(r.Context(), string(kit), backup)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}
