package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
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
	if n.Role != domain.NodeRoleApp {
		item.Address = n.Address
	}
	// shortcut: an added Node shows only whether it is connected; its readings come over its Node agent's link (#289).
	switch {
	case n.State == domain.NodeSettingUp:
		item.Status = NodeStatus{Level: StatusOff, Reasons: []string{"Setting up"}}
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

// newNode is what the Add Build Node form starts from.
func (h *handler) newNode(w http.ResponseWriter, r *http.Request) {
	key, err := h.deps.NodeSetup.PublicKey(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := NewBuildNode{PublicKey: key}
	if h.deps.PublicIP != nil {
		if ip := h.deps.PublicIP.IP(); ip != "" {
			out.AgentAddress = net.JoinHostPort(ip, h.deps.DashboardPort)
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}

// addNode starts setting a Build Node up, and answers before it ends.
func (h *handler) addNode(w http.ResponseWriter, r *http.Request) {
	var req AddBuildNode
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	n, err := h.deps.NodeSetup.Add(r.Context(), service.BuildNodeRequest{Host: req.Host, SSHPort: req.SSHPort, SSHUser: req.SSHUser, AgentAddress: req.AgentAddress})
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, n)
}

// streamNodeSetup streams a Node's setup log as a Deployment Log streams,
// then "done" with NodeSetupReady or NodeSetupFailed.
func (h *handler) streamNodeSetup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	open := func(context.Context) (*os.File, error) { return h.deps.NodeSetup.OpenLog(id) }
	f, err := open(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.closeLog(f)
	resume, err := lastEventOffset(r)
	if err != nil {
		h.writeError(w, err)
		return
	}
	ctx, cancel := h.streamContext(r)
	defer cancel()
	es, err := openEventStream(w)
	if err != nil {
		return
	}
	tail := &logTail{}
	defer func() {
		if tail.f != nil {
			h.closeLog(tail.f)
		}
	}()
	poll := time.NewTicker(logPoll)
	defer poll.Stop()
	for {
		// The setup closes its log before it stops running.
		finished := !h.deps.NodeSetup.Running(id)
		if err := h.sendNewOutput(ctx, es, tail, open, resume, finished); err != nil {
			if ctx.Err() == nil {
				h.deps.Log.Warn("stream a setup log", "node", id, "err", err)
			}
			return
		}
		if finished {
			ready, err := h.deps.NodeSetup.Ready(ctx, id)
			if err != nil {
				h.deps.Log.Warn("stream a setup log", "node", id, "err", err)
				return
			}
			end := NodeSetupFailed
			if ready {
				end = NodeSetupReady
			}
			_ = es.send(StreamDone, "", string(end))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
	}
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
