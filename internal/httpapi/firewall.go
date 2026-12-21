package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// nodeFirewall reads a Node's Firewall from the Node, each time.
func (h *handler) nodeFirewall(w http.ResponseWriter, r *http.Request) {
	fw, err := h.deps.Security.ReadFirewall(r.Context(), r.PathValue("id"))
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

// turnFirewall waits for the switch to finish, including installing ufw.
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
	turn := h.deps.Security.TurnFirewallOff
	if *req.On {
		turn = h.deps.Security.TurnFirewallOn
	}
	if err := turn(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) changeDockerProtection(w http.ResponseWriter, r *http.Request) {
	var req domain.DockerProtectionChange
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Security.ChangeDockerProtection(r.Context(), r.PathValue("id"), req); err != nil {
		h.writeError(w, err)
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
	if err := h.deps.Security.OpenPort(r.Context(), r.PathValue("id"), req); err != nil {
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
	if err := h.deps.Security.EditRule(r.Context(), r.PathValue("id"), r.PathValue("rule"), req); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// closeRule deletes a rule from a Node's Firewall.
func (h *handler) closeRule(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Security.CloseRule(r.Context(), r.PathValue("id"), r.PathValue("rule")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
