package domain

import "time"

const AppBanDuration = 10 * time.Minute

// AppBanRevision changes on opt-in or opt-out; odd revisions enable detection.
type AppBanRevision int64

func (r AppBanRevision) Enabled() bool { return r&1 != 0 }

func (r AppBanRevision) Disabled() AppBanRevision { return r &^ 1 }

func (r AppBanRevision) WithEnabled(enabled bool) AppBanRevision {
	if enabled != r.Enabled() {
		return r + 1
	}
	return r
}

// AppBanDecision is a proxy detection, not an installed copy.
// The App and originating Node are supplied by the receiver.
type AppBanDecision struct {
	IP        string    `json:"ip"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type AppBanPolicy struct {
	Revision     AppBanRevision       `json:"revision"`
	Active       map[string]time.Time `json:"active"`
	Removed      map[string]time.Time `json:"removed"`
	Quiesce      bool                 `json:"quiesce,omitempty"`
	ReportBefore time.Time            `json:"report_before,omitzero"`
}

type AppBanReport struct {
	Detected []AppBanDecision     `json:"detected,omitempty"`
	Enforced map[string]time.Time `json:"enforced,omitempty"`
	Degraded bool                 `json:"degraded,omitempty"`
	Quiesced bool                 `json:"quiesced,omitempty"`
}

type AppBanOccurrence struct {
	AppBanDecision
	Revision AppBanRevision
}

type AppBanState struct {
	// App -> normalized IP. Origins come from the authenticated App Node.
	Records map[string]map[string]AppBanRecord
	// App -> former App Node, until its last detections can be reconciled.
	Retired map[string]map[string]AppBanRetirement `json:",omitempty"`
}

type AppBanRetirement struct {
	Revision AppBanRevision
	Cutoff   time.Time
}

type AppBanRecord struct {
	Origin   string
	Decision AppBanOccurrence
	Targets  map[string]time.Time
	Removed  time.Time
}

func (r AppBanRecord) Active(revision AppBanRevision, now time.Time) bool {
	d := r.Decision
	return d.Revision == revision && d.ExpiresAt.After(now) && d.StartedAt.After(r.Removed)
}
