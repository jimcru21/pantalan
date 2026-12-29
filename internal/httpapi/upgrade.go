package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Upgrade is the body of GET /api/v1/upgrade: the Release Pantalan runs,
// whether this install can Upgrade, and the supported Upgrade path.
type Upgrade struct {
	// Running is the running Release, v1.2.3; for a development build
	// the binary's version, like (devel).
	Running    string `json:"running"`
	CanUpgrade bool   `json:"can_upgrade"`
	// CantUpgradeReason says why it can't; "" when it can.
	CantUpgradeReason domain.CantUpgrade `json:"cant_upgrade_reason" tstype:"domain.CantUpgrade"`
	// Latest is the next supported Release when Newer is true, otherwise
	// the newest published Release, or "" before a successful check.
	Latest string `json:"latest"`
	Newer  bool   `json:"newer"`
	// UpgradePath lists the supported hops in order, not including Running.
	UpgradePath []string `json:"upgrade_path,omitempty"`
	PathError   string   `json:"path_error,omitempty"`
	// Blocker is the current prerequisite for the next Upgrade.
	Blocker *service.UpgradeBlocker `json:"blocker,omitempty" tstype:"{ reason: string; message: string }"`
	// CheckedAt is when Pantalan last checked for a newer Release,
	// missing before its first check; CheckError why that check failed,
	// "" when it worked.
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	CheckError string     `json:"check_error"`
	// State is where an Upgrade is; while it waits, WaitingFor is the
	// work it waits for.
	State      domain.UpgradeState `json:"state" tstype:"domain.UpgradeState"`
	WaitingFor *UpgradeWork        `json:"waiting_for,omitempty"`
	// LastUpgrade is how the last Upgrade ended, missing before any.
	LastUpgrade *UpgradeResult `json:"last_upgrade,omitempty"`
	// Automatic is whether the daily check takes the next supported hop.
	Automatic       bool   `json:"automatic"`
	SuspendedReason string `json:"suspended_reason,omitempty"`
	ResumePending   bool   `json:"resume_pending,omitempty"`
	RecoveryMode    bool   `json:"recovery_mode,omitempty"`
}

// AutomaticUpgrades is the body of PUT /api/v1/upgrade/automatic.
type AutomaticUpgrades struct {
	Automatic bool `json:"automatic"`
}

type ResumeAutomaticUpgrades struct {
	Reason string `json:"reason"`
}

// UpgradeWork is what a waiting Upgrade waits for: the Deployments
// building or starting, and the Backups and restores running.
type UpgradeWork struct {
	Builds   int `json:"builds"`
	Backups  int `json:"backups"`
	Restores int `json:"restores"`
}

// UpgradeResult is how an Upgrade ended.
type UpgradeResult struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// From is the Release Upgraded from; To the one asked for, "" when
	// the request named no Release the root runner accepts.
	From     string `json:"from"`
	To       string `json:"to"`
	OK       bool   `json:"ok"`
	Deferred string `json:"deferred,omitempty"`
	// Error says why it failed or was deferred; Step is the installer's step it failed
	// at, "" when it failed before the installer ran; Log is the end of
	// the installer's output.
	Error string `json:"error"`
	Step  string `json:"step"`
	Log   string `json:"log"`
}

func (h *handler) upgrade(w http.ResponseWriter, r *http.Request) {
	h.writeUpgradeStatus(r.Context(), w, http.StatusOK)
}

// checkReleases checks for a newer Release now. A failed check answers
// 200 too, saying why in check_error.
func (h *handler) checkReleases(w http.ResponseWriter, r *http.Request) {
	h.deps.Upgrades.CheckReleases(r.Context())
	h.writeUpgradeStatus(r.Context(), w, http.StatusOK)
}

// requestUpgrade asks for an Upgrade to the next supported Release.
func (h *handler) requestUpgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Release string `json:"release"`
	}
	// Older API clients request the current offer with an empty body.
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			h.writeError(w, err)
			return
		}
		if !domain.IsRelease(req.Release) {
			h.writeError(w, domain.InvalidField("release", "Supply the confirmed Release tag."))
			return
		}
	}
	if err := h.deps.Upgrades.RequestUpgrade(r.Context(), req.Release); err != nil {
		h.writeError(w, err)
		return
	}
	h.writeUpgradeStatus(r.Context(), w, http.StatusAccepted)
}

// setAutomaticUpgrades turns automatic Upgrades on or off.
func (h *handler) setAutomaticUpgrades(w http.ResponseWriter, r *http.Request) {
	var req AutomaticUpgrades
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Upgrades.SetAutomatic(r.Context(), req.Automatic); err != nil {
		h.writeError(w, err)
		return
	}
	h.writeUpgradeStatus(r.Context(), w, http.StatusOK)
}

func (h *handler) resumeAutomaticUpgrades(w http.ResponseWriter, r *http.Request) {
	var input ResumeAutomaticUpgrades
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Upgrades.ResumeAutomatic(input.Reason); err != nil {
		h.writeError(w, err)
		return
	}
	h.writeUpgradeStatus(r.Context(), w, http.StatusAccepted)
}

func (h *handler) writeUpgradeStatus(ctx context.Context, w http.ResponseWriter, status int) {
	st, err := h.deps.Upgrades.Status(ctx)
	if err != nil {
		h.writeError(w, err)
		return
	}
	u := Upgrade{Running: st.Running, CanUpgrade: st.CantUpgrade == "", CantUpgradeReason: st.CantUpgrade, Latest: st.Check.Latest, Newer: st.Newer, UpgradePath: st.Check.Path, PathError: st.Check.NoPath, Blocker: st.Blocker, CheckError: st.Check.Error, State: st.State, Automatic: st.Automatic, SuspendedReason: st.SuspendedReason, ResumePending: st.ResumePending, RecoveryMode: st.RecoveryMode}
	if !st.Check.CheckedAt.IsZero() {
		u.CheckedAt = &st.Check.CheckedAt
	}
	if st.State == domain.UpgradeWaiting {
		work := UpgradeWork(st.WaitingFor)
		u.WaitingFor = &work
	}
	if st.Last != nil {
		last := UpgradeResult(*st.Last)
		u.LastUpgrade = &last
	}
	h.writeJSON(w, status, u)
}
