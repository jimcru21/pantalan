package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrAppBanUpgrade = errors.New("Node needs an Upgrade to sync App IP bans")
var errAppBanUnconfirmed = errors.New("App IP ban enforcement unconfirmed")

type AppBanStore interface {
	ReadAppBans(context.Context) (domain.AppBanState, error)
	WriteAppBans(context.Context, domain.AppBanState) error
}

type AppBanSync struct {
	Policies map[string]domain.AppBanPolicy `json:"policies"`
	Domains  *[]NodeDomain                  `json:"domains,omitempty"`
}

// ApplyAppBanSync is shared by the installation Node and the agent. A
// protected route table never takes effect before the specified bans do.
func ApplyAppBanSync(router Router, change AppBanSync, serve func([]NodeDomain)) (map[string]domain.AppBanReport, error) {
	p, ok := router.(interface {
		SyncAppBans(string, domain.AppBanPolicy) (domain.AppBanReport, error)
	})
	if !ok {
		return nil, ErrAppBanUpgrade
	}
	reports := make(map[string]domain.AppBanReport, len(change.Policies))
	for app, policy := range change.Policies {
		report, err := p.SyncAppBans(app, policy)
		if err != nil {
			return nil, err
		}
		if !confirmsAppBans(report, policy, time.Now()) {
			return nil, errAppBanUnconfirmed
		}
		reports[app] = report
	}
	if change.Domains != nil {
		serve(*change.Domains)
	}
	return reports, nil
}

func confirmsAppBans(report domain.AppBanReport, policy domain.AppBanPolicy, now time.Time) bool {
	for ip, expires := range policy.Active {
		if expires.After(now) && report.Enforced[ip].Before(expires) {
			return false
		}
	}
	return true
}

type appBanReading struct {
	link   NodeLink
	policy domain.AppBanPolicy
	report domain.AppBanReport
	status domain.SSHBanStatus
}

func (s *Serving) LoadAppBans(ctx context.Context) error {
	bans, err := s.deps.BanStore.ReadAppBans(ctx)
	if bans != nil {
		s.bans = bans
	}
	return err
}

// The caller holds changing, just as when sending routes.
func (s *Serving) banPolicy(app domain.App, now time.Time) domain.AppBanPolicy {
	p := domain.AppBanPolicy{Revision: app.IPBanRevision}
	for ip, record := range s.bans[app.ID] {
		if !record.Removed.IsZero() && now.Sub(record.Removed) < domain.AppBanDuration {
			if p.Removed == nil {
				p.Removed = make(map[string]time.Time)
			}
			p.Removed[ip] = record.Removed
		}
		if app.IPBans && record.Active(app.IPBanRevision, now) {
			if p.Active == nil {
				p.Active = make(map[string]time.Time)
			}
			p.Active[ip] = record.Decision.ExpiresAt
		}
	}
	return p
}

func (s *Serving) syncAppBans(ctx context.Context, n AppNode, node string, change AppBanSync) error {
	link := s.banLink(node)
	reports, err := n.SyncAppBans(ctx, change)
	now := time.Now()
	for app, policy := range change.Policies {
		report, found := reports[app]
		status := domain.SSHBanConfirmed
		switch {
		case errors.Is(err, ErrAppBanUpgrade):
			status = domain.SSHBanUpgrade
		case errors.Is(err, ErrNotConnected):
			status = domain.SSHBanOffline
		case err != nil || !found || !confirmsAppBans(report, policy, now):
			status = domain.SSHBanPending
			if err == nil {
				err = errAppBanUnconfirmed
			}
		}
		if s.banReadings[app] == nil {
			s.banReadings[app] = make(map[string]appBanReading)
		}
		s.banReadings[app][node] = appBanReading{link: link, policy: policy, report: report, status: status}
	}
	if err != nil {
		return err
	}
	var next domain.AppBanState
	for app, report := range reports {
		policy, ok := change.Policies[app]
		if !ok {
			continue
		}
		records := s.bans[app]
		var updated map[string]domain.AppBanRecord
		update := func(ip string, record domain.AppBanRecord) {
			if updated == nil {
				updated = maps.Clone(records)
				if updated == nil {
					updated = make(map[string]domain.AppBanRecord)
				}
				records = updated
			}
			updated[ip] = record
		}
		if policy.Revision%2 != 0 && slices.Contains(s.appBanOwners(app), node) {
			for _, d := range report.Detected {
				ip, parseErr := netip.ParseAddr(d.IP)
				if parseErr != nil || ip.Zone() != "" || d.StartedAt.After(now) || !d.ExpiresAt.After(now) || d.ExpiresAt.Sub(d.StartedAt) != domain.AppBanDuration {
					continue
				}
				d.IP = ip.Unmap().String()
				record := records[d.IP]
				if !d.StartedAt.After(record.Removed) ||
					(record.Active(policy.Revision, d.StartedAt) && !d.StartedAt.Before(record.Decision.StartedAt)) {
					continue
				}
				record.Origin = node
				record.Decision = domain.AppBanOccurrence{AppBanDecision: d, Revision: policy.Revision}
				update(d.IP, record)
			}
		}
		for ip, expires := range report.Enforced {
			record, found := records[ip]
			if !found || !expires.After(record.Targets[node]) {
				continue
			}
			record.Targets = maps.Clone(record.Targets)
			if record.Targets == nil {
				record.Targets = make(map[string]time.Time)
			}
			record.Targets[node] = expires
			update(ip, record)
		}
		if updated != nil {
			if next == nil {
				next = maps.Clone(s.bans)
			}
			next[app] = updated
		}
	}
	if next != nil {
		return s.saveAppBans(ctx, next)
	}
	return nil
}

func (s *Serving) banLink(node string) NodeLink {
	if node == domain.FirstNodeID {
		return nil
	}
	link, _ := s.deps.AppNodes.nodes.link(node)
	return link
}

func (s *Serving) saveAppBans(ctx context.Context, next domain.AppBanState) error {
	if err := s.deps.BanStore.WriteAppBans(context.WithoutCancel(ctx), next); err != nil {
		return err
	}
	s.bans = next
	return nil
}

func (s *Serving) prepareAppBanMove(ctx context.Context, app domain.App, source, node string, dest AppNode, table []NodeDomain) error {
	from, err := s.deps.AppNodes.Reach(source)
	if err == nil {
		err = s.syncAppBans(ctx, from, source, AppBanSync{Policies: map[string]domain.AppBanPolicy{app.ID: s.banPolicy(app, time.Now())}})
	}
	if err != nil && !errors.Is(err, ErrAppBanUpgrade) {
		return fmt.Errorf("read current App IP bans from the serving Node: %w", err)
	}
	return s.syncAppBans(ctx, dest, node, AppBanSync{
		Policies: map[string]domain.AppBanPolicy{app.ID: s.banPolicy(app, time.Now())}, Domains: &table,
	})
}

func (s *Serving) appBanOwners(app string) []string {
	var nodes []string
	if live, ok := s.route(app); ok {
		nodes = append(nodes, live.node)
	}
	if r := s.retiring[app]; r != nil && len(r.hosts) != 0 {
		nodes = append(nodes, liveAt(r.previous).node)
	}
	return nodes
}

func (s *Serving) RunAppBans(ctx context.Context) {
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
		s.changing.Lock()
		now := time.Now()
		s.pruneAppBans(ctx, now)
		byNode := make(map[string]map[string]domain.AppBanPolicy)
		for id, app := range s.apps {
			if !app.IPBans && len(s.bans[id]) == 0 {
				continue
			}
			policy := s.banPolicy(app, now)
			add := func(node string, policy domain.AppBanPolicy) {
				if byNode[node] == nil {
					byNode[node] = make(map[string]domain.AppBanPolicy)
				}
				byNode[node][id] = policy
			}
			owners := s.appBanOwners(id)
			for _, node := range owners {
				add(node, policy)
			}
			for _, r := range s.bans[id] {
				for node := range r.Targets {
					if !slices.Contains(owners, node) {
						// No serving route: clear replicas, but don't collect detections
						// from a Node that no longer owns the App.
						add(node, domain.AppBanPolicy{Revision: app.IPBanRevision &^ 1, Removed: policy.Removed})
					}
				}
			}
		}
		for node, policies := range byNode {
			if n, err := s.deps.AppNodes.Reach(node); err == nil {
				if err := s.syncAppBans(ctx, n, node, AppBanSync{Policies: policies}); err != nil && !errors.Is(err, ErrAppBanUpgrade) && ctx.Err() == nil {
					s.deps.Log.Warn("sync App IP bans", "node", node, "err", err)
				}
			}
		}
		s.changing.Unlock()
	}
}

func (s *Serving) pruneAppBans(ctx context.Context, now time.Time) {
	var next domain.AppBanState
	for app, records := range s.bans {
		var remaining map[string]domain.AppBanRecord
		for ip, r := range records {
			if now.Sub(r.Removed) < domain.AppBanDuration {
				continue
			}
			if r.Decision.ExpiresAt.After(now) || appBanTargetsLive(r.Targets, now) {
				continue
			}
			if remaining == nil {
				remaining = maps.Clone(records)
			}
			delete(remaining, ip)
		}
		if remaining != nil {
			if next == nil {
				next = maps.Clone(s.bans)
			}
			if len(remaining) == 0 {
				delete(next, app)
			} else {
				next[app] = remaining
			}
		}
	}
	if next != nil {
		if err := s.saveAppBans(ctx, next); err != nil {
			s.deps.Log.Error("expire App IP bans", "err", err)
		}
	}
}

func appBanTargetsLive(targets map[string]time.Time, now time.Time) bool {
	for _, expiry := range targets {
		if expiry.After(now) {
			return true
		}
	}
	return false
}

func (s *Serving) LiftAppBan(ctx context.Context, app, ip string) error {
	s.changing.Lock()
	defer s.changing.Unlock()
	now := time.Now()
	if !s.banPolicy(s.apps[app], now).Active[ip].After(now) {
		return domain.ErrNotFound
	}
	next := maps.Clone(s.bans)
	next[app] = maps.Clone(next[app])
	r := next[app][ip]
	r.Removed = now
	next[app][ip] = r
	if err := s.saveAppBans(ctx, next); err != nil {
		return err
	}
	policy := s.banPolicy(s.apps[app], now)
	for _, node := range s.appBanOwners(app) {
		if n, err := s.deps.AppNodes.Reach(node); err == nil {
			_ = s.syncAppBans(ctx, n, node, AppBanSync{Policies: map[string]domain.AppBanPolicy{app: policy}})
		}
	}
	return nil
}

func (s *Serving) ListAppBans(nodes []domain.Node, filter string) ([]domain.AppBanView, []domain.AppBanProtection) {
	s.changing.Lock()
	defer s.changing.Unlock()
	names := make(map[string]string, len(nodes))
	links := make(map[string]NodeLink, len(nodes))
	for _, n := range nodes {
		names[n.ID], links[n.ID] = n.Name, s.banLink(n.ID)
	}
	now := time.Now()
	rows := []domain.AppBanView{}
	var problems []domain.AppBanProtection
	for id, app := range s.apps {
		owners := s.appBanOwners(id)
		if app.IPBans {
			for _, node := range owners {
				if filter != "" && node != filter {
					continue
				}
				r := s.banReadings[id][node]
				status := r.statusFor(node, links[node], app.IPBanRevision)
				degraded := status == domain.SSHBanConfirmed && r.report.Degraded
				if status != domain.SSHBanConfirmed || degraded {
					problems = append(problems, domain.AppBanProtection{AppID: id, AppName: app.Name, NodeID: node, Status: status, Degraded: degraded})
				}
			}
		}
		for ip, rec := range s.bans[id] {
			row := domain.AppBanView{AppID: id, AppName: app.Name, IP: ip, Reason: "Repeated public rate-limit rejections",
				Origins: make(map[string]domain.SSHBanOrigin), Nodes: make(map[string]domain.SSHBanStatus)}
			if app.IPBans && rec.Active(app.IPBanRevision, now) {
				d := rec.Decision
				row.Origins[rec.Origin] = domain.SSHBanOrigin{NodeName: names[rec.Origin], StartedAt: d.StartedAt, ExpiresAt: d.ExpiresAt}
				row.ExpiresAt = d.ExpiresAt
			}
			if row.ExpiresAt.IsZero() {
				row.Removing = true
				for node, expiry := range rec.Targets {
					if !expiry.After(now) || names[node] == "" {
						continue
					}
					r := s.banReadings[id][node]
					revision := app.IPBanRevision
					if !slices.Contains(owners, node) {
						revision &^= 1
					}
					if r.statusFor(node, links[node], revision) != domain.SSHBanConfirmed || r.report.Enforced[ip].After(now) || r.policy.Removed[ip].Before(rec.Removed) {
						row.Nodes[node] = domain.SSHBanRemoving
					}
				}
				if len(row.Nodes) == 0 {
					continue
				}
			} else {
				for _, node := range owners {
					r := s.banReadings[id][node]
					status := r.statusFor(node, links[node], app.IPBanRevision)
					if status == domain.SSHBanConfirmed && r.report.Enforced[ip].Before(row.ExpiresAt) {
						status = domain.SSHBanPending
					}
					row.Nodes[node] = status
				}
			}
			if _, ok := row.Nodes[filter]; filter == "" || ok {
				rows = append(rows, row)
			}
		}
	}
	slices.SortFunc(problems, func(a, b domain.AppBanProtection) int {
		if v := strings.Compare(a.AppName, b.AppName); v != 0 {
			return v
		}
		return strings.Compare(a.NodeID, b.NodeID)
	})
	slices.SortFunc(rows, func(a, b domain.AppBanView) int {
		if v := strings.Compare(a.AppName, b.AppName); v != 0 {
			return v
		}
		return strings.Compare(a.IP, b.IP)
	})
	return rows, problems
}

func (r appBanReading) statusFor(node string, link NodeLink, revision int64) domain.SSHBanStatus {
	if node != domain.FirstNodeID && link == nil {
		return domain.SSHBanOffline
	}
	if link != r.link || r.policy.Revision != revision || r.status == "" {
		return domain.SSHBanPending
	}
	return r.status
}
