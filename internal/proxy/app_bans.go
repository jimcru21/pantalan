package proxy

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const appBanThreshold = 30
const appBanWindow = time.Minute

type rejectionWindow struct {
	at   [appBanThreshold]int64
	next int
}

type appBanTracker struct {
	mu        sync.Mutex
	revision  domain.AppBanRevision
	file      string
	log       *slog.Logger
	attempts  map[netip.Addr]*rejectionWindow
	local     map[netip.Addr]domain.AppBanDecision
	active    map[netip.Addr]time.Time
	removed   map[string]time.Time
	degraded  time.Time
	nextPrune time.Time
	dirty     bool
	retired   bool
	quiesced  bool
}

// The caller holds p.mu. The tracker outlives a rate budget or an upstream.
func (p *Proxy) appBans(app string) *appBanTracker {
	if p.bans == nil {
		p.bans = make(map[string]*appBanTracker)
	}
	if p.bans[app] == nil {
		b := &appBanTracker{log: p.log}
		if p.banDir != "" {
			b.file = filepath.Join(p.banDir, app+".json")
		}
		p.bans[app] = b
	}
	return p.bans[app]
}

func (b *appBanTracker) remaining(ip netip.Addr, now time.Time, revision domain.AppBanRevision) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.retired || b.revision != revision {
		return 0
	}
	return b.expiry(ip).Sub(now)
}

func (b *appBanTracker) expiry(ip netip.Addr) time.Time {
	local := b.local[ip].ExpiresAt
	if expiry := b.active[ip]; expiry.After(local) {
		return expiry
	}
	return local
}

func (b *appBanTracker) reject(ip netip.Addr, revision domain.AppBanRevision, tracked bool, capacity int) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.retired || b.revision != revision {
		return 0
	}
	now := time.Now()
	if wait := b.expiry(ip).Sub(now); wait > 0 {
		return wait
	}
	if b.quiesced {
		return 0
	}
	if !tracked {
		b.degraded = now.Add(appBanWindow)
		return 0
	}
	window := b.attempts[ip]
	if window == nil {
		if len(b.attempts)+len(b.local)+len(b.active) >= capacity {
			if !now.Before(b.nextPrune) {
				b.prune(now)
			}
			if len(b.attempts)+len(b.local)+len(b.active) >= capacity {
				b.degraded = now.Add(appBanWindow)
				return 0
			}
		}
		if b.attempts == nil {
			b.attempts = make(map[netip.Addr]*rejectionWindow)
		}
		window = new(rejectionWindow)
		b.attempts[ip] = window
	}
	window.at[window.next] = now.UnixNano()
	window.next = (window.next + 1) % appBanThreshold
	if window.at[window.next] == 0 || window.at[window.next] < now.Add(-appBanWindow).UnixNano() {
		return 0
	}
	delete(b.attempts, ip)
	if b.local == nil {
		b.local = make(map[netip.Addr]domain.AppBanDecision)
	}
	b.local[ip] = domain.AppBanDecision{IP: ip.String(), StartedAt: now, ExpiresAt: now.Add(domain.AppBanDuration)}
	b.dirty = true
	if err := b.save(); err != nil {
		b.log.Error("save App IP ban", "err", err)
	}
	return domain.AppBanDuration
}

func (b *appBanTracker) prune(now time.Time) {
	b.nextPrune = now.Add(time.Second)
	for ip, window := range b.attempts {
		last := (window.next + appBanThreshold - 1) % appBanThreshold
		if window.at[last] < now.Add(-appBanWindow).UnixNano() {
			delete(b.attempts, ip)
		}
	}
	for ip, d := range b.local {
		if !d.ExpiresAt.After(now) {
			delete(b.local, ip)
			b.dirty = true
		}
	}
	for ip, expires := range b.active {
		if !expires.After(now) {
			delete(b.active, ip)
		}
	}
}

// PersistAppBans sets the Node-local detection journal before serving requests.
// Shared decisions themselves are reinstalled by Pantalan before routes return.
func (p *Proxy) PersistAppBans(dir string) {
	p.banDir = dir
}

type appBanJournal struct {
	Revision domain.AppBanRevision
	Local    map[netip.Addr]domain.AppBanDecision
}

func (b *appBanTracker) setRevision(revision domain.AppBanRevision) {
	if b.revision == revision {
		return
	}
	b.revision, b.attempts, b.local, b.active, b.removed = revision, nil, nil, nil, nil
	b.degraded = time.Time{}
	b.dirty = !revision.Enabled()
}

// SyncAppBans exchanges only decisions. Replicas never become detections.
func (p *Proxy) SyncAppBans(app string, policy domain.AppBanPolicy) (domain.AppBanReport, error) {
	if app == "" || filepath.Base(app) != app || !filepath.IsLocal(app) {
		return domain.AppBanReport{}, domain.ErrInvalid
	}
	p.mu.Lock()
	b := p.appBans(app)
	b.mu.Lock()
	p.mu.Unlock()
	defer b.mu.Unlock()
	load := b.revision == 0 && b.file != "" && policy.Revision.Enabled()
	var saved appBanJournal
	if load {
		raw, err := os.ReadFile(b.file)
		if err == nil {
			if err := json.Unmarshal(raw, &saved); err != nil {
				return domain.AppBanReport{}, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return domain.AppBanReport{}, err
		}
	}
	b.setRevision(policy.Revision)
	if load && saved.Revision == policy.Revision {
		b.local = saved.Local
	}
	now := time.Now()
	b.prune(now)
	if !policy.ReportBefore.IsZero() {
		for ip, d := range b.local {
			if d.StartedAt.After(policy.ReportBefore) {
				delete(b.local, ip)
				b.dirty = true
			}
		}
	}
	clear(b.active)
	b.quiesced = policy.Quiesce
	report := domain.AppBanReport{Degraded: b.degraded.After(now), Quiesced: b.quiesced}
	if len(policy.Active) != 0 {
		if b.active == nil {
			b.active = make(map[netip.Addr]time.Time, len(policy.Active))
		}
		report.Enforced = make(map[string]time.Time, len(policy.Active))
		for ip, expires := range policy.Active {
			if addr, err := netip.ParseAddr(ip); err == nil && expires.After(now) {
				report.Enforced[ip] = expires
				d := b.local[addr]
				if !d.ExpiresAt.Equal(expires) {
					b.active[addr] = expires
				}
				delete(b.attempts, addr)
				if d.StartedAt.Before(expires) && expires.Before(d.ExpiresAt) {
					// Overlapping detections must not extend the earlier decision.
					delete(b.local, addr)
					b.dirty = true
				}
			}
		}
	}
	for ip, cutoff := range policy.Removed {
		addr, err := netip.ParseAddr(ip)
		if err != nil {
			continue
		}
		if cutoff.After(b.removed[ip]) {
			delete(b.attempts, addr)
		}
		if d, ok := b.local[addr]; ok && !d.StartedAt.After(cutoff) {
			delete(b.local, addr)
			b.dirty = true
		}
	}
	b.removed = policy.Removed
	if b.dirty {
		if err := b.save(); err != nil {
			return domain.AppBanReport{}, err
		}
	}
	for ip, d := range b.local {
		report.Detected = append(report.Detected, d)
		if d.ExpiresAt.After(report.Enforced[ip.String()]) {
			if report.Enforced == nil {
				report.Enforced = make(map[string]time.Time)
			}
			report.Enforced[ip.String()] = d.ExpiresAt
		}
	}
	return report, nil
}

func (b *appBanTracker) save() (err error) {
	defer func() { b.dirty = err != nil }()
	if b.file == "" {
		return nil
	}
	if len(b.local) == 0 {
		if err := os.Remove(b.file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(b.file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".bans-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(appBanJournal{b.revision, b.local})
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), b.file)
}

func rejectPublicRequest(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}
