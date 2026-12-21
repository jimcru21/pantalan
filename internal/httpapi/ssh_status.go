package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func (h *handler) nodeSSHStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.deps.Nodes.SSHStatus(r.Context(), r.PathValue("id"), h.deps.SSHStatus)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}

func (h *handler) changeNodeSSH(action domain.SSHChangeAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// requireCredential already checked the cookie and origin if no token was sent.
		if r.Header.Get("Authorization") != "" {
			unauthorized(w)
			return
		}
		var req service.SSHChangeRequest
		if err := decodeJSON(w, r, &req); err != nil {
			h.writeError(w, err)
			return
		}
		req.Action = action
		if err := h.deps.Nodes.ChangeSSH(r.Context(), r.PathValue("id"), h.deps.SSHStatus, req); err != nil {
			h.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
