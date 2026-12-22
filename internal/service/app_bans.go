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
	if policy.Quiesce && !report.Quiesced {
		return false
	}
	for ip, expires := range policy.Active {
		if expires.After(now) && report.Enforced[ip].Before(expires) {
			return false
		}
	}
	return true
}

type appBanReading struct {
	session appBanSession
	policy  domain.AppBanPolicy
	report  domain.AppBanReport
	status  domain.BanStatus
}

func (s *Serving) LoadAppBans(ctx context.Context) error {
	bans, err := s.deps.BanStore.ReadAppBans(ctx)
	if err == nil {
		s.bans = bans
	}
	return err
}

// The caller holds changing, just as when sending routes.
func (s *Serving) banPolicy(app domain.App, now time.Time) domain.AppBanPolicy {
	p := domain.AppBanPolicy{Revision: app.IPBanRevision}
	for ip, record := range s.bans.Records[app.ID] {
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
	reports, session, err := n.SyncAppBans(ctx, change)
	now := time.Now()
	for app, policy := range change.Policies {
		report, found := reports[app]
		status := domain.BanConfirmed
		switch {
		case errors.Is(err, ErrAppBanUpgrade):
			status = domain.BanUpgrade
		case errors.Is(err, ErrNotConnected):
			status = domain.BanOffline
		case err != nil || !found || !confirmsAppBans(report, policy, now):
			status = domain.BanPending
			if err == nil {
				err = errAppBanUnconfirmed
			}
		}
		if s.banReadings[app] == nil {
			s.banReadings[app] = make(map[string]appBanReading)
		}
		s.banReadings[app][node] = appBanReading{session: session, policy: policy, report: report, status: status}
	}
	if err != nil {
		return err
	}
	next := s.bans
	recordsChanged, retiredChanged := false, false
	for app, report := range reports {
		policy, ok := change.Policies[app]
		if !ok {
			continue
		}
		records := s.bans.Records[app]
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
		owner := slices.Contains(s.appBanOwners(app), node)
		retirement, retired := s.bans.Retired[app][node]
		draining := retired && report.Quiesced && retirement.Cutoff.Equal(policy.ReportBefore) && retirement.Revision == policy.Revision
		if policy.Revision.Enabled() && (owner || draining) {
			for _, d := range report.Detected {
				if !owner && d.StartedAt.After(retirement.Cutoff) {
					continue
				}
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
			if !recordsChanged {
				next.Records = maps.Clone(next.Records)
				if next.Records == nil {
					next.Records = make(map[string]map[string]domain.AppBanRecord)
				}
				recordsChanged = true
			}
			next.Records[app] = updated
		}
		if draining {
			if !retiredChanged {
				next.Retired = maps.Clone(next.Retired)
				retiredChanged = true
			}
			remaining := maps.Clone(next.Retired[app])
			delete(remaining, node)
			if len(remaining) == 0 {
				delete(next.Retired, app)
			} else {
				next.Retired[app] = remaining
			}
		}
	}
	if recordsChanged || retiredChanged {
		return s.saveAppBans(ctx, next)
	}
	return nil
}

func (s *Serving) saveAppBans(ctx context.Context, next domain.AppBanState) error {
	if err := s.deps.BanStore.WriteAppBans(context.WithoutCancel(ctx), next); err != nil {
		return err
	}
	s.bans = next
	return nil
}

func (s *Serving) prepareAppBanMove(ctx context.Context, app domain.App, source, node string, dest AppNode, table []NodeDomain) error {
	policy := s.banPolicy(app, time.Now())
	if err := s.syncAppBans(ctx, dest, node, AppBanSync{Policies: map[string]domain.AppBanPolicy{app.ID: policy}}); err != nil {
		return err
	}
	// The final snapshot and the pause share the proxy's detector lock.
	// Existing bans and rate limiting remain in effect until routes change.
	from, err := s.deps.AppNodes.Reach(source)
	if err == nil {
		policy.Quiesce = true
		err = s.syncAppBans(ctx, from, source, AppBanSync{Policies: map[string]domain.AppBanPolicy{app.ID: policy}})
	}
	if err != nil {
		return fmt.Errorf("finish collecting App IP bans from the serving Node: %w", err)
	}
	return s.syncAppBans(ctx, dest, node, AppBanSync{
		Policies: map[string]domain.AppBanPolicy{app.ID: s.banPolicy(app, time.Now())}, Domains: &table,
	})
}

func (s *Serving) recordBanRetirement(ctx context.Context, app domain.App, source string) error {
	next := s.bans
	next.Retired = maps.Clone(next.Retired)
	if next.Retired == nil {
		next.Retired = make(map[string]map[string]domain.AppBanRetirement)
	}
	nodes := maps.Clone(next.Retired[app.ID])
	if nodes == nil {
		nodes = make(map[string]domain.AppBanRetirement)
	}
	nodes[source] = domain.AppBanRetirement{Revision: app.IPBanRevision, Cutoff: time.Now()}
	next.Retired[app.ID] = nodes
	return s.saveAppBans(ctx, next)
}

func retirementCurrent(app domain.App, r domain.AppBanRetirement, now time.Time) bool {
	return app.IPBans && r.Revision == app.IPBanRevision && now.Sub(r.Cutoff) < domain.AppBanDuration
}

func (s *Serving) retiredBanPolicy(app domain.App, node string, now time.Time) (domain.AppBanPolicy, bool) {
	r, ok := s.bans.Retired[app.ID][node]
	if !ok || !retirementCurrent(app, r, now) {
		return domain.AppBanPolicy{}, false
	}
	policy := s.banPolicy(app, now)
	policy.Active = nil
	policy.Quiesce = true
	policy.ReportBefore = r.Cutoff
	return policy, true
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
			if !app.IPBans && len(s.bans.Records[id]) == 0 {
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
			for node := range s.bans.Retired[id] {
				if !slices.Contains(owners, node) {
					if policy, ok := s.retiredBanPolicy(app, node, now); ok {
						add(node, policy)
					}
				}
			}
			for _, r := range s.bans.Records[id] {
				for node := range r.Targets {
					if !slices.Contains(owners, node) && !byNode[node][id].Quiesce {
						// No serving route: clear replicas, but don't collect detections
						// from a Node that no longer owns the App.
						add(node, domain.AppBanPolicy{Revision: app.IPBanRevision.Disabled(), Removed: policy.Removed})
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
	next := s.bans
	recordsChanged, retiredChanged := false, false
	for app, records := range s.bans.Records {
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
			if !recordsChanged {
				next.Records = maps.Clone(next.Records)
				recordsChanged = true
			}
			if len(remaining) == 0 {
				delete(next.Records, app)
			} else {
				next.Records[app] = remaining
			}
		}
	}
	for id, nodes := range s.bans.Retired {
		var remaining map[string]domain.AppBanRetirement
		for node, r := range nodes {
			if retirementCurrent(s.apps[id], r, now) {
				continue
			}
			if remaining == nil {
				remaining = maps.Clone(nodes)
			}
			delete(remaining, node)
		}
		if remaining != nil {
			if !retiredChanged {
				next.Retired = maps.Clone(next.Retired)
				retiredChanged = true
			}
			if len(remaining) == 0 {
				delete(next.Retired, id)
			} else {
				next.Retired[id] = remaining
			}
		}
	}
	if recordsChanged || retiredChanged {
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
	next := s.bans
	next.Records = maps.Clone(next.Records)
	next.Records[app] = maps.Clone(next.Records[app])
	r := next.Records[app][ip]
	r.Removed = now
	next.Records[app][ip] = r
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
	sessions := make(map[string]appBanSession, len(nodes))
	for _, n := range nodes {
		names[n.ID], sessions[n.ID] = n.Name, s.deps.AppNodes.banSession(n.ID)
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
				status := r.statusFor(sessions[node], app.IPBanRevision)
				degraded := status == domain.BanConfirmed && r.report.Degraded
				if status != domain.BanConfirmed || degraded {
					problems = append(problems, domain.AppBanProtection{AppID: id, AppName: app.Name, NodeID: node, Status: status, Degraded: degraded})
				}
			}
		}
		for ip, rec := range s.bans.Records[id] {
			row := domain.AppBanView{AppID: id, AppName: app.Name, IP: ip, Reason: "Repeated public rate-limit rejections",
				Origins: make(map[string]domain.BanOrigin), Nodes: make(map[string]domain.BanStatus)}
			if app.IPBans && rec.Active(app.IPBanRevision, now) {
				d := rec.Decision
				row.Origins[rec.Origin] = domain.BanOrigin{NodeName: names[rec.Origin], StartedAt: d.StartedAt, ExpiresAt: d.ExpiresAt}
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
						revision = revision.Disabled()
					}
					if r.statusFor(sessions[node], revision) != domain.BanConfirmed || r.report.Enforced[ip].After(now) || r.policy.Removed[ip].Before(rec.Removed) {
						row.Nodes[node] = domain.BanRemoving
					}
				}
				if len(row.Nodes) == 0 {
					continue
				}
			} else {
				for _, node := range owners {
					r := s.banReadings[id][node]
					status := r.statusFor(sessions[node], app.IPBanRevision)
					if status == domain.BanConfirmed && r.report.Enforced[ip].Before(row.ExpiresAt) {
						status = domain.BanPending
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

func (r appBanReading) statusFor(session appBanSession, revision domain.AppBanRevision) domain.BanStatus {
	if !session.reachable {
		return domain.BanOffline
	}
	if session != r.session || r.policy.Revision != revision || r.status == "" {
		return domain.BanPending
	}
	return r.status
}
