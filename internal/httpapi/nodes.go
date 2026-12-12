package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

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
		item, _ := h.nodeItem(r.Context(), n)
		out = append(out, item)
	}
	h.writeJSON(w, http.StatusOK, out)
}

// getNode reads one Node as the Nodes list has it, with its Docker
// version.
func (h *handler) getNode(w http.ResponseWriter, r *http.Request) {
	n, err := h.deps.Nodes.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	item, dockerVersion := h.nodeItem(r.Context(), n)
	out := NodeDetail{NodeListItem: item, DockerVersion: dockerVersion}
	// shortcut: setup doesn't store the address the Admin typed yet; #286 stores it and fills out.Address here.
	if n.Role != domain.NodeRoleApp && h.deps.Nodes.Connected(n.ID) {
		ctx, cancel := context.WithTimeout(r.Context(), nodeReadTimeout)
		defer cancel()
		if read, err := h.deps.Nodes.Read(ctx, n.ID); err == nil {
			out.DockerVersion = read.DockerVersion
		} else {
			h.deps.Log.Warn("read a Node", "node", n.ID, "err", err)
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}

// nodeReadTimeout bounds a read of an added Node through its Node agent,
// so a slow link can't hang a Dashboard request.
const nodeReadTimeout = 5 * time.Second

// nodeItem is n with its status and current host reading, and the first
// Node's Docker version, read as the Node overview reads them.
func (h *handler) nodeItem(ctx context.Context, n domain.Node) (_ NodeListItem, dockerVersion string) {
	item := NodeListItem{ID: n.ID, Role: n.Role, Hostname: n.Hostname}
	// shortcut: an added Node shows only whether it is connected; its readings come over its Node agent's link (#289).
	switch {
	case n.Role != domain.NodeRoleApp && h.deps.Nodes.Connected(n.ID):
		item.Status = NodeStatus{Level: StatusOK, Reasons: []string{"Ready"}}
	case n.Role != domain.NodeRoleApp:
		item.Status = NodeStatus{Level: StatusUnreachable, Reasons: []string{"Its Node agent isn't connected"}}
	default:
		item.Hostname = h.deps.Hostname
		read := h.readNode(ctx)
		item.Status = read.status()
		item.Host, item.HostError = read.hostInfo()
		if item.Host != nil {
			item.Hostname = item.Host.Hostname
		}
		dockerVersion = read.docker.Info.ServerVersion
	}
	return item, dockerVersion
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
