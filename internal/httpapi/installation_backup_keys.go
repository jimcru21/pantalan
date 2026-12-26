package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

type GenerateRecoveryKitRequest struct {
	PreviousRevision string `json:"previous_revision"`
}

type ConfirmRecoveryKitRequest struct {
	Revision string `json:"revision"`
}

// GeneratedRecoveryKit is sent only in the response that creates the recipient.
type GeneratedRecoveryKit struct {
	Keys         domain.InstallationBackupKeys `json:"keys"`
	Instructions string                        `json:"instructions"`
	RecoveryKey  string                        `json:"recovery_key"`
}

func (h *handler) installationBackupKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.deps.InstallationBackupKeys.Status(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, keys)
}

func (h *handler) generateRecoveryKit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req GenerateRecoveryKitRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	kit, err := h.deps.InstallationBackupKeys.Generate(r.Context(), req.PreviousRevision)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, GeneratedRecoveryKit{Keys: kit.InstallationBackupKeys, Instructions: kit.Instructions, RecoveryKey: kit.RecoveryKey})
}

func (h *handler) confirmRecoveryKit(w http.ResponseWriter, r *http.Request) {
	var req ConfirmRecoveryKitRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.InstallationBackupKeys.Confirm(r.Context(), req.Revision); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
