package proxy

import (
	"math/bits"
	"net/netip"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const clientIdle = 5 * time.Minute

type appLimiter struct {
	policy   domain.AppRateLimit
	revision int64

	mu       sync.Mutex
	clients  map[netip.Addr]bucket
	overflow bucket
	expiry   *time.Timer
	retired  bool
}

type bucket struct {
	last     time.Time
	tokens   uint64
	fraction uint64 // billionths of a token
}

func (l *appLimiter) allow(ip netip.Addr, cap int) (allowed, tracked bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b, tracked := l.clients[ip]
	if !tracked && len(l.clients) >= cap {
		return l.overflow.take(now, l.policy), false
	}
	if l.clients == nil {
		l.clients = make(map[netip.Addr]bucket)
		if !l.retired {
			l.expiry = time.AfterFunc(clientIdle, l.expire)
		}
	}
	if tracked && now.Sub(b.last) >= clientIdle {
		b = bucket{}
	}
	ok := b.take(now, l.policy)
	l.clients[ip] = b
	return ok, true
}

// expire reclaims idle entries even while the Node is disconnected.
func (l *appLimiter) expire() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retired {
		return
	}
	now := time.Now()
	for ip, b := range l.clients {
		if now.Sub(b.last) >= clientIdle {
			delete(l.clients, ip)
		}
	}
	if len(l.clients) == 0 {
		l.clients, l.expiry = nil, nil
	} else {
		l.expiry.Reset(time.Minute)
	}
}

func (l *appLimiter) retire() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.retired = true
	if l.expiry != nil {
		l.expiry.Stop()
		l.expiry = nil
	}
}

func (b *bucket) take(now time.Time, policy domain.AppRateLimit) bool {
	burst := uint64(policy.Burst)
	if b.last.IsZero() {
		b.tokens = burst
	} else {
		// Use whole tokens and a fractional remainder so even a large burst
		// can be decremented exactly, and repeated rejections retain refill.
		hi, lo := bits.Mul64(uint64(now.Sub(b.last)), uint64(policy.RequestsPerSecond))
		lo, carry := bits.Add64(lo, b.fraction, 0)
		hi += carry
		const second = uint64(time.Second)
		if hi < second {
			added, fraction := bits.Div64(hi, lo, second)
			if added < burst-b.tokens {
				b.tokens += added
				b.fraction = fraction
			} else {
				b.tokens, b.fraction = burst, 0
			}
		} else {
			b.tokens, b.fraction = burst, 0
		}
	}
	b.last = now
	if b.tokens == 0 {
		return false
	}
	b.tokens--
	return true
}

func (p *Proxy) recordRejection(app string) {
	p.rejectMu.Lock()
	defer p.rejectMu.Unlock()
	if p.rejected == nil {
		p.rejected = make(map[string]uint64)
	}
	p.rejected[app]++
	if p.rejected[app] == 1 {
		time.AfterFunc(time.Minute, func() {
			p.rejectMu.Lock()
			count := p.rejected[app]
			delete(p.rejected, app)
			p.rejectMu.Unlock()
			p.log.Warn("App requests rate limited", "app", app, "rejected_requests", count)
		})
	}
}
