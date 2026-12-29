package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Only the service uses this marker. It holds when it asked for an
// automatic Upgrade, until it has read how that Upgrade ended.
const automaticUpgradeFile = "upgrade-automatic"

// UpgradeResult is how the last Upgrade ended.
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
	// Latest is the next supported hop when there is a path, otherwise the
	// newest published Release. Keep it as the offer for older API clients.
	Latest string
	Path   []string
	NoPath string
	// CheckedAt is when the last check tried, zero before any; Error why
	// it failed, "" when it worked.
	CheckedAt time.Time
	Error     string
}

// UpgradeStatus is what the Upgrades panel shows.
type UpgradeStatus struct {
	// Running is the running binary's version: a Release, or (devel).
	Running     string
	CantUpgrade domain.CantUpgrade
	Check       ReleaseCheck
	// Newer is whether there is a supported next hop.
	Newer bool
	State domain.UpgradeState
	// WaitingFor is the work a waiting Upgrade waits for.
	WaitingFor UpgradeWork
	// Last is how the last Upgrade ended, nil before any.
	Last      *UpgradeResult
	Automatic bool
}

// requestPoll is how often a Deployment held by a running Upgrade, and
// the wait for an automatic Upgrade's result, look whether the root
// runner is done: a failed Upgrade can leave Pantalan up.
const requestPoll = 10 * time.Second

// upgradeTimeout is pantalan-upgrade.service's TimeoutStartSec
// (install.sh): a request older than that, the root runner never ends.
const upgradeTimeout = 30 * time.Minute

// UpgradeService knows the supported Upgrade path, kept in memory, and asks the
// root runner for an Upgrade when its turn comes, which Turns knows.
type UpgradeService struct {
	releases      Releases
	settings      UpgradeSettings
	runner        UpgradeRunner
	notifications *NotificationService
	turns         *Turns
	// version is the running binary's: a Release, or (devel).
	version string
	now     func() time.Time
	after   func(time.Duration) <-chan time.Time
	log     *slog.Logger
	dataDir string

	mu   sync.Mutex
	last ReleaseCheck
}

type UpgradeDeps struct {
	Releases      Releases
	Settings      UpgradeSettings
	Runner        UpgradeRunner
	Notifications *NotificationService
	// Turns has an Upgrade wait for the work a restart would cut short,
	// and hold or refuse new work; it is told here whether one runs.
	Turns *Turns
	// Version is the running binary's: a Release, or (devel).
	Version string
	Now     func() time.Time
	// After times the looks at whether the root runner is done; nil is
	// time.After.
	After   func(time.Duration) <-chan time.Time
	Log     *slog.Logger
	DataDir string // keeps the automatic Upgrade marker across restarts
}

func NewUpgradeService(d UpgradeDeps) *UpgradeService {
	if d.After == nil {
		d.After = time.After
	}
	s := &UpgradeService{releases: d.Releases, settings: d.Settings, runner: d.Runner, notifications: d.Notifications, turns: d.Turns, version: d.Version, now: d.Now, after: d.After, log: d.Log, dataDir: d.DataDir}
	s.turns.FollowUpgrades(s.running, s.after)
	return s
}

// cantUpgrade says why this install can't Upgrade from the Dashboard, ""
// when it can.
func (s *UpgradeService) cantUpgrade() domain.CantUpgrade {
	switch {
	case !domain.IsRelease(s.version):
		return domain.CantUpgradeDevel
	case !s.runner.Available():
		return domain.CantUpgradeNoUnit
	}
	return ""
}

// Status is what the Upgrades panel shows.
func (s *UpgradeService) Status(ctx context.Context) (UpgradeStatus, error) {
	st := UpgradeStatus{Running: s.version, CantUpgrade: s.cantUpgrade()}
	s.mu.Lock()
	st.Check = s.last
	s.mu.Unlock()
	st.State, st.WaitingFor = s.turns.UpgradeState()
	st.Newer = len(st.Check.Path) > 0
	var err error
	if st.Last, err = s.runner.Result(); err != nil {
		return st, err
	}
	st.Automatic, err = s.settings.AutomaticUpgrades(ctx)
	return st, err
}

func (s *UpgradeService) SetAutomatic(ctx context.Context, on bool) error {
	return s.settings.SetAutomaticUpgrades(ctx, on)
}

// running says whether an Upgrade is asked for and not yet done: the
// request is there until the root runner ends. A request older than
// upgradeTimeout the runner will never end: it is dropped, and the
// Upgrade recorded as failed, so it holds nothing up. Only s.turns calls
// it, one call at a time.
func (s *UpgradeService) running() bool {
	since, pending := s.runner.PendingSince()
	if !pending {
		return false
	}
	if s.now().Sub(since) < upgradeTimeout {
		return true
	}
	to, err := s.runner.DropRequest()
	if err != nil {
		s.log.Error("drop the stale Upgrade request", "err", err)
		return true
	}
	r := UpgradeResult{
		StartedAt: since.UTC(), EndedAt: s.now().UTC(), From: s.version,
		Error: "the root runner didn't end the Upgrade within 30 minutes: see systemctl status pantalan-upgrade.path pantalan-upgrade.service",
	}
	if domain.IsRelease(to) {
		r.To = to
	}
	if err := s.runner.WriteResult(r); err != nil {
		s.log.Error("record the stale Upgrade request", "err", err)
	}
	return false
}

// RequestUpgrade Upgrades to the next supported Release once no Deployment
// builds or starts and no Backup or restore runs: until then it waits,
// and Deployments queue behind it. It returns domain.ErrConflict when it
// can't: see upgradeTo and Turns.Upgrade.
func (s *UpgradeService) RequestUpgrade() error {
	release, err := s.upgradeTo()
	if err != nil {
		return err
	}
	return s.turns.Upgrade(
		func() error { return s.runner.Request(release) },
		func(err error) { s.log.Error("request the Upgrade", "err", err) })
}

// upgradeTo is the Release an Upgrade would go to, or why this install
// can't Upgrade or has none to go to.
func (s *UpgradeService) upgradeTo() (string, error) {
	switch s.cantUpgrade() {
	case domain.CantUpgradeDevel:
		return "", fmt.Errorf("%w: a development build can't be Upgraded", domain.ErrConflict)
	case domain.CantUpgradeNoUnit:
		return "", fmt.Errorf("%w: this install can't Upgrade from the Dashboard until the installer runs once by hand", domain.ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last.NoPath != "" {
		return "", fmt.Errorf("%w: %s", domain.ErrConflict, s.last.NoPath)
	}
	if len(s.last.Path) == 0 {
		return "", fmt.Errorf("%w: no newer Release found to Upgrade to", domain.ErrConflict)
	}
	return s.last.Path[0], nil
}

// CheckReleases finds the supported path now. A failed check keeps the
// previous answer and notifies no one.
func (s *UpgradeService) CheckReleases(ctx context.Context) ReleaseCheck {
	releases, err := s.releases.PublishedReleases(ctx, s.version)
	var check ReleaseCheck
	if err == nil {
		check = findUpgradePath(s.version, releases)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.last.Error = err.Error()
	} else {
		s.last = check
	}
	s.last.CheckedAt = s.now()
	return s.last
}

// Use the shortest path to the highest reachable Release. Accepted edges
// always go forward, so each source has already been considered.
func findUpgradePath(running string, releases []Release) ReleaseCheck {
	slices.SortFunc(releases, func(a, b Release) int {
		switch {
		case domain.NewerRelease(a.Tag, b.Tag):
			return 1
		case domain.NewerRelease(b.Tag, a.Tag):
			return -1
		default:
			return 0
		}
	})
	type hop struct {
		from  string
		steps int
	}
	reachable := map[string]hop{running: {}}
	var latest, target string
	for _, r := range releases {
		latest = r.Tag
		if !domain.NewerRelease(r.Tag, running) {
			continue
		}
		best := hop{}
		for _, from := range r.From {
			prev, ok := reachable[from]
			if ok && (best.steps == 0 || prev.steps+1 < best.steps ||
				(prev.steps+1 == best.steps && domain.NewerRelease(from, best.from))) {
				best = hop{from: from, steps: prev.steps + 1}
			}
		}
		if best.steps > 0 {
			reachable[r.Tag], target = best, r.Tag
		}
	}
	check := ReleaseCheck{Latest: latest}
	if target != "" {
		check.Path = make([]string, reachable[target].steps)
		for i := len(check.Path) - 1; i >= 0; i-- {
			check.Path[i], target = target, reachable[target].from
		}
		check.Latest = check.Path[0]
	} else if domain.NewerRelease(latest, running) {
		check.NoPath = fmt.Sprintf("No supported Upgrade path from %s to a newer Release. Read the Release notes for %s before attempting an Upgrade.", running, latest)
	}
	return check
}

// RunChecks checks for a newer Release on each tick until ctx ends, and
// with automatic Upgrades on, Upgrades to it. Each tick first reads how
// an automatic Upgrade ended, for a failed one that left Pantalan up;
// while one is asked for, it also looks every requestPoll, so its result
// is read once the root runner ends it, after the restart too.
func (s *UpgradeService) RunChecks(ctx context.Context, ticks <-chan time.Time) {
	for {
		var poll <-chan time.Time
		if _, err := os.Stat(filepath.Join(s.dataDir, automaticUpgradeFile)); err == nil {
			poll = s.after(requestPoll)
		}
		select {
		case <-ticks:
			s.ReadAutomaticUpgrade(ctx)
			s.upgradeAutomatically(ctx, s.CheckReleases(ctx))
		case <-poll:
			s.ReadAutomaticUpgrade(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// busy says whether an Upgrade waits or runs.
func (s *UpgradeService) busy() bool {
	state, _ := s.turns.UpgradeState()
	return state != domain.UpgradeIdle
}

// upgradeAutomatically asks for an Upgrade to the next supported Release,
// when automatic Upgrades are on and it can.
func (s *UpgradeService) upgradeAutomatically(ctx context.Context, check ReleaseCheck) {
	if _, err := s.upgradeTo(); check.Error != "" || err != nil || s.busy() {
		return
	}
	on, err := s.settings.AutomaticUpgrades(ctx)
	if err != nil {
		s.log.Error("automatic Upgrade: read the setting", "err", err)
	}
	if !on {
		return
	}
	// The runner may have finished during the release check. Consume its
	// result before replacing the marker for the next request.
	s.ReadAutomaticUpgrade(ctx)
	// Before the request: the runner's result must start after it.
	marker := filepath.Join(s.dataDir, automaticUpgradeFile)
	if err := os.WriteFile(marker, []byte(s.now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		s.log.Error("automatic Upgrade", "to", check.Latest, "err", err)
		return
	}
	if err := s.RequestUpgrade(); err != nil {
		os.Remove(marker)
		s.log.Error("automatic Upgrade", "to", check.Latest, "err", err)
	}
}

// ReadAutomaticUpgrade reads how the automatic Upgrade asked for ended,
// once the root runner is done with it, and notifies when it failed. An
// Upgrade the Admin started notifies no one: they are watching it.
func (s *UpgradeService) ReadAutomaticUpgrade(ctx context.Context) {
	marker := filepath.Join(s.dataDir, automaticUpgradeFile)
	b, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) || s.busy() {
		return
	}
	defer os.Remove(marker)
	if err != nil {
		s.log.Error("automatic Upgrade: read when it was asked for", "err", err)
		return
	}
	asked, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		s.log.Error("automatic Upgrade: read when it was asked for", "err", err)
		return
	}
	r, err := s.runner.Result()
	if err != nil {
		s.log.Error("automatic Upgrade: read its result", "err", err)
		return
	}
	// An older result is not this Upgrade's: the runner never ran it (a
	// waiting Upgrade is forgotten on a restart).
	if r == nil || r.OK || r.StartedAt.Before(asked) {
		return
	}
	msg := fmt.Sprintf("The automatic Upgrade from %s to %s failed", r.From, r.To)
	if r.Step != "" {
		msg += " at " + r.Step
	}
	subject := domain.NotificationSubject{ID: "upgrade", Name: "Upgrades"}
	// Its marker is gone: a stop now must not lose the Notification.
	if err := s.notifications.Notify(context.WithoutCancel(ctx), domain.NotificationUpgradeFailed, subject, msg+": "+r.Error); err != nil {
		s.log.Error("automatic Upgrade: notify its failure", "err", err)
	}
}
