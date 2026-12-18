package httpapi

import "net/http"

// nodeFirewall reads a Node's Firewall from the Node, each time.
func (h *handler) nodeFirewall(w http.ResponseWriter, r *http.Request) {
	fw, err := h.deps.Firewalls.Read(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, fw)
}
