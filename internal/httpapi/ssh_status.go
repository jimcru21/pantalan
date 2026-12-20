package httpapi

import "net/http"

func (h *handler) nodeSSHStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.deps.Nodes.SSHStatus(r.Context(), r.PathValue("id"), h.deps.SSHStatus)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}
