package domain

import "time"

const AppBanDuration = 10 * time.Minute

// AppBanDecision is a proxy detection, not an installed copy.
// The App and originating Node are supplied by the receiver.
type AppBanDecision struct {
	IP        string    `json:"ip"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type AppBanPolicy struct {
	Revision int64                `json:"revision"`
	Active   map[string]time.Time `json:"active"`
	Removed  map[string]time.Time `json:"removed"`
}

type AppBanReport struct {
	Detected []AppBanDecision     `json:"detected,omitempty"`
	Enforced map[string]time.Time `json:"enforced,omitempty"`
	Degraded bool                 `json:"degraded,omitempty"`
}

type AppBanOccurrence struct {
	AppBanDecision
	Revision int64
}

// AppBanState is keyed by App, then normalized IP. Origins are supplied by
// the authenticated App Node; an IP on another App is a separate scope.
type AppBanState map[string]map[string]AppBanRecord

type AppBanRecord struct {
	Origin   string
	Decision AppBanOccurrence
	Targets  map[string]time.Time
	Removed  time.Time
}

func (r AppBanRecord) Active(revision int64, now time.Time) bool {
	d := r.Decision
	return d.Revision == revision && d.ExpiresAt.After(now) && d.StartedAt.After(r.Removed)
}
