package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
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
