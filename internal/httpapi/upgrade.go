package httpapi

import (
	"fmt"
	"net/http"
	"regexp"
	"time"

	"golang.org/x/mod/semver"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Upgrade is the body of GET /api/v1/upgrade: the Release Pantalan runs,
// whether this install can Upgrade, and the newest Release found.
type Upgrade struct {
	// Running is the running Release, v1.2.3; for a development build
	// the binary's version, like (devel).
	Running    string `json:"running"`
	CanUpgrade bool   `json:"can_upgrade"`
	// CantUpgradeReason says why it can't: "devel" for a development
	// build, "no_unit" for an install made before the installer set up
	// the root runner's units (one manual run of the installer adds
	// them); "" when it can.
	CantUpgradeReason string `json:"cant_upgrade_reason"`
	// Latest is the newest Release a check found, "" before one has;
	// Newer is whether it is newer than Running, a Release.
	Latest string `json:"latest"`
	Newer  bool   `json:"newer"`
	// CheckedAt is when Pantalan last checked for a newer Release,
	// missing before its first check; CheckError why that check failed,
	// "" when it worked.
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	CheckError string     `json:"check_error"`
	// State is "waiting" while an Upgrade waits for the work in
	// WaitingFor to end, "running" from then until the root runner is
	// done with it, else "idle".
	State      string       `json:"state"`
	WaitingFor *UpgradeWork `json:"waiting_for,omitempty"`
	// LastUpgrade is how the last Upgrade ended, missing before any.
	LastUpgrade *UpgradeResult `json:"last_upgrade,omitempty"`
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
	From string `json:"from"`
	To   string `json:"to"`
	OK   bool   `json:"ok"`
	// Error says why it failed; Step is the installer's step it failed
	// at, "" when it failed before the installer ran; Log is the end of
	// the installer's output.
	Error string `json:"error"`
	Step  string `json:"step"`
	Log   string `json:"log"`
}

// release is a plain Release's version; anything else, (devel) or a
// pseudo-version, is a development build.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func (h *handler) upgrade(w http.ResponseWriter, _ *http.Request) {
	h.writeUpgradeState(w, http.StatusOK, h.deps.Upgrades.LastCheck())
}

// checkReleases checks for a newer Release now. A failed check answers
// 200 too, saying why in check_error.
func (h *handler) checkReleases(w http.ResponseWriter, r *http.Request) {
	h.writeUpgradeState(w, http.StatusOK, h.deps.Upgrades.CheckReleases(r.Context()))
}

// requestUpgrade asks for an Upgrade to the newest Release found.
func (h *handler) requestUpgrade(w http.ResponseWriter, _ *http.Request) {
	check := h.deps.Upgrades.LastCheck()
	u := h.upgradeState(check)
	var err error
	switch {
	case u.CantUpgradeReason == "devel":
		err = fmt.Errorf("%w: a development build can't be Upgraded", domain.ErrConflict)
	case u.CantUpgradeReason == "no_unit":
		err = fmt.Errorf("%w: this install can't Upgrade from the Dashboard until the installer runs once by hand", domain.ErrConflict)
	case !u.Newer:
		err = fmt.Errorf("%w: no newer Release found to Upgrade to", domain.ErrConflict)
	default:
		err = h.deps.Upgrades.RequestUpgrade(check.Latest)
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeUpgradeState(w, http.StatusAccepted, check)
}

func (h *handler) writeUpgradeState(w http.ResponseWriter, status int, check service.ReleaseCheck) {
	u := h.upgradeState(check)
	last, err := h.deps.Upgrades.LastUpgrade()
	if err != nil {
		h.writeError(w, err)
		return
	}
	if last != nil {
		r := UpgradeResult(*last)
		u.LastUpgrade = &r
	}
	h.writeJSON(w, status, u)
}

func (h *handler) upgradeState(check service.ReleaseCheck) Upgrade {
	u := Upgrade{Running: h.deps.Version, CanUpgrade: true, Latest: check.Latest, CheckError: check.Error, State: "idle"}
	switch {
	case !release.MatchString(u.Running):
		u.CanUpgrade, u.CantUpgradeReason = false, "devel"
	case !h.deps.Upgrades.HasRunner():
		u.CanUpgrade, u.CantUpgradeReason = false, "no_unit"
	}
	if work, ok := h.deps.Upgrades.Waiting(); ok {
		w := UpgradeWork(work)
		u.State, u.WaitingFor = "waiting", &w
	} else if h.deps.Upgrades.Running() {
		u.State = "running"
	}
	u.Newer = u.CanUpgrade && release.MatchString(u.Latest) && semver.Compare(u.Latest, u.Running) > 0
	if !check.CheckedAt.IsZero() {
		u.CheckedAt = &check.CheckedAt
	}
	return u
}
