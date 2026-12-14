package service

import (
	"context"
	"sync"
	"time"
)

// ReleaseCheck is what the last check for a newer Release found.
type ReleaseCheck struct {
	// Latest is the newest Release a check found; "" before one has.
	Latest string
	// CheckedAt is when the last check tried, zero before any; Error why
	// it failed, "" when it worked.
	CheckedAt time.Time
	Error     string
}

// UpgradeService knows the newest Release, kept in memory.
type UpgradeService struct {
	releases Releases
	now      func() time.Time

	mu   sync.Mutex
	last ReleaseCheck
}

func NewUpgradeService(releases Releases, now func() time.Time) *UpgradeService {
	return &UpgradeService{releases: releases, now: now}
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
