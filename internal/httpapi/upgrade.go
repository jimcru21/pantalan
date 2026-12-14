package httpapi

import (
	"net/http"
	"regexp"
	"time"

	"golang.org/x/mod/semver"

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
	// build; "" when it can.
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
}

// release is a plain Release's version; anything else, (devel) or a
// pseudo-version, is a development build.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func (h *handler) upgrade(w http.ResponseWriter, _ *http.Request) {
	h.writeJSON(w, http.StatusOK, h.upgradeState(h.deps.Upgrades.LastCheck()))
}

// checkReleases checks for a newer Release now. A failed check answers
// 200 too, saying why in check_error.
func (h *handler) checkReleases(w http.ResponseWriter, r *http.Request) {
	h.writeJSON(w, http.StatusOK, h.upgradeState(h.deps.Upgrades.CheckReleases(r.Context())))
}

func (h *handler) upgradeState(check service.ReleaseCheck) Upgrade {
	u := Upgrade{Running: h.deps.Version, CanUpgrade: true, Latest: check.Latest, CheckError: check.Error}
	if !release.MatchString(u.Running) {
		u.CanUpgrade, u.CantUpgradeReason = false, "devel"
	}
	u.Newer = u.CanUpgrade && release.MatchString(u.Latest) && semver.Compare(u.Latest, u.Running) > 0
	if !check.CheckedAt.IsZero() {
		u.CheckedAt = &check.CheckedAt
	}
	return u
}
