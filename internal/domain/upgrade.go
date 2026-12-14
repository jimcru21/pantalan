package domain

import (
	"regexp"
	"strconv"
)

// release is a Release's version, vX.Y.Z (GLOSSARY.md).
var release = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)

// IsRelease says whether v is a Release's version, like v1.2.3; anything
// else, (devel) or a pseudo-version, is a development build's.
func IsRelease(v string) bool { return release.MatchString(v) }

// NewerRelease says whether Release a comes after Release b; false
// unless both are Releases.
func NewerRelease(a, b string) bool {
	ma, mb := release.FindStringSubmatch(a), release.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		// Out of range, Atoi gives the largest int: still in order.
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// UpgradeState is where an Upgrade of Pantalan is.
type UpgradeState string

const (
	UpgradeIdle UpgradeState = "idle"
	// UpgradeWaiting is an Upgrade waiting for the builds, Backups and
	// restores running to end.
	UpgradeWaiting UpgradeState = "waiting"
	// UpgradeRunning is an Upgrade asked of the root runner, until it is
	// done with it.
	UpgradeRunning UpgradeState = "running"
)

// CantUpgrade says why an install can't Upgrade from the Dashboard; ""
// when it can.
type CantUpgrade string

const (
	// CantUpgradeDevel is a development build: it has no Release to
	// Upgrade from.
	CantUpgradeDevel CantUpgrade = "devel"
	// CantUpgradeNoUnit is an install made before the installer set up
	// the root runner's units; one manual run of the installer adds them.
	CantUpgradeNoUnit CantUpgrade = "no_unit"
)
