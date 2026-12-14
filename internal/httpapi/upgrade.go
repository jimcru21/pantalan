package httpapi

import (
	"net/http"
	"regexp"
)

// Upgrade is the body of GET /api/v1/upgrade: the Release Pantalan runs
// and whether this install can Upgrade.
type Upgrade struct {
	// Running is the running Release, v1.2.3; for a development build
	// the binary's version, like (devel).
	Running    string `json:"running"`
	CanUpgrade bool   `json:"can_upgrade"`
	// CantUpgradeReason says why it can't: "devel" for a development
	// build; "" when it can.
	CantUpgradeReason string `json:"cant_upgrade_reason"`
}

// release is a plain Release's version; anything else, (devel) or a
// pseudo-version, is a development build.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func (h *handler) upgrade(w http.ResponseWriter, _ *http.Request) {
	u := Upgrade{Running: h.deps.Version, CanUpgrade: true}
	if !release.MatchString(u.Running) {
		u.CanUpgrade, u.CantUpgradeReason = false, "devel"
	}
	h.writeJSON(w, http.StatusOK, u)
}
