package httpapi_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// The failures other than a Deployment's that record a Notification, each
// through the one entry point and its hourly limit (see
// notifications_test.go).

// onlyNotification fails unless exactly one Notification is kept, and
// returns it.
func (s *seam) onlyNotification(when string) notification {
	s.t.Helper()
	ns := s.listNotifications()
	if len(ns) != 1 {
		s.t.Fatalf("%s: Notifications = %+v, want one", when, ns)
	}
	return ns[0]
}

// wantNoNotification fails unless no Notification is kept.
func (s *seam) wantNoNotification(when string) {
	s.t.Helper()
	if ns := s.listNotifications(); len(ns) != 0 {
		s.t.Errorf("%s: Notifications = %+v, want none", when, ns)
	}
}

func TestAFailedScheduledBackupNotifiesButAFailedBackupTheAdminAskedForDoesNot(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, fakePGDump)
	s.runtime.restoreAnswers(1, "pg_restore: error: out of memory\n")
	s.restore(id, old)
	s.waitForRestore(id)
	s.wantNoNotification("after a failed restore")

	s.runtime.streamAnswers(1, "", "pg_dump: error: out of memory\n")
	s.restore(id, old) // its Before restore Backup fails
	s.waitForRestore(id)
	s.waitForBackup(id, s.backUp(id))
	s.wantNoNotification("after a failed Backup the Admin asked for")

	s.advanceTo(3, 2, 0)
	s.runSchedule()
	n := s.onlyNotification("after a failed scheduled Backup")
	if n.Kind != "backup_failed" || n.Subject.ID != id || n.Subject.Name != "main" || n.Subject.ProjectName != "default" {
		t.Errorf("Notification = %+v, want a backup_failed of main in default", n)
	}
	if !strings.HasPrefix(n.Message, "main in default failed its scheduled Backup: ") || !strings.Contains(n.Message, "out of memory") {
		t.Errorf("message = %q, want main in default failed its scheduled Backup, with why", n.Message)
	}
}

// noNewBackups is the store, refusing to record any new Backup.
type noNewBackups struct{ service.DatabaseRepository }

func (noNewBackups) CreateBackup(context.Context, domain.Backup) error {
	return errors.New("disk I/O error")
}

func TestAScheduledBackupThatCantStartNotifies(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.databases = service.NewDatabaseService(service.DatabaseDeps{Databases: noNewBackups{s.store}, Apps: s.store, Runtime: s.runtime, Containers: s.runtime, AdminTools: s.adminTools, BackupDir: s.backupDir, Projects: s.store, Notifications: s.notifications, Log: slog.New(slog.DiscardHandler), Now: s.clock.Now, After: s.clock.After})

	s.runSchedule()

	n := s.onlyNotification("after a scheduled Backup couldn't start")
	if n.Kind != "backup_failed" || n.Subject.ID != id || !strings.HasPrefix(n.Message, "main in default couldn't start its scheduled Backup: ") || !strings.Contains(n.Message, "disk I/O error") {
		t.Errorf("Notification = %+v, want a backup_failed of main in default that couldn't start, with why", n)
	}
}

func TestAScheduledBackupOfADatabaseThatIsntRunningNotifies(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.databaseAction(id, "stop")

	s.runSchedule()

	n := s.onlyNotification("after the schedule found the Database stopped")
	if n.Kind != "backup_failed" || n.Subject.ID != id || n.Message != "main in default couldn't start its scheduled Backup: it isn't running" {
		t.Errorf("Notification = %+v, want a backup_failed of main in default, as it isn't running", n)
	}
}

func TestAScheduledBackupPutOffWhileTheDatabaseIsBusyDoesNotNotify(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	<-held.logs

	s.runSchedule() // busy: tried again at the next check

	s.wantNoNotification("after a scheduled Backup put off by one running")
	held.finish()
	s.waitForBackup(id, backup)
}

func TestAScheduledBackupCutOffByARestartNotifiesButOneTheAdminAskedForDoesNot(t *testing.T) {
	s := newSeam(t)
	manual, scheduled := s.runningDatabaseID("manual"), s.runningDatabaseID("scheduled")
	s.setBackupSchedule(manual, `{"daily_backups":false,"keep_backups":7}`)
	held := s.runtime.holdStreams()
	s.backUp(manual)
	<-held.logs
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.databases.RunSchedule(ctx, nil)
	}()
	<-held.logs // the scheduled Backup of the other runs

	s.restartDatabases()

	n := s.onlyNotification("after a restart cut off a scheduled and a manual Backup")
	if n.Kind != "backup_failed" || n.Subject.ID != scheduled || !strings.Contains(n.Message, "Pantalan stopped") {
		t.Errorf("Notification = %+v, want a backup_failed of the scheduled one, saying Pantalan stopped", n)
	}
	cancel()
	held.finish()
	<-done
}

func TestADatabaseKilledForMemoryNotifies(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.watchOutOfMemory()

	s.runtime.killOutOfMemory(id, s.clock.Now())

	n := s.onlyNotification("after an out-of-memory kill")
	if n.Kind != "out_of_memory" || n.Subject.ID != id || n.Subject.Name != "main" || n.Message != "main in default was killed for running out of memory" {
		t.Errorf("Notification = %+v, want an out_of_memory of main in default", n)
	}
}

func TestACertificateThatKeepsFailingNotifiesOnceAnHourNamingItsDomainAndApp(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")

	// Retried after 5, 10, 20 and 40 minutes: the fifth attempt is 75
	// minutes after the first.
	for _, delay := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute} {
		s.failAndWait(app, "shop.test", "letsencrypt")
		s.onlyNotification("after failures within the hour")
		s.clock.advance(delay)
		s.waitForCertificate(app, "shop.test", "pending")
	}
	n := s.onlyNotification("after failures within the hour")
	if n.Kind != "certificate_failed" || n.Subject.ID != "shop.test" || n.Subject.Name != "shop.test" || n.Subject.AppID != app ||
		n.Subject.ProjectName != "default" || n.Message != "shop.test of shop in default can't get its Certificate: DNS problem: NXDOMAIN" {
		t.Errorf("Notification = %+v, want a certificate_failed of shop.test, of shop in default", n)
	}

	s.failAndWait(app, "shop.test", "letsencrypt")
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications after a failure past the hour = %+v, want 2", ns)
	}
}

func TestTheDailyCheckFindingACertificateNearExpiryNotifies(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.test")
	s.certs.issue(t, "shop.test", "letsencrypt", s.clock.Now().Add(60*24*time.Hour))
	s.waitForCertificate(app, "shop.test", "issued")

	s.clock.advance(54 * 24 * time.Hour)
	s.certificates.CheckExpiry(t.Context())

	if n := s.onlyNotification("after the daily check found it near expiry"); n.Kind != "certificate_failed" || n.Subject.AppID != app ||
		!strings.HasPrefix(n.Message, "shop.test of shop in default can't get its Certificate: the Certificate expires ") {
		t.Errorf("Notification = %+v, want a certificate_failed of shop.test, near expiry", n)
	}
}
