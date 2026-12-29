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

const (
	automaticUpgradeBlockerFile  = "upgrade-automatic-blocker"
	automaticUpgradeNotifiedFile = "upgrade-suspension-notified"
)

// UpgradeResult is how the last Upgrade ended.
type UpgradeResult struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// From is the Release Upgraded from; To the one asked for, "" when
	// the request held no Release the runner would accept.
	From string `json:"from"`
	To   string `json:"to"`
	OK   bool   `json:"ok"`
	// Deferred names an unmet prerequisite, not an attempted failure.
	Deferred string `json:"deferred,omitempty"`
	// Error says why it failed or was deferred, Step the installer's step it failed at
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
	// ReceiptExempt is true only for a supported hop into the bootstrap Release.
	ReceiptExempt bool
	// CheckedAt is when the last check tried, zero before any; Error why
	// it failed, "" when it worked.
	CheckedAt time.Time
	Error     string
}

// UpgradeBlocker explains an unmet prerequisite and how to resolve it.
type UpgradeBlocker struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func (b *UpgradeBlocker) Error() string { return b.Message }
func (b *UpgradeBlocker) Unwrap() error { return domain.ErrConflict }

const (
	UpgradePathBlocker      = "upgrade_path"
	UpgradeReceiptBlocker   = "verification_receipt"
	UpgradeSuspendedBlocker = "automatic_suspended"
)

// UpgradeStatus is what the Upgrades panel shows.
type UpgradeStatus struct {
	// Running is the running binary's version: a Release, or (devel).
	Running     string
	CantUpgrade domain.CantUpgrade
	Check       ReleaseCheck
	// Newer is whether there is a supported next hop.
	Newer   bool
	Blocker *UpgradeBlocker
	State   domain.UpgradeState
	// WaitingFor is the work a waiting Upgrade waits for.
	WaitingFor UpgradeWork
	// Last is how the last Upgrade ended, nil before any.
	Last            *UpgradeResult
	Automatic       bool
	SuspendedReason string
	ResumePending   bool
	RecoveryMode    bool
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
	verification  *InstallationBackupVerificationService
	turns         *Turns
	// version is the running binary's: a Release, or (devel).
	version    string
	now        func() time.Time
	after      func(time.Duration) <-chan time.Time
	log        *slog.Logger
	dataDir    string
	recovering bool

	mu   sync.Mutex
	last ReleaseCheck
}

type UpgradeDeps struct {
	Releases      Releases
	Settings      UpgradeSettings
	Runner        UpgradeRunner
	Notifications *NotificationService
	Verification  *InstallationBackupVerificationService
	// Turns has an Upgrade wait for the work a restart would cut short,
	// and hold or refuse new work; it is told here whether one runs.
	Turns *Turns
	// Version is the running binary's: a Release, or (devel).
	Version string
	Now     func() time.Time
	// After times the looks at whether the root runner is done; nil is
	// time.After.
	After        func(time.Duration) <-chan time.Time
	Log          *slog.Logger
	DataDir      string // keeps the automatic Upgrade marker across restarts
	RecoveryMode bool
}

func NewUpgradeService(d UpgradeDeps) *UpgradeService {
	if d.After == nil {
		d.After = time.After
	}
	s := &UpgradeService{releases: d.Releases, settings: d.Settings, runner: d.Runner, notifications: d.Notifications, verification: d.Verification, turns: d.Turns, version: d.Version, now: d.Now, after: d.After, log: d.Log, dataDir: d.DataDir, recovering: d.RecoveryMode}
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
	st := UpgradeStatus{Running: s.version, CantUpgrade: s.cantUpgrade(), Check: s.checkedRelease(), RecoveryMode: s.recovering}
	st.State, st.WaitingFor = s.turns.UpgradeState()
	st.Newer = len(st.Check.Path) > 0
	st.Blocker = s.prerequisite(ctx, st.Check)
	var err error
	if st.Last, err = s.runner.Result(); err != nil {
		return st, err
	}
	st.SuspendedReason, err = s.runner.Suspension()
	if err != nil {
		return st, err
	}
	st.ResumePending = s.runner.ResumePending()
	st.Automatic, err = s.settings.AutomaticUpgrades(ctx)
	return st, err
}

func (s *UpgradeService) SetAutomatic(ctx context.Context, on bool) error {
	if on {
		reason, err := s.runner.Suspension()
		if err != nil {
			return err
		}
		if reason != "" {
			return fmt.Errorf("%w: automatic Upgrades are suspended; explicitly resume them in Upgrades", domain.ErrConflict)
		}
	}
	return s.settings.SetAutomaticUpgrades(ctx, on)
}

func (s *UpgradeService) ResumeAutomatic(reason string) error {
	if s.recovering || s.cantUpgrade() != "" || s.busy() {
		return fmt.Errorf("%w: finish Recovery Mode and any pending Upgrade before resuming automatic Upgrades", domain.ErrConflict)
	}
	return s.runner.RequestResume(reason)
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
// can't start or wait.
func (s *UpgradeService) RequestUpgrade(ctx context.Context, confirmed string) error {
	switch s.cantUpgrade() {
	case domain.CantUpgradeDevel:
		return fmt.Errorf("%w: a development build can't be Upgraded", domain.ErrConflict)
	case domain.CantUpgradeNoUnit:
		return fmt.Errorf("%w: this install can't Upgrade from the Dashboard until the installer runs once by hand", domain.ErrConflict)
	}
	check := s.checkedRelease()
	if confirmed != "" && (len(check.Path) == 0 || check.Latest != confirmed) {
		return &UpgradeBlocker{Reason: UpgradePathBlocker, Message: "The next supported Upgrade step changed. Review the current Release and confirm it again."}
	}
	if blocker := s.prerequisite(ctx, check); blocker != nil {
		return blocker
	}
	if len(check.Path) == 0 {
		return fmt.Errorf("%w: no newer Release found to Upgrade to", domain.ErrConflict)
	}
	return s.queueUpgrade(context.WithoutCancel(ctx), check.Latest, false)
}

func (s *UpgradeService) checkedRelease() ReleaseCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func (s *UpgradeService) prerequisite(ctx context.Context, check ReleaseCheck) *UpgradeBlocker {
	if check.NoPath != "" {
		return &UpgradeBlocker{Reason: UpgradePathBlocker, Message: check.NoPath}
	}
	if len(check.Path) == 0 || check.ReceiptExempt {
		return nil
	}
	return s.receiptBlocker(ctx)
}

func (s *UpgradeService) receiptBlocker(ctx context.Context) *UpgradeBlocker {
	status, err := s.verification.Status(ctx)
	if err != nil {
		s.log.Error("check the Upgrade's Verification receipt", "err", err)
		return &UpgradeBlocker{Reason: "receipt_unavailable", Message: "Pantalan couldn't read the Verification receipt. Check the installation's logs and try again."}
	}
	if status.Valid {
		return nil
	}
	return &UpgradeBlocker{Reason: status.Reason, Message: status.Message + " If the Recovery Kit is lost, replace it, then capture and verify a new Installation Backup."}
}

func (s *UpgradeService) queueUpgrade(ctx context.Context, release string, automatic bool) error {
	return s.turns.Upgrade(func() error {
		if automatic {
			reason, err := s.runner.Suspension()
			if err != nil {
				return err
			}
			if reason != "" {
				return domain.ErrConflict
			}
		}
		check := s.checkedRelease()
		if len(check.Path) == 0 || check.Latest != release {
			return &UpgradeBlocker{Reason: UpgradePathBlocker, Message: "The next supported Upgrade step changed while waiting. Check Releases and request the supported step again."}
		}
		if blocker := s.prerequisite(ctx, check); blocker != nil {
			return blocker
		}
		// The root installer checks its baked path and the installed receipt again.
		return s.runner.Request(release, automatic)
	}, func(err error) {
		var blocker *UpgradeBlocker
		if errors.As(err, &blocker) {
			now := s.now().UTC()
			err = s.runner.WriteResult(UpgradeResult{
				StartedAt: now, EndedAt: now, From: s.version,
				To: release, Deferred: blocker.Reason, Error: blocker.Message,
			})
		}
		if err != nil {
			s.log.Error("request the Upgrade", "err", err)
		}
	})
}

// CheckReleases finds the supported path now. A failed check keeps the
// previous answer and notifies no one.
func (s *UpgradeService) CheckReleases(ctx context.Context) ReleaseCheck {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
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
		from      string
		steps     int
		bootstrap bool
	}
	reachable := map[string]hop{running: {}}
	var latest, target string
	var policyUnavailable bool
	for _, r := range releases {
		latest = r.Tag
		if !domain.NewerRelease(r.Tag, running) {
			continue
		}
		policyUnavailable = policyUnavailable || r.PolicyUnavailable
		best := hop{}
		for _, from := range r.From {
			prev, ok := reachable[from]
			if ok && (best.steps == 0 || prev.steps+1 < best.steps ||
				(prev.steps+1 == best.steps && domain.NewerRelease(from, best.from))) {
				best = hop{from: from, steps: prev.steps + 1, bootstrap: r.Bootstrap}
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
			h := reachable[target]
			if i == 0 {
				check.ReceiptExempt = h.bootstrap
			}
			check.Path[i], target = target, h.from
		}
		check.Latest = check.Path[0]
	} else if domain.NewerRelease(latest, running) {
		check.NoPath = fmt.Sprintf("No supported Upgrade path from %s to a newer Release. Read the Release notes for %s before attempting an Upgrade.", running, latest)
		if policyUnavailable {
			check.NoPath += " Some Release policies could not be verified; check Releases again later."
		}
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
		select {
		case _, ok := <-ticks:
			if !ok {
				return
			}
			s.ReadAutomaticUpgrade(ctx)
			if !s.recovering {
				s.upgradeAutomatically(ctx, s.CheckReleases(ctx))
			}
		case <-s.after(requestPoll):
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
	if check.Error != "" || s.cantUpgrade() != "" || s.busy() {
		return
	}
	on, err := s.settings.AutomaticUpgrades(ctx)
	if err != nil {
		s.log.Error("automatic Upgrade: read the setting", "err", err)
		return
	}
	if !on {
		return
	}
	// The runner may have finished during the release check. Consume its
	// result before replacing the marker for the next request.
	s.ReadAutomaticUpgrade(ctx)
	if reason, err := s.runner.Suspension(); err != nil || reason != "" {
		return
	}
	blocker := s.prerequisite(ctx, check)
	s.noteAutomaticBlocker(ctx, blocker, len(check.Path) != 0)
	if blocker != nil || len(check.Path) == 0 {
		return
	}
	// Before the request: the runner's result must start after it.
	marker := filepath.Join(s.dataDir, automaticUpgradeFile)
	if err := os.WriteFile(marker, []byte(s.now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		s.log.Error("automatic Upgrade", "to", check.Latest, "err", err)
		return
	}
	if err := s.queueUpgrade(ctx, check.Latest, true); err != nil {
		os.Remove(marker)
		if errors.As(err, &blocker) {
			s.noteAutomaticBlocker(ctx, blocker, false)
		} else {
			s.log.Error("automatic Upgrade", "to", check.Latest, "err", err)
		}
	}
}

// Keep the active prerequisite separate from Notifications the Admin can clear.
func (s *UpgradeService) noteAutomaticBlocker(ctx context.Context, blocker *UpgradeBlocker, discoveredPath bool) {
	marker := filepath.Join(s.dataDir, automaticUpgradeBlockerFile)
	previous, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Error("read the automatic Upgrade blocker", "err", err)
		return
	}
	if blocker == nil {
		// Discovery cannot resolve a refusal from the target installer.
		if discoveredPath && (string(previous) == UpgradePathBlocker || string(previous) == UpgradeReceiptBlocker) {
			return
		}
		if err == nil {
			if err := os.Remove(marker); err != nil {
				s.log.Error("clear the automatic Upgrade blocker", "err", err)
			}
		}
		return
	}
	if string(previous) == blocker.Reason {
		return
	}
	subject := domain.NotificationSubject{ID: "upgrade", Name: "Upgrades"}
	message := "Automatic Upgrade deferred. Pantalan will check again daily. " + blocker.Message
	if err := s.notifications.Notify(context.WithoutCancel(ctx), domain.NotificationUpgradeDeferred, subject, message); err != nil {
		s.log.Error("automatic Upgrade: notify its deferral", "err", err)
		return
	}
	if err := os.WriteFile(marker, []byte(blocker.Reason), 0o600); err != nil {
		s.log.Error("record the automatic Upgrade blocker", "err", err)
	}
}

// ReadAutomaticUpgrade publishes durable suspension and automatic deferrals.
func (s *UpgradeService) ReadAutomaticUpgrade(ctx context.Context) {
	s.notifySuspension(ctx)
	if s.recovering {
		return
	}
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
	if r == nil || r.StartedAt.Before(asked) {
		return
	}
	if r.Deferred != "" {
		if r.Deferred == UpgradeSuspendedBlocker {
			return // the durable suspension has its own Notification
		}
		blocker := &UpgradeBlocker{Reason: r.Deferred, Message: r.Error}
		if r.Deferred == UpgradeReceiptBlocker {
			if live := s.receiptBlocker(ctx); live != nil {
				blocker = live
			}
		}
		s.noteAutomaticBlocker(ctx, blocker, false)
		return
	}
	s.noteAutomaticBlocker(ctx, nil, false)
}

func (s *UpgradeService) notifySuspension(ctx context.Context) {
	if s.runner.ResumePending() {
		return
	}
	reason, err := s.runner.Suspension()
	if err != nil {
		s.log.Error("read automatic Upgrade suspension", "err", err)
		return
	}
	marker := filepath.Join(s.dataDir, automaticUpgradeNotifiedFile)
	if reason == "" {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Error("clear the automatic Upgrade suspension notification marker", "err", err)
		}
		return
	}
	if previous, _ := os.ReadFile(marker); string(previous) == reason {
		return
	}
	subject := domain.NotificationSubject{ID: "upgrade", Name: "Upgrades"}
	if err := s.notifications.Notify(context.WithoutCancel(ctx), domain.NotificationUpgradeFailed, subject, "Automatic Upgrades suspended. "+reason); err != nil {
		s.log.Error("notify automatic Upgrade suspension", "err", err)
		return
	}
	if err := os.WriteFile(marker, []byte(reason), 0o600); err != nil {
		s.log.Error("record automatic Upgrade suspension notification", "err", err)
	}
}
