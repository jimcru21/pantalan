package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// listNodes lists the stored Nodes, each with its status and current
// host reading, read as the Node overview reads them.
func (h *handler) listNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := h.deps.Nodes.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := make([]NodeListItem, 0, len(nodes))
	for _, n := range nodes {
		item := NodeListItem{ID: n.ID, Role: n.Role, Hostname: h.deps.Hostname}
		// shortcut: only the App Node exists, read here; an added Node's readings come over its Node agent's link (#289).
		if n.Role == domain.NodeRoleApp {
			read := h.readNode(r.Context())
			item.Status = read.status()
			item.Host, item.HostError = read.hostInfo()
			if item.Host != nil {
				item.Hostname = item.Host.Hostname
			}
		}
		out = append(out, item)
	}
	h.writeJSON(w, http.StatusOK, out)
}

// removeNode is refused with a 409 for the Node Pantalan is installed on.
func (h *handler) removeNode(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Nodes.Remove(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
