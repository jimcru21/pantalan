package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/poll"
)

// NodeBans reports SSH ban visibility and coverage for one Node. Omitted bans
// means Pantalan didn't read the list; an empty array means it read no bans.
type NodeBans struct {
	NodeID          string                    `json:"node_id"`
	NodeName        string                    `json:"node_name"`
	State           domain.SSHProtectionState `json:"state"`
	UpgradeRequired bool                      `json:"upgrade_required,omitempty"`
	Problem         string                    `json:"problem,omitempty"`
	Bans            []IPBan                   `json:"bans,omitzero"`
	PendingSSH      []string                  `json:"pending_ssh_bans,omitempty"`
}

type BanList struct {
	Nodes         []NodeBans                `json:"nodes"`
	Shared        []domain.SharedSSHBan     `json:"shared"`
	Apps          []domain.AppBanView       `json:"apps"`
	AppProtection []domain.AppBanProtection `json:"app_protection,omitempty"`
}

type IPBan struct {
	IP        string `json:"ip"`
	Scope     string `json:"scope"`
	Reason    string `json:"reason"`
	LocalOnly bool   `json:"local_only"`
}

func (h *handler) listBans(w http.ResponseWriter, r *http.Request) {
	h.writeBans(w, r, "")
}

func (h *handler) nodeBans(w http.ResponseWriter, r *http.Request) {
	h.writeBans(w, r, r.PathValue("id"))
}

func (h *handler) writeBans(w http.ResponseWriter, r *http.Request, filter string) {
	ctx := r.Context()
	nodes, err := h.deps.Nodes.List(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	visible := nodes
	if filter != "" {
		node, err := h.deps.Nodes.Get(ctx, filter)
		if err != nil {
			h.writeError(w, err)
			return
		}
		visible = []domain.Node{node}
	}
	out := make([]NodeBans, len(visible))
	captured := make([]map[string]time.Time, len(visible))
	poll.For(ctx, len(visible), func(i int) {
		out[i], captured[i] = h.bansOnNode(ctx, visible[i])
	})
	if ctx.Err() == nil {
		apps, protection := h.deps.Serving.ListAppBans(nodes, filter)
		shared := h.deps.SSHBans.List(nodes, filter)
		origins := make(map[string]map[string]domain.BanOrigin, len(shared))
		for _, ban := range shared {
			origins[ban.IP] = ban.Origins
		}
		for i, tickets := range captured {
			for ip, started := range tickets {
				if started.After(origins[ip][out[i].NodeID].StartedAt) {
					out[i].PendingSSH = append(out[i].PendingSSH, ip)
				}
			}
			slices.Sort(out[i].PendingSSH)
		}
		h.writeJSON(w, http.StatusOK, BanList{Nodes: out, Shared: shared, Apps: apps, AppProtection: protection})
	}
}

func (h *handler) liftSharedSSHBan(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		unauthorized(w)
		return
	}
	ctx := r.Context()
	if id := r.PathValue("id"); id != "" {
		if _, err := h.deps.Nodes.Get(ctx, id); err != nil {
			h.writeError(w, err)
			return
		}
	}
	ip, ok := domain.SSHBanAddress(r.PathValue("ip"))
	if !ok {
		h.writeError(w, fmt.Errorf("%w: an IPv4 or IPv6 address is required", domain.ErrInvalid))
		return
	}
	if err := h.deps.SSHBans.Lift(ctx, ip.String()); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) liftAppBan(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		unauthorized(w)
		return
	}
	ctx := r.Context()
	if id := r.PathValue("id"); id != "" {
		if _, err := h.deps.Nodes.Get(ctx, id); err != nil {
			h.writeError(w, err)
			return
		}
	}
	ip, err := netip.ParseAddr(r.PathValue("ip"))
	if err != nil || ip.Zone() != "" {
		h.writeError(w, fmt.Errorf("%w: an IPv4 or IPv6 address is required", domain.ErrInvalid))
		return
	}
	if err := h.deps.Serving.LiftAppBan(ctx, r.PathValue("app"), ip.Unmap().String()); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) bansOnNode(ctx context.Context, node domain.Node) (NodeBans, map[string]time.Time) {
	out := NodeBans{NodeID: node.ID, NodeName: node.Name, State: domain.SSHProtectionUnavailable}
	report, err := h.deps.Security.SSHProtection(ctx, node.ID, domain.SSHProtectionRead, netip.Addr{})
	if err != nil {
		return out, nil
	}
	out.State, out.Problem = report.State, report.Problem
	legacy := report.ActiveBans
	out.UpgradeRequired = node.Added() && report.State != domain.SSHProtectionUnavailable && !report.BanSync
	if report.BanSync {
		legacy = report.LegacyBans
	}
	if report.Managed && legacy != nil {
		out.Bans = make([]IPBan, len(legacy))
		for i, ip := range legacy {
			out.Bans[i] = IPBan{IP: ip, Scope: "ssh", Reason: "Repeated failed SSH sign-ins", LocalOnly: true}
		}
	}
	return out, report.CapturedBans
}
