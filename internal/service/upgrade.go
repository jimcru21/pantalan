package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// UpgradeWork is the work an Upgrade waits for: the Deployments
// building or starting, and the Backups and restores running.
type UpgradeWork struct {
	Builds, Backups, Restores int
}

// requestPoll is how often a Deployment held by a running Upgrade looks
// whether the root runner is done: a failed Upgrade can leave Pantalan up.
const requestPoll = 10 * time.Second

var errUpgrading = fmt.Errorf("%w: an Upgrade of Pantalan is running; wait for it to end", domain.ErrConflict)

// UpgradeService knows the newest Release, kept in memory, and asks the
// root runner for an Upgrade once the work it waits for has ended.
type UpgradeService struct {
	releases      Releases
	settings      UpgradeSettings
	notifications *NotificationService
	// version is the running binary's: a Release, or (devel).
	version string
	now     func() time.Time
	after   func(time.Duration) <-chan time.Time
	log     *slog.Logger
	dataDir string
	// unit is the installer's path unit; an install without it can't be
	// Upgraded from the Dashboard.
	unit string

	mu   sync.Mutex
	last ReleaseCheck
	// waiting is the Release an Upgrade waits to go to, "" when none
	// waits; work is what runs now.
	waiting string
	work    UpgradeWork
	// changed is closed, and replaced, when waiting ends.
	changed chan struct{}
}

type UpgradeDeps struct {
	Releases      Releases
	Settings      UpgradeSettings
	Notifications *NotificationService
	// Version is the running binary's: a Release, or (devel).
	Version string
	Now     func() time.Time
	// After times a held Deployment's look at the request; nil is
	// time.After.
	After   func(time.Duration) <-chan time.Time
	Log     *slog.Logger
	DataDir string
	// Unit is the installer's path unit; an install without it can't be
	// Upgraded from the Dashboard.
	Unit string
}

func NewUpgradeService(d UpgradeDeps) *UpgradeService {
	if d.After == nil {
		d.After = time.After
	}
	return &UpgradeService{releases: d.Releases, settings: d.Settings, notifications: d.Notifications, version: d.Version, now: d.Now, after: d.After, log: d.Log, dataDir: d.DataDir, unit: d.Unit, changed: make(chan struct{})}
}

// release is a plain Release's version; anything else, (devel) or a
// pseudo-version, is a development build.
var release = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// CantUpgrade says why this install can't Upgrade: "devel" for a
// development build, "no_unit" for an install without the root runner's
// units; "" when it can.
func (s *UpgradeService) CantUpgrade() string {
	switch {
	case !release.MatchString(s.version):
		return "devel"
	case !s.HasRunner():
		return "no_unit"
	}
	return ""
}

// Newer says whether latest is a Release this install can Upgrade to.
func (s *UpgradeService) Newer(latest string) bool {
	return s.CantUpgrade() == "" && release.MatchString(latest) && semver.Compare(latest, s.version) > 0
}

// Automatic says whether the daily check Upgrades to the newest Release.
func (s *UpgradeService) Automatic(ctx context.Context) (bool, error) {
	return s.settings.AutomaticUpgrades(ctx)
}

func (s *UpgradeService) SetAutomatic(ctx context.Context, on bool) error {
	return s.settings.SetAutomaticUpgrades(ctx, on)
}

// HasRunner says whether the installer set up the root runner's units.
func (s *UpgradeService) HasRunner() bool {
	_, err := os.Stat(s.unit)
	return err == nil
}

// Running says whether an Upgrade is asked for and not yet done: the
// request is there until the root runner ends.
func (s *UpgradeService) Running() bool {
	_, err := os.Lstat(filepath.Join(s.dataDir, UpgradeRequestFile))
	return err == nil
}

// Waiting says what a waiting Upgrade waits for; ok is false when none
// waits.
func (s *UpgradeService) Waiting() (work UpgradeWork, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.work, s.waiting != ""
}

// RequestUpgrade Upgrades to release once no Deployment builds or starts
// and no Backup or restore runs: until then it waits, and Deployments
// queue behind it. It returns domain.ErrConflict while an Upgrade waits
// or runs.
func (s *UpgradeService) RequestUpgrade(release string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting != "" || s.Running() {
		return fmt.Errorf("%w: an Upgrade is waiting or running already", domain.ErrConflict)
	}
	s.waiting = release
	return s.startIfIdle()
}

// startIfIdle asks the root runner for the waiting Upgrade once nothing
// it waits for runs. s.mu must be held.
func (s *UpgradeService) startIfIdle() error {
	if s.waiting == "" || s.work != (UpgradeWork{}) {
		return nil
	}
	release := s.waiting
	s.waiting = ""
	close(s.changed)
	s.changed = make(chan struct{})
	return s.writeRequest(release)
}

// deploying holds a Deployment while an Upgrade waits or runs, saying so
// in logs, then counts it as building until done. It returns ctx's error
// if ctx ends first. A nil s holds nothing.
func (s *UpgradeService) deploying(ctx context.Context, logs io.Writer) (done func(), err error) {
	if s == nil {
		return func() {}, nil
	}
	for said := false; ; said = true {
		s.mu.Lock()
		if s.waiting == "" && !s.Running() {
			s.work.Builds++
			s.mu.Unlock()
			return func() { s.end(&s.work.Builds) }, nil
		}
		changed := s.changed
		s.mu.Unlock()
		if !said {
			fmt.Fprintln(logs, "==> waiting for the Upgrade of Pantalan to end")
		}
		select {
		case <-changed:
		case <-s.after(requestPoll):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// begin counts a Backup or restore starting, *n of s.work; it returns
// errUpgrading once an Upgrade runs. end counts it ended. A nil s
// counts nothing.
func (s *UpgradeService) begin(n func(*UpgradeWork) *int) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Running() {
		return errUpgrading
	}
	*n(&s.work)++
	return nil
}

func (s *UpgradeService) endWork(n func(*UpgradeWork) *int) {
	if s != nil {
		s.end(n(&s.work))
	}
}

func workBackups(w *UpgradeWork) *int  { return &w.Backups }
func workRestores(w *UpgradeWork) *int { return &w.Restores }

// end counts one of *n ended, and starts a waiting Upgrade if that was
// the last work it waited for.
func (s *UpgradeService) end(n *int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*n--
	if err := s.startIfIdle(); err != nil {
		s.log.Error("request the Upgrade", "err", err)
	}
}

// writeRequest writes the request the root runner watches for.
func (s *UpgradeService) writeRequest(release string) error {
	tmp, err := os.CreateTemp(s.dataDir, UpgradeRequestFile+".*")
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
	if err := os.Link(tmp.Name(), filepath.Join(s.dataDir, UpgradeRequestFile)); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: an Upgrade is running already", domain.ErrConflict)
	} else if err != nil {
		return err
	}
	return nil
}

// LastUpgrade is how the last Upgrade ended, nil before any: what the
// root runner left in its result file.
func (s *UpgradeService) LastUpgrade() (*UpgradeResult, error) {
	b, err := os.ReadFile(filepath.Join(s.dataDir, UpgradeResultFile))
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
	latest, err := s.releases.LatestRelease(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last.CheckedAt, s.last.Error = s.now(), ""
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

// busy says whether an Upgrade waits or runs.
func (s *UpgradeService) busy() bool {
	_, waiting := s.Waiting()
	return waiting || s.Running()
}

// upgradeAutomatically asks for an Upgrade to the newest Release found,
// when automatic Upgrades are on and it is newer.
func (s *UpgradeService) upgradeAutomatically(ctx context.Context, check ReleaseCheck) {
	if check.Error != "" || !s.Newer(check.Latest) || s.busy() {
		return
	}
	on, err := s.Automatic(ctx)
	if err != nil {
		s.log.Error("automatic Upgrade: read the setting", "err", err)
	}
	if !on {
		return
	}
	// Before the request: the runner's result must start after it.
	marker := filepath.Join(s.dataDir, automaticUpgradeFile)
	if err := os.WriteFile(marker, []byte(s.now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		s.log.Error("automatic Upgrade", "to", check.Latest, "err", err)
		return
	}
	if err := s.RequestUpgrade(check.Latest); err != nil {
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
	r, err := s.LastUpgrade()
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
	if err := s.notifications.Notify(ctx, domain.NotificationUpgradeFailed, subject, msg+": "+r.Error); err != nil {
		s.log.Error("automatic Upgrade: notify its failure", "err", err)
	}
}
