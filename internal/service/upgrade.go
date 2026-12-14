package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/pantalan/pantalan/internal/domain"
)

// The root runner's files in the data directory (ADR 0013): the service
// writes the Release to Upgrade to into the request, which the
// installer's pantalan-upgrade.path unit watches; `pantalan upgrade`, as
// root, clears it once done and leaves how it went in the result.
const (
	UpgradeRequestFile = "upgrade-request"
	UpgradeResultFile  = "upgrade-result.json"
	// automaticUpgradeFile holds when the service asked for an automatic
	// Upgrade, until it has read how that Upgrade ended.
	automaticUpgradeFile = "upgrade-automatic"
)

// UpgradeResult is how the last Upgrade ended, as the root runner leaves
// it in UpgradeResultFile.
type UpgradeResult struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// From is the Release Upgraded from; To the one asked for, "" when
	// the request held no Release the runner would accept.
	From string `json:"from"`
	To   string `json:"to"`
	OK   bool   `json:"ok"`
	// Error says why it failed, Step the installer's step it failed at
	// ("" when it failed before the installer ran), and Log is the end of
	// the installer's output.
	Error string `json:"error"`
	Step  string `json:"step"`
	Log   string `json:"log"`
}

// ReleaseCheck is what the last check for a newer Release found.
type ReleaseCheck struct {
	// Latest is the newest Release a check found; "" before one has.
	Latest string
	// CheckedAt is when the last check tried, zero before any; Error why
	// it failed, "" when it worked.
	CheckedAt time.Time
	Error     string
}

type UpgradeDeps struct {
	Releases      Releases
	Settings      UpgradeSettings
	Notifications *NotificationService
	// Version is the running binary's: a Release, or (devel).
	Version string
	Now     func() time.Time
	DataDir string
	// Unit is the installer's path unit; an install without it can't be
	// Upgraded from the Dashboard.
	Unit string
	Log  *slog.Logger
}

// UpgradeService knows the newest Release, kept in memory, and asks the
// root runner for an Upgrade.
type UpgradeService struct {
	deps UpgradeDeps

	mu   sync.Mutex
	last ReleaseCheck
}

func NewUpgradeService(deps UpgradeDeps) *UpgradeService {
	return &UpgradeService{deps: deps}
}

// release is a plain Release's version; anything else, (devel) or a
// pseudo-version, is a development build.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// CantUpgrade says why this install can't Upgrade: "devel" for a
// development build, "no_unit" for an install without the root runner's
// units; "" when it can.
func (s *UpgradeService) CantUpgrade() string {
	switch {
	case !release.MatchString(s.deps.Version):
		return "devel"
	case !s.HasRunner():
		return "no_unit"
	}
	return ""
}

// Newer says whether latest is a Release this install can Upgrade to.
func (s *UpgradeService) Newer(latest string) bool {
	return s.CantUpgrade() == "" && release.MatchString(latest) && semver.Compare(latest, s.deps.Version) > 0
}

// Automatic says whether the daily check Upgrades to the newest Release.
func (s *UpgradeService) Automatic(ctx context.Context) (bool, error) {
	return s.deps.Settings.AutomaticUpgrades(ctx)
}

func (s *UpgradeService) SetAutomatic(ctx context.Context, on bool) error {
	return s.deps.Settings.SetAutomaticUpgrades(ctx, on)
}

// HasRunner says whether the installer set up the root runner's units.
func (s *UpgradeService) HasRunner() bool {
	_, err := os.Stat(s.deps.Unit)
	return err == nil
}

// Running says whether an Upgrade is asked for and not yet done: the
// request is there until the root runner ends.
func (s *UpgradeService) Running() bool {
	_, err := os.Lstat(filepath.Join(s.deps.DataDir, UpgradeRequestFile))
	return err == nil
}

// RequestUpgrade asks the root runner to Upgrade to release. It returns
// domain.ErrConflict while an Upgrade runs.
func (s *UpgradeService) RequestUpgrade(release string) error {
	tmp, err := os.CreateTemp(s.deps.DataDir, UpgradeRequestFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := fmt.Fprintln(tmp, release); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// A link appears whole, and fails when a request is there already.
	if err := os.Link(tmp.Name(), filepath.Join(s.deps.DataDir, UpgradeRequestFile)); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: an Upgrade is running already", domain.ErrConflict)
	} else if err != nil {
		return err
	}
	return nil
}

// LastUpgrade is how the last Upgrade ended, nil before any: what the
// root runner left in its result file.
func (s *UpgradeService) LastUpgrade() (*UpgradeResult, error) {
	b, err := os.ReadFile(filepath.Join(s.deps.DataDir, UpgradeResultFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r UpgradeResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("read %s: %w", UpgradeResultFile, err)
	}
	return &r, nil
}

// CheckReleases asks for the newest Release now. A failed check keeps the
// Release found before and notifies no one.
func (s *UpgradeService) CheckReleases(ctx context.Context) ReleaseCheck {
	latest, err := s.deps.Releases.LatestRelease(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last.CheckedAt, s.last.Error = s.deps.Now(), ""
	if err != nil {
		s.last.Error = err.Error()
	} else {
		s.last.Latest = latest
	}
	return s.last
}

// LastCheck is what the last check found.
func (s *UpgradeService) LastCheck() ReleaseCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// RunChecks checks for a newer Release on each tick until ctx ends, and
// with automatic Upgrades on, Upgrades to it. Each tick first reads how
// an automatic Upgrade ended, for a failed one that left Pantalan up.
func (s *UpgradeService) RunChecks(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ticks:
			s.ReadAutomaticUpgrade(ctx)
			s.upgradeAutomatically(ctx, s.CheckReleases(ctx))
		case <-ctx.Done():
			return
		}
	}
}

// upgradeAutomatically asks for an Upgrade to the newest Release found,
// when automatic Upgrades are on and it is newer.
func (s *UpgradeService) upgradeAutomatically(ctx context.Context, check ReleaseCheck) {
	if check.Error != "" || !s.Newer(check.Latest) || s.Running() {
		return
	}
	on, err := s.Automatic(ctx)
	if err != nil {
		s.deps.Log.Error("automatic Upgrade: read the setting", "err", err)
	}
	if !on {
		return
	}
	// Before the request: the runner's result must start after it.
	marker := filepath.Join(s.deps.DataDir, automaticUpgradeFile)
	if err := os.WriteFile(marker, []byte(s.deps.Now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		s.deps.Log.Error("automatic Upgrade", "to", check.Latest, "err", err)
		return
	}
	if err := s.RequestUpgrade(check.Latest); err != nil {
		os.Remove(marker)
		s.deps.Log.Error("automatic Upgrade", "to", check.Latest, "err", err)
	}
}

// ReadAutomaticUpgrade reads how the automatic Upgrade asked for ended,
// once the root runner is done with it, and notifies when it failed. An
// Upgrade the Admin started notifies no one: they are watching it.
func (s *UpgradeService) ReadAutomaticUpgrade(ctx context.Context) {
	marker := filepath.Join(s.deps.DataDir, automaticUpgradeFile)
	b, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) || s.Running() {
		return
	}
	defer os.Remove(marker)
	if err != nil {
		s.deps.Log.Error("automatic Upgrade: read when it was asked for", "err", err)
		return
	}
	asked, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		s.deps.Log.Error("automatic Upgrade: read when it was asked for", "err", err)
		return
	}
	r, err := s.LastUpgrade()
	if err != nil {
		s.deps.Log.Error("automatic Upgrade: read its result", "err", err)
		return
	}
	// An older result is not this Upgrade's: the runner never ran it.
	if r == nil || r.OK || r.StartedAt.Before(asked) {
		return
	}
	msg := fmt.Sprintf("The automatic Upgrade from %s to %s failed", r.From, r.To)
	if r.Step != "" {
		msg += " at " + r.Step
	}
	subject := domain.NotificationSubject{ID: "upgrade", Name: "Upgrades"}
	if err := s.deps.Notifications.Notify(ctx, domain.NotificationUpgradeFailed, subject, msg+": "+r.Error); err != nil {
		s.deps.Log.Error("automatic Upgrade: notify its failure", "err", err)
	}
}
