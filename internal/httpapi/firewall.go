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

// FirewallSwitch is the body of PUT /api/v1/nodes/{id}/firewall.
type FirewallSwitch struct {
	On *bool `json:"on" tstype:"boolean,required"`
}

// turnFirewall turns a Node's Firewall on or off. Turning it on may take
// minutes, so it is answered, with what was asked, once that has begun.
func (h *handler) turnFirewall(w http.ResponseWriter, r *http.Request) {
	var req FirewallSwitch
	err := decodeJSON(w, r, &req)
	if err == nil && req.On == nil {
		err = domain.InvalidField("on", "on must be true or false")
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	turn := h.deps.Firewalls.TurnOff
	if *req.On {
		turn = h.deps.Firewalls.TurnOn
	}
	if err := turn(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	if *req.On {
		h.writeJSON(w, http.StatusAccepted, req)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
