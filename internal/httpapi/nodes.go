package httpapi

import (
	"cmp"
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
	h.writeJSON(w, http.StatusOK, NodeDetail{NodeListItem: item, DockerVersion: cmp.Or(dockerVersion, n.DockerVersion), SSHPort: n.SSHPort, SSHUser: n.SSHUser, AgentAddress: n.AgentAddress,
		DockerUpgradedAt: n.DockerUpgradedAt, DockerUpgradeError: n.DockerUpgradeError})
}

// nodeItem is n with its status, current host reading and Docker
// version: the first Node's read as the Node overview reads them, an
// added Node's through its Node agent.
func (h *handler) nodeItem(ctx context.Context, n domain.Node) (_ NodeListItem, dockerVersion string) {
	item := NodeListItem{ID: n.ID, Role: n.Role, Hostname: n.Hostname}
	if n.Role != domain.NodeRoleApp {
		item.Address = n.Address
	}
	switch {
	case n.Role != domain.NodeRoleApp:
		st, read := h.deps.Nodes.Status(ctx, n)
		item.Status = NodeStatus{Level: StatusLevel(st.Level), Reasons: st.Reasons}
		item.Host, item.HostError = addedHostInfo(n, read)
		dockerVersion = read.DockerVersion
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

// addNode starts setting a Build Node up, and answers before it ends.
func (h *handler) addNode(w http.ResponseWriter, r *http.Request) {
	h.setUpNode(w, r, h.deps.NodeSetup.Add)
}

// setUpNodeAgain starts setting an added Node up again, and answers
// before it ends.
func (h *handler) setUpNodeAgain(w http.ResponseWriter, r *http.Request) {
	h.setUpNode(w, r, func(ctx context.Context, req service.BuildNodeRequest) (domain.Node, error) {
		return h.deps.NodeSetup.Again(ctx, r.PathValue("id"), req)
	})
}

func (h *handler) setUpNode(w http.ResponseWriter, r *http.Request, setUp func(context.Context, service.BuildNodeRequest) (domain.Node, error)) {
	var req AddBuildNode
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	n, err := setUp(r.Context(), service.BuildNodeRequest{Host: req.Host, SSHPort: req.SSHPort, SSHUser: req.SSHUser, AgentAddress: req.AgentAddress, PrivateKey: []byte(req.PrivateKey)})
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
	if err := h.deps.Nodes.Connect(r.Context(), node.ID, r.Header.Get(nodelink.HostnameHeader), r.Header.Get(nodelink.VersionHeader), link); err != nil {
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
