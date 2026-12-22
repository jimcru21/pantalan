package httpapi

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/poll"
)

// NodeBans reports SSH ban visibility and coverage for one Node. Omitted bans
// means Pantalan didn't read the list; an empty array means it read no bans.
type NodeBans struct {
	NodeID   string                    `json:"node_id"`
	NodeName string                    `json:"node_name"`
	State    domain.SSHProtectionState `json:"state"`
	Problem  string                    `json:"problem,omitempty"`
	Bans     []IPBan                   `json:"bans,omitzero"`
}

type IPBan struct {
	IP        string `json:"ip"`
	Scope     string `json:"scope"`
	Reason    string `json:"reason"`
	LocalOnly bool   `json:"local_only"`
}

func (h *handler) listBans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	nodes, err := h.deps.Nodes.List(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := make([]NodeBans, len(nodes))
	poll.For(ctx, len(nodes), func(i int) {
		out[i] = h.bansOnNode(ctx, nodes[i])
	})
	if ctx.Err() == nil {
		h.writeJSON(w, http.StatusOK, out)
	}
}

func (h *handler) nodeBans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	node, err := h.deps.Nodes.Get(ctx, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, []NodeBans{h.bansOnNode(ctx, node)})
}

func (h *handler) bansOnNode(ctx context.Context, node domain.Node) NodeBans {
	out := NodeBans{NodeID: node.ID, NodeName: node.Name, State: domain.SSHProtectionUnavailable}
	report, err := h.deps.Security.SSHProtection(ctx, node.ID, domain.SSHProtectionRead, netip.Addr{})
	if err != nil {
		return out
	}
	out.State, out.Problem = report.State, report.Problem
	if report.Managed && report.ActiveBans != nil {
		out.Bans = make([]IPBan, len(report.ActiveBans))
		for i, ip := range report.ActiveBans {
			out.Bans[i] = IPBan{IP: ip, Scope: "ssh", Reason: "Repeated failed SSH sign-ins", LocalOnly: true}
		}
	}
	return out
}
