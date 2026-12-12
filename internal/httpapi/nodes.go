package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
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
		item := NodeListItem{ID: n.ID, Role: n.Role, Hostname: n.Hostname}
		// shortcut: only the App Node exists, read here; an added Node's readings come over its Node agent's link (#289).
		switch {
		case n.Role != domain.NodeRoleApp && h.deps.Nodes.Connected(n.ID):
			item.Status = NodeStatus{Level: StatusOK, Reasons: []string{"Ready"}}
		case n.Role != domain.NodeRoleApp:
			item.Status = NodeStatus{Level: StatusUnreachable, Reasons: []string{"Its Node agent isn't connected"}}
		default:
			item.Hostname = h.deps.Hostname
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

// nodeAgent takes a Node agent's connection over as its Node's link. It
// takes only a Node's secret, never the Admin Token or a session.
func (h *handler) nodeAgent(w http.ResponseWriter, r *http.Request) {
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	node, err := h.deps.Nodes.Authenticate(r.Context(), secret)
	if errors.Is(err, domain.ErrNotFound) {
		unauthorized(w)
		return
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	link, err := nodelink.Upgrade(w, r)
	if err != nil {
		h.deps.Log.Warn("a Node agent's link failed", "node", node.ID, "err", err)
		return
	}
	if err := h.deps.Nodes.Connect(r.Context(), node.ID, r.Header.Get(nodelink.HostnameHeader), link); err != nil {
		h.deps.Log.Error("connect a Node agent", "node", node.ID, "err", err)
		link.Close()
		return
	}
	go func() {
		select {
		case <-link.Done():
		case <-h.deps.Stopping:
			link.Close() // the Node agent connects to the next run
		}
	}()
}
