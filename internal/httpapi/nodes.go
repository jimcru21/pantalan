package httpapi

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/poll"
	"github.com/pantalan/pantalan/internal/service"
)

// listNodes lists the stored Nodes, each with its status and current
// host reading, read as the Node overview reads them.
func (h *handler) listNodes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	nodes, err := h.deps.Nodes.List(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := make([]NodeListItem, len(nodes))
	poll.For(ctx, len(nodes), func(i int) {
		out[i], _ = h.nodeItem(ctx, nodes[i])
	})
	if ctx.Err() == nil {
		h.writeJSON(w, http.StatusOK, out)
	}
}

func (h *handler) imageCleanup(w http.ResponseWriter, r *http.Request) {
	state, err := h.deps.ImageCleanup.State(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, state)
}

func (h *handler) setImageCleanup(w http.ResponseWriter, r *http.Request) {
	var req SetImageCleanup
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if req.Enabled == nil {
		h.writeError(w, domain.InvalidField("enabled", "choose whether to enable automatic cleanup"))
		return
	}
	if err := h.deps.ImageCleanup.SetEnabled(r.Context(), *req.Enabled); err != nil {
		h.writeError(w, err)
		return
	}
	h.imageCleanup(w, r)
}

func (h *handler) localImages(w http.ResponseWriter, r *http.Request) {
	inventory, err := h.deps.ImageCleanup.LocalImages(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, inventory)
}

func (h *handler) deleteLocalImage(w http.ResponseWriter, r *http.Request) {
	var req DeleteLocalImage
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	err := h.deps.ImageCleanup.DeleteLocalImage(r.Context(), r.PathValue("id"), r.PathValue("image"), req.Tags, req.AllowRollbackLoss)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, service.ErrLocalImageDocker) && !errors.Is(err, domain.ErrConflict):
		h.writeJSON(w, http.StatusBadGateway, ErrorResponse{Error: err.Error()})
	default:
		h.writeError(w, err)
	}
}

// getNode reads one Node as the Nodes list has it, with its Docker version.
func (h *handler) getNode(w http.ResponseWriter, r *http.Request) {
	h.writeNode(w, r, http.StatusOK)
}

func (h *handler) nodeCapacity(w http.ResponseWriter, r *http.Request) {
	c, err := h.deps.Databases.CapacityOnNode(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, c)
}

// setNodePublicIP sets an added App Node's Public IP, and answers with
// the Node as GET /api/v1/nodes/{id} does.
func (h *handler) setNodePublicIP(w http.ResponseWriter, r *http.Request) {
	var req SetNodePublicIP
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if _, err := h.deps.Nodes.SetPublicIP(r.Context(), r.PathValue("id"), req.PublicIP); err != nil {
		h.writeError(w, err)
		return
	}
	h.writeNode(w, r, http.StatusOK)
}

// refreshNode starts a Node refresh of the Build Node and answers 202
// with the Node, before it ends; 409, saying why, for any other Node, or
// one not ready or whose Node agent isn't connected.
func (h *handler) refreshNode(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Nodes.Refresh(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	h.writeNode(w, r, http.StatusAccepted)
}

// writeNode answers with Node {id} as GET /api/v1/nodes/{id} does.
func (h *handler) writeNode(w http.ResponseWriter, r *http.Request, status int) {
	id := r.PathValue("id")
	refreshing := h.deps.Nodes.Refreshing(id) // first: a refresh records its outcome before it ends
	n, err := h.deps.Nodes.Get(r.Context(), id)
	if err != nil {
		h.writeError(w, err)
		return
	}
	item, dockerVersion := h.nodeItem(r.Context(), n)
	h.writeJSON(w, status, NodeDetail{
		NodeListItem: item, DockerVersion: cmp.Or(dockerVersion, n.DockerVersion), SSHPort: n.SSHPort, SSHUser: n.SSHUser, AgentAddress: n.AgentAddress,
		RefreshedAt: n.RefreshedAt, RefreshError: n.RefreshError, Refreshing: refreshing, PublicIPOverride: n.PublicIPOverride,
	})
}

// nodeItem is n with its status, current host reading and Docker
// version: the first Node's read as the Node overview reads them, an
// added Node's through its Node agent.
func (h *handler) nodeItem(ctx context.Context, n domain.Node) (_ NodeListItem, dockerVersion string) {
	item := NodeListItem{ID: n.ID, Role: n.Role, Name: n.Name, Hostname: n.Hostname, CanPlaceApp: h.deps.Nodes.CanPlaceApp(n)}
	switch {
	case n.Added():
		item.Address = n.Address
		st, read := h.deps.Nodes.Status(ctx, n)
		if n.Role == domain.NodeRoleApp {
			item.PublicIP = cmp.Or(n.PublicIPOverride, read.PublicIP)
		}
		item.Status = nodeStatus(st)
		item.Host, item.HostError = addedHostInfo(n, read)
		dockerVersion = read.DockerVersion
	default:
		item.Hostname = h.deps.Hostname
		if h.deps.PublicIP != nil {
			item.PublicIP = h.deps.PublicIP.IP()
		}
		read := h.readNode(ctx, freshDockerSummary)
		item.Status = read.status()
		item.Host, item.HostError = read.hostInfo()
		if item.Host != nil {
			item.Hostname = item.Host.Hostname
		}
		dockerVersion = read.docker.Info.ServerVersion
	}
	return item, dockerVersion
}

// addedHostInfo is an added Node's latest host reading as its Node agent
// read it: its CPU, memory and disks only.
func addedHostInfo(n domain.Node, read service.NodeAgentReading) (_ *NodeHostInfo, hostErr string) {
	if !read.Node.Sampled {
		return nil, read.Node.HostErr
	}
	r := read.Node
	host := &NodeHostInfo{
		Hostname: n.Hostname,
		CPU:      CPUTile{Ratio: read.CPU, History: []float64{}},
		Memory:   MemoryTile{Total: r.MemoryTotal, Available: r.MemoryAvailable, Used: r.MemoryTotal - min(r.MemoryAvailable, r.MemoryTotal), History: []float64{}},
		Disks:    []DiskTile{},
	}
	for _, d := range r.Disks {
		host.Disks = append(host.Disks, DiskTile{Path: d.Path, Total: d.Total, Free: d.Free})
	}
	return host, r.HostErr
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

// addNode starts setting a Node up, and answers before it ends.
func (h *handler) addNode(w http.ResponseWriter, r *http.Request) {
	h.setUpNode(w, r, h.deps.NodeSetup.Add)
}

// setUpNodeAgain starts setting an added Node up again, and answers
// before it ends.
func (h *handler) setUpNodeAgain(w http.ResponseWriter, r *http.Request) {
	h.setUpNode(w, r, func(ctx context.Context, req service.NodeRequest) (domain.Node, error) {
		return h.deps.NodeSetup.Again(ctx, r.PathValue("id"), req)
	})
}

func (h *handler) setUpNode(w http.ResponseWriter, r *http.Request, setUp func(context.Context, service.NodeRequest) (domain.Node, error)) {
	var req AddNode
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	n, err := setUp(r.Context(), service.NodeRequest{Role: req.Role, NodeAccess: domain.NodeAccess{Address: req.Host, SSHPort: req.SSHPort, SSHUser: req.SSHUser, AgentAddress: req.AgentAddress}, PrivateKey: []byte(req.PrivateKey), SSHKeyID: req.SSHKeyID})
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

// renameNode answers the Node with its new name: 409 when another Node
// has it, 400 when it is empty.
func (h *handler) renameNode(w http.ResponseWriter, r *http.Request) {
	var req NodeSettings
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	n, err := h.deps.Nodes.Rename(r.Context(), r.PathValue("id"), req.Name)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, n)
}

// removeNode is refused with a 409 for the Node Pantalan is installed on.
func (h *handler) removeNode(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Nodes.Remove(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
