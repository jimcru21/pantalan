package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// nodeFirewall reads a Node's Firewall from the Node, each time.
func (h *handler) nodeFirewall(w http.ResponseWriter, r *http.Request) {
	fw, err := h.deps.Firewalls.Read(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, fw)
}

// openPort adds a simple rule to a Node's Firewall.
func (h *handler) openPort(w http.ResponseWriter, r *http.Request) {
	var req domain.PortRule
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Firewalls.OpenPort(r.Context(), r.PathValue("id"), req); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// editRule makes a rule of a Node's Firewall into the simple one given.
func (h *handler) editRule(w http.ResponseWriter, r *http.Request) {
	var req domain.PortRule
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Firewalls.EditRule(r.Context(), r.PathValue("id"), r.PathValue("rule"), req); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// closeRule deletes a rule from a Node's Firewall.
func (h *handler) closeRule(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Firewalls.CloseRule(r.Context(), r.PathValue("id"), r.PathValue("rule")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
