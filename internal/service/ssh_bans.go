package service

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/poll"
)

var ErrSSHBanUpgrade = errors.New("Node needs an Upgrade to sync SSH bans")

type SSHBanNode interface {
	SyncSSHBans(context.Context, domain.SSHBanPolicy) (domain.SSHBanReport, error)
}

type SSHBanStore interface {
	ReadSSHBans(context.Context) (domain.SSHBanState, error)
	WriteSSHBans(context.Context, domain.SSHBanState) error
}

type sshBanReading struct {
	report domain.SSHBanReport
	link   NodeLink
	// The removal cutoff this Node has actually reconciled.
	removed map[string]time.Time
	failed  bool
	offline bool
	upgrade bool
}

type SSHBans struct {
	nodes *NodeService
	local SSHBanNode
	store SSHBanStore
	now   func() time.Time

	mu       sync.Mutex
	state    domain.SSHBanState
	readings map[string]sshBanReading
	changed  chan struct{}
}

func NewSSHBans(ctx context.Context, nodes *NodeService, local SSHProtection, store SSHBanStore, now func() time.Time) (*SSHBans, error) {
	state, err := store.ReadSSHBans(ctx)
	if err != nil {
		return nil, err
	}
	if state.Active == nil {
		state.Active = make(map[string]map[string]domain.SSHBan)
	}
	if state.Removed == nil {
		state.Removed = make(map[string]time.Time)
	}
	node, _ := local.(SSHBanNode)
	return &SSHBans{nodes: nodes, local: node, store: store, now: now, state: state, readings: make(map[string]sshBanReading), changed: make(chan struct{}, 1)}, nil
}

func (s *SSHBans) Wake() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *SSHBans) Run(ctx context.Context, log *slog.Logger) {
	ticks := time.NewTicker(2 * time.Second)
	defer ticks.Stop()
	for ctx.Err() == nil {
		if err := s.reconcile(ctx); err != nil && ctx.Err() == nil {
			log.Error("sync SSH bans", "err", err)
		}
		select {
		case <-ctx.Done():
		case <-ticks.C:
		case <-s.changed:
		}
	}
}

func (s *SSHBans) reconcile(ctx context.Context) error {
	nodes, err := s.nodes.List(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	policy := s.policy(s.now())
	s.mu.Unlock()
	replies := make([]sshBanReading, len(nodes))
	poll.For(ctx, len(nodes), func(i int) {
		n := nodes[i]
		adapter := s.local
		r := &replies[i]
		r.failed = true
		if n.Added() {
			link, err := s.nodes.link(n.ID)
			if err != nil {
				r.offline = true
				return
			}
			r.link = link
			adapter, _ = link.(SSHBanNode)
		}
		if adapter == nil {
			r.upgrade, r.failed = true, false
			return
		}
		call, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		var err error
		r.report, err = adapter.SyncSSHBans(call, policy)
		r.failed = err != nil || r.report.State == domain.SSHProtectionUnavailable
		r.offline = errors.Is(err, ErrNotConnected)
		r.upgrade = errors.Is(err, ErrSSHBanUpgrade)
		if !r.failed && r.report.RemovalsVerified {
			r.removed = policy.Removed
		}
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	next := s.state
	next.Active = maps.Clone(next.Active)
	next.Removed = maps.Clone(next.Removed)
	next.ConfirmedRemovals = maps.Clone(next.ConfirmedRemovals)
	changed := false
	for ip, origins := range next.Active {
		copied := false
		for id, d := range origins {
			if !d.ExpiresAt.After(now) {
				if !copied {
					origins = maps.Clone(origins)
					copied = true
				}
				delete(origins, id)
				changed = true
			}
		}
		if len(origins) == 0 {
			delete(next.Active, ip)
		} else {
			next.Active[ip] = origins
		}
	}
	for ip, removed := range next.Removed {
		if now.Sub(removed) >= domain.SSHBanDuration {
			delete(next.Removed, ip)
			delete(next.ConfirmedRemovals, ip)
			changed = true
		}
	}
	readings := make(map[string]sshBanReading, len(nodes))
	for i, n := range nodes {
		r := replies[i]
		readings[n.ID] = r
		for ip, cutoff := range r.removed {
			if !next.Removed[ip].Equal(cutoff) || next.ConfirmedRemovals[ip][n.ID].Equal(cutoff) {
				continue
			}
			if next.ConfirmedRemovals == nil {
				next.ConfirmedRemovals = make(map[string]map[string]time.Time)
			}
			if next.ConfirmedRemovals[ip] == nil {
				next.ConfirmedRemovals[ip] = make(map[string]time.Time)
			}
			if _, copied := s.state.ConfirmedRemovals[ip]; copied {
				next.ConfirmedRemovals[ip] = maps.Clone(next.ConfirmedRemovals[ip])
			}
			next.ConfirmedRemovals[ip][n.ID] = cutoff
			changed = true
		}
		if r.failed {
			continue
		}
		for _, d := range r.report.Detected {
			ip, ok := domain.SSHBanAddress(d.IP)
			if !ok || d.StartedAt.After(now) || !d.ExpiresAt.After(now) || d.ExpiresAt.Sub(d.StartedAt) != domain.SSHBanDuration {
				continue
			}
			d.IP = ip.String()
			if !d.StartedAt.After(next.Removed[d.IP]) || !d.StartedAt.After(next.Active[d.IP][n.ID].StartedAt) {
				continue
			}
			origins := maps.Clone(next.Active[d.IP])
			if origins == nil {
				origins = make(map[string]domain.SSHBan)
			}
			origins[n.ID] = d
			next.Active[d.IP] = origins
			changed = true
		}
	}
	s.readings = readings
	if !changed {
		return nil
	}
	if err := s.store.WriteSSHBans(ctx, next); err != nil {
		return err
	}
	s.state = next
	s.Wake()
	return nil
}

func (s *SSHBans) policy(now time.Time) domain.SSHBanPolicy {
	p := domain.SSHBanPolicy{Active: make(map[string]time.Time, len(s.state.Active)), Removed: make(map[string]time.Time, len(s.state.Removed))}
	for ip, origins := range s.state.Active {
		for _, d := range origins {
			if d.ExpiresAt.After(now) && d.ExpiresAt.After(p.Active[ip]) {
				p.Active[ip] = d.ExpiresAt
			}
		}
	}
	for ip, removed := range s.state.Removed {
		if now.Sub(removed) < domain.SSHBanDuration {
			p.Removed[ip] = removed
		}
	}
	return p
}

func (s *SSHBans) Lift(ctx context.Context, ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if _, ok := s.policy(now).Active[ip]; !ok {
		return domain.ErrNotFound
	}
	next := s.state
	next.Active = maps.Clone(next.Active)
	next.Removed = maps.Clone(next.Removed)
	next.ConfirmedRemovals = maps.Clone(next.ConfirmedRemovals)
	delete(next.Active, ip)
	delete(next.ConfirmedRemovals, ip)
	next.Removed[ip] = now
	if err := s.store.WriteSSHBans(ctx, next); err != nil {
		return err
	}
	s.state = next
	s.Wake()
	return nil
}

func (s *SSHBans) reading(n domain.Node) sshBanReading {
	r := s.readings[n.ID]
	if n.Added() {
		link, err := s.nodes.link(n.ID)
		if err != nil {
			return sshBanReading{failed: true, offline: true}
		}
		if link != r.link {
			return sshBanReading{link: link, failed: true}
		}
	}
	return r
}

func (s *SSHBans) List(nodes []domain.Node, filter string) []domain.SharedSSHBan {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	policy := s.policy(now)
	names := make(map[string]string, len(nodes))
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	rows := make([]domain.SharedSSHBan, 0, len(policy.Active))
	row := func(ip string, expiry, removed time.Time) domain.SharedSSHBan {
		b := domain.SharedSSHBan{IP: ip, Scope: "ssh", Reason: "Repeated failed SSH sign-ins", ExpiresAt: expiry,
			Origins: make(map[string]domain.BanOrigin), Nodes: make(map[string]domain.BanStatus), Removing: expiry.IsZero()}
		for id, d := range s.state.Active[ip] {
			if d.ExpiresAt.After(now) {
				b.Origins[id] = domain.BanOrigin{NodeName: names[id], StartedAt: d.StartedAt, ExpiresAt: d.ExpiresAt}
			}
		}
		for _, n := range nodes {
			if filter != "" && filter != n.ID {
				continue
			}
			r := s.reading(n)
			switch {
			case b.Removing && s.state.ConfirmedRemovals[ip][n.ID].Equal(removed):
				b.Nodes[n.ID] = domain.BanOff
			case r.upgrade:
				b.Nodes[n.ID] = domain.BanUpgrade
			case b.Removing:
				b.Nodes[n.ID] = domain.BanRemoving
			case r.offline:
				b.Nodes[n.ID] = domain.BanOffline
			case r.failed || r.report.State == "":
				b.Nodes[n.ID] = domain.BanPending
			case r.report.State == domain.SSHProtectionOff || r.report.State == domain.SSHProtectionOperator:
				b.Nodes[n.ID] = domain.BanOff
			case r.report.State == domain.SSHProtectionOn && !slices.Contains(r.report.Families, domain.SSHBanFamily(ip)):
				b.Nodes[n.ID] = domain.BanOff
			case r.report.State == domain.SSHProtectionOn && r.report.Enforced[ip].Equal(expiry):
				b.Nodes[n.ID] = domain.BanConfirmed
			default:
				b.Nodes[n.ID] = domain.BanPending
			}
		}
		return b
	}
	for ip, expiry := range policy.Active {
		b := row(ip, expiry, policy.Removed[ip])
		if filter == "" || b.Nodes[filter] != domain.BanOff || b.Origins[filter].NodeName != "" {
			rows = append(rows, b)
		}
	}
	for ip, removed := range policy.Removed {
		if _, active := policy.Active[ip]; active {
			continue
		}
		b := row(ip, time.Time{}, removed)
		for status := range maps.Values(b.Nodes) {
			if status == domain.BanRemoving {
				rows = append(rows, b)
				break
			}
		}
	}
	slices.SortFunc(rows, func(a, b domain.SharedSSHBan) int { return netipCompare(a.IP, b.IP) })
	return rows
}

func netipCompare(a, b string) int {
	ip, _ := domain.SSHBanAddress(a)
	other, _ := domain.SSHBanAddress(b)
	return ip.Compare(other)
}
