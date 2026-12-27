package service

import (
	"context"
	"errors"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// backupHour is when the daily Backup is due, by the server's clock.
const backupHour = 2

// RunSchedule takes the daily Backups until ctx ends: it checks at once,
// so a Backup missed while Pantalan was down is taken at its start, then
// on each tick (once a minute). Databases due are backed up one after
// another.
func (s *DatabaseService) RunSchedule(ctx context.Context, ticks <-chan time.Time) {
	s.backUpDue(ctx)
	for {
		select {
		case at, ok := <-ticks:
			if !ok {
				return
			}
			// A zero tick lets callers wait for an in-flight check without starting another.
			if !at.IsZero() {
				s.backUpDue(ctx)
			}
		case <-ctx.Done():
			return
		}
	}
}

// backUpDue takes a scheduled Backup of each Database whose daily Backup
// is on and which has had no scheduled attempt since the last 02:00, so a
// new Database's first is taken once it runs. A Database whose engine has
// no Backups is skipped. One that can't start it
// notifies, unless it is starting or busy with a Backup or a restore,
// or an Upgrade of Pantalan or exclusive work on its App Node, which
// the next check tries again, or deleted.
func (s *DatabaseService) backUpDue(ctx context.Context) {
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		s.deps.Log.Error("list databases for the daily backups", "err", err)
		return
	}
	since := lastBackupHour(s.deps.Now())
	for _, listed := range dbs {
		if ctx.Err() != nil {
			return
		}
		if !hasBackups(listed) || !listed.DailyBackups || listed.State == domain.DatabaseStarting || !s.dueSince(ctx, listed.ID, since) {
			continue
		}
		db, _, take, err := s.startBackup(ctx, listed.ID, domain.BackupScheduled)
		switch {
		case errors.Is(err, errNotUp):
			s.notify(domain.NotificationBackupFailed, listed, "couldn't start its scheduled Backup: it isn't running")
			continue
		case errors.Is(err, errUpgrading):
			s.deps.Log.Info("scheduled Backup skipped while an Upgrade of Pantalan runs; the next check takes it", "database", listed.ID)
			continue
		case errors.Is(err, errNodeBusy):
			s.deps.Log.Info("scheduled Backup skipped while its App Node is busy; the next check takes it", "database", listed.ID)
			continue
		case errors.Is(err, errBackingUp), errors.Is(err, errRestoring), errors.Is(err, errRestoreUnconfirmed),
			errors.Is(err, domain.ErrNotFound), errors.Is(err, ErrRecoveryConflict):
			continue
		case err != nil:
			s.notify(domain.NotificationBackupFailed, listed, "couldn't start its scheduled Backup: "+err.Error())
			continue
		}
		take()
		s.prune(ctx, db)
	}
}

// lastBackupHour is the last 02:00 at or before now, in now's location.
func lastBackupHour(now time.Time) time.Time {
	at := time.Date(now.Year(), now.Month(), now.Day(), backupHour, 0, 0, 0, now.Location())
	if now.Before(at) {
		at = at.AddDate(0, 0, -1)
	}
	return at
}

// dueSince reports whether the Database has had no scheduled Backup,
// failed or not, since since.
func (s *DatabaseService) dueSince(ctx context.Context, id string, since time.Time) bool {
	backups, err := s.deps.Databases.ListBackups(ctx, id)
	if err != nil {
		s.deps.Log.Error("list backups for the daily backup", "database", id, "err", err)
		return false
	}
	for _, b := range backups { // newest first
		if b.Kind == domain.BackupScheduled {
			return b.CreatedAt.Before(since)
		}
	}
	return true
}

// prune keeps the newest local scheduled Backups. S3 retention belongs
// to the bucket; recovery files from S3 failures are never pruned here.
func (s *DatabaseService) prune(ctx context.Context, db domain.Database) {
	backups, err := s.deps.Databases.ListBackups(ctx, db.ID)
	if err != nil {
		s.deps.Log.Error("list backups to prune", "database", db.ID, "err", err)
		return
	}
	kept := 0
	for _, b := range backups { // newest first
		switch {
		case b.Kind != domain.BackupScheduled || b.State == domain.BackupRunning || b.Bucket != "":
		case kept >= db.KeepBackups:
			if err := s.DeleteBackup(ctx, db.ID, b.ID); err != nil {
				s.deps.Log.Error("prune a backup", "database", db.ID, "backup", b.ID, "err", err)
			}
		case b.State == domain.BackupDone:
			kept++
		}
	}
}
