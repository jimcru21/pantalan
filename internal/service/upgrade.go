package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// UpgradeService knows the newest Release, kept in memory, and asks the
// root runner for an Upgrade.
type UpgradeService struct {
	releases Releases
	now      func() time.Time
	dataDir  string
	// unit is the installer's path unit; an install without it can't be
	// Upgraded from the Dashboard.
	unit string

	mu   sync.Mutex
	last ReleaseCheck
}

func NewUpgradeService(releases Releases, now func() time.Time, dataDir, unit string) *UpgradeService {
	return &UpgradeService{releases: releases, now: now, dataDir: dataDir, unit: unit}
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

// RequestUpgrade asks the root runner to Upgrade to release. It returns
// domain.ErrConflict while an Upgrade runs.
func (s *UpgradeService) RequestUpgrade(release string) error {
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

// RunChecks checks for a newer Release on each tick until ctx ends.
func (s *UpgradeService) RunChecks(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ticks:
			s.CheckReleases(ctx)
		case <-ctx.Done():
			return
		}
	}
}
