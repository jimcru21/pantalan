package httpapi

import "net/http"

func (h *handler) listSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.deps.NodeSetup.SSHKeys(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, keys)
}

func (h *handler) saveSSHKey(w http.ResponseWriter, r *http.Request) {
	var req SaveSSHKey
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	k, err := h.deps.NodeSetup.SaveSSHKey(r.Context(), req.Name, []byte(req.PrivateKey))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, k)
}

func (h *handler) deleteSSHKey(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.NodeSetup.DeleteSSHKey(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
