package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

func (h *handler) nodeSSHProtection(action domain.SSHProtectionAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// requireCredential already verified a same-origin session when there is no Authorization header.
		if action != domain.SSHProtectionRead && r.Header.Get("Authorization") != "" {
			unauthorized(w)
			return
		}
		status, err := h.deps.Nodes.SSHProtection(r.Context(), r.PathValue("id"), h.deps.SSHProtection, action)
		if err != nil {
			h.writeError(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, status)
	}
}
