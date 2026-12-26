package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/service"
)

func (h *handler) reenrollNode(w http.ResponseWriter, r *http.Request) {
	if h.deps.Recovery == nil {
		http.NotFound(w, r)
		return
	}
	var input ReenrollNodeRequest
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	ctx := r.Context()
	err := h.deps.Recovery.AfterActivation(ctx, func() error {
		req := service.NodeRequest{SSHKeyID: input.SSHKeyID, PrivateKey: []byte(input.PrivateKey)}
		req.AgentAddress = input.AgentAddress
		return h.deps.NodeSetup.Reenroll(ctx, r.PathValue("id"), input.HostKey, req)
	})
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
