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
	"strings"
	"sync"
	"time"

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

// work is a kind of work an Upgrade waits for, counted in UpgradeWork.
type work int

const (
	workBuild work = iota
	workBackup
	workRestore
)

func (w *UpgradeWork) count(k work) *int {
	switch k {
	case workBuild:
		return &w.Builds
	case workBackup:
		return &w.Backups
	}
	return &w.Restores
}

// UpgradeStatus is what the Upgrades panel shows.
type UpgradeStatus struct {
	// Running is the running binary's version: a Release, or (devel).
	Running     string
	CantUpgrade domain.CantUpgrade
	Check       ReleaseCheck
	// Newer is whether Check.Latest is newer than Running, a Release.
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

// cantUpgrade says why this install can't Upgrade from the Dashboard, ""
// when it can.
func (s *UpgradeService) cantUpgrade() domain.CantUpgrade {
	switch {
	case !domain.IsRelease(s.version):
		return domain.CantUpgradeDevel
	case !s.hasRunner():
		return domain.CantUpgradeNoUnit
	}
	return ""
}

// Status is what the Upgrades panel shows.
func (s *UpgradeService) Status(ctx context.Context) (UpgradeStatus, error) {
	st := UpgradeStatus{Running: s.version, CantUpgrade: s.cantUpgrade(), State: domain.UpgradeIdle}
	s.mu.Lock()
	st.Check, st.WaitingFor = s.last, s.work
	if s.waiting != "" {
		st.State = domain.UpgradeWaiting
	} else if s.running() {
		st.State = domain.UpgradeRunning
	}
	s.mu.Unlock()
	st.Newer = domain.NewerRelease(st.Check.Latest, s.version)
	var err error
	if st.Last, err = s.lastUpgrade(); err != nil {
		return st, err
	}
	st.Automatic, err = s.settings.AutomaticUpgrades(ctx)
	return st, err
}

func (s *UpgradeService) SetAutomatic(ctx context.Context, on bool) error {
	return s.settings.SetAutomaticUpgrades(ctx, on)
}

// hasRunner says whether the installer set up the root runner's units.
func (s *UpgradeService) hasRunner() bool {
	_, err := os.Stat(s.unit)
	return err == nil
}

// running says whether an Upgrade is asked for and not yet done: the
// request is there until the root runner ends. A request older than
// upgradeTimeout the runner will never end: it is dropped, and the
// Upgrade recorded as failed, so it holds nothing up.
func (s *UpgradeService) running() bool {
	path := filepath.Join(s.dataDir, UpgradeRequestFile)
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if s.now().Sub(fi.ModTime()) < upgradeTimeout {
		return true
	}
	b, _ := os.ReadFile(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Error("drop the stale Upgrade request", "err", err)
		return true
	}
	r := UpgradeResult{StartedAt: fi.ModTime().UTC(), EndedAt: s.now().UTC(), From: s.version,
		Error: "the root runner didn't end the Upgrade within 30 minutes: see systemctl status pantalan-upgrade.path pantalan-upgrade.service"}
	if to := strings.TrimSpace(string(b)); domain.IsRelease(to) {
		r.To = to
	}
	if err := WriteUpgradeResult(s.dataDir, r); err != nil {
		s.log.Error("record the stale Upgrade request", "err", err)
	}
	return false
}

// RequestUpgrade Upgrades to the newest Release found once no Deployment
// builds or starts and no Backup or restore runs: until then it waits,
// and Deployments queue behind it. It returns domain.ErrConflict when it
// can't: see refuse.
func (s *UpgradeService) RequestUpgrade() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refuse(); err != nil {
		return err
	}
	s.waiting = s.last.Latest
	return s.startIfIdle()
}

// refuse says why no Upgrade can start now, nil when one can. s.mu must
// be held.
func (s *UpgradeService) refuse() error {
	switch s.cantUpgrade() {
	case domain.CantUpgradeDevel:
		return fmt.Errorf("%w: a development build can't be Upgraded", domain.ErrConflict)
	case domain.CantUpgradeNoUnit:
		return fmt.Errorf("%w: this install can't Upgrade from the Dashboard until the installer runs once by hand", domain.ErrConflict)
	}
	switch {
	case !domain.NewerRelease(s.last.Latest, s.version):
		return fmt.Errorf("%w: no newer Release found to Upgrade to", domain.ErrConflict)
	case s.waiting != "" || s.running():
		return fmt.Errorf("%w: an Upgrade is waiting or running already", domain.ErrConflict)
	}
	return nil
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
		if s.waiting == "" && !s.running() {
			s.work.Builds++
			s.mu.Unlock()
			return func() { s.end(workBuild) }, nil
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

// begin counts work k starting; it returns errUpgrading once an Upgrade
// runs, since the restart would cut the work short. A nil s counts
// nothing.
func (s *UpgradeService) begin(k work) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running() {
		return errUpgrading
	}
	*s.work.count(k)++
	return nil
}

// end counts work k ended, and starts a waiting Upgrade if that was the
// last work it waited for. A nil s counts nothing.
func (s *UpgradeService) end(k work) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.work.count(k)--
	if err := s.startIfIdle(); err != nil {
		s.log.Error("request the Upgrade", "err", err)
	}
}

// writeRequest writes the request the root runner watches for.
func (s *UpgradeService) writeRequest(release string) error {
	tmp, err := writeTemp(s.dataDir, UpgradeRequestFile, []byte(release+"\n"))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	// A link appears whole, and fails when a request is there already.
	if err := os.Link(tmp, filepath.Join(s.dataDir, UpgradeRequestFile)); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: an Upgrade is running already", domain.ErrConflict)
	} else if err != nil {
		return err
	}
	return nil
}

// WriteUpgradeResult replaces the result file whole, under a new name
// first: the directory is the service's, so the root runner never writes
// through a name it planted (a symlink, say).
func WriteUpgradeResult(dir string, r UpgradeResult) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := writeTemp(dir, UpgradeResultFile, b)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, filepath.Join(dir, UpgradeResultFile))
}

// writeTemp writes b to a new file in dir named after name, readable by
// all (the root runner and the service are different users), and returns
// its path, for the caller to put in place whole.
func writeTemp(dir, name string, b []byte) (string, error) {
	f, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// lastUpgrade is how the last Upgrade ended, nil before any: what the
// root runner left in its result file.
func (s *UpgradeService) lastUpgrade() (*UpgradeResult, error) {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waiting != "" || s.running()
}

// upgradeAutomatically asks for an Upgrade to the newest Release found,
// when automatic Upgrades are on and it can.
func (s *UpgradeService) upgradeAutomatically(ctx context.Context, check ReleaseCheck) {
	s.mu.Lock()
	refused := s.refuse()
	s.mu.Unlock()
	if check.Error != "" || refused != nil {
		return
	}
	on, err := s.settings.AutomaticUpgrades(ctx)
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
	r, err := s.lastUpgrade()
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
