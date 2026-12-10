package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Daily Backups: every Database is backed up at 02:00 by the server's
// clock unless its daily switch is off, and its scheduled Backups beyond
// its keep-last number are removed.

// setBackupSchedule PUTs the daily switch and the keep-last number.
func (s *seam) setBackupSchedule(id, body string) response {
	s.t.Helper()
	return s.do(http.MethodPut, "/api/v1/databases/"+id+"/backup-schedule", body, withToken(adminToken))
}

func TestADatabaseIsBackedUpDailyKeepingSevenUntilTheAdminChangesIt(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "daily_backups") != true || field(t, got, "keep_backups") != 7.0 {
		t.Errorf("GET a new Database = %q, want daily_backups true, keep_backups 7", got.body)
	}

	got := s.setBackupSchedule(id, `{"daily_backups":false,"keep_backups":3}`)
	if got.status != http.StatusOK || field(t, got, "daily_backups") != false || field(t, got, "keep_backups") != 3.0 {
		t.Fatalf("PUT backup-schedule = %d %q, want 200, daily_backups false, keep_backups 3", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "daily_backups") != false || field(t, got, "keep_backups") != 3.0 {
		t.Errorf("GET after PUT backup-schedule = %q, want daily_backups false, keep_backups 3", got.body)
	}

	for _, keep := range []string{"0", "31"} {
		got := s.setBackupSchedule(id, `{"daily_backups":true,"keep_backups":`+keep+`}`)
		if got.status != http.StatusBadRequest || fieldOf(t, got) != "keep_backups" || !strings.Contains(got.body, "30") {
			t.Errorf("PUT keep_backups %s = %d %q, want 400 about keep_backups, 1 to 30", keep, got.status, got.body)
		}
	}
	if got := s.setBackupSchedule("nope", `{"daily_backups":true,"keep_backups":7}`); got.status != http.StatusNotFound {
		t.Errorf("PUT backup-schedule of no Database = %d, want 404", got.status)
	}
}

// schedule is the daily Backup schedule running as Pantalan runs it,
// with its once-a-minute ticks in the test's hands.
type schedule struct {
	t     *testing.T
	ticks chan time.Time
	stop  func()
}

// runSchedule starts the schedule, as Pantalan does at its start, and
// returns once its first check has ended; stop ends it, as Pantalan
// stopping. The schedule is the DatabaseService's at its start, so stop
// it before restartDatabases.
func (s *seam) runSchedule() *schedule {
	s.t.Helper()
	ctx, cancel := context.WithCancel(s.t.Context())
	ticks, done := make(chan time.Time), make(chan struct{})
	databases := s.databases
	go func() {
		defer close(done)
		databases.RunSchedule(ctx, ticks)
	}()
	sc := &schedule{t: s.t, ticks: ticks, stop: sync.OnceFunc(func() { cancel(); <-done })}
	s.t.Cleanup(sc.stop)
	sc.tick()
	return sc
}

// tick runs a check, and returns once it has ended: ticks are taken only
// between checks, so a second one waits for the first to end.
func (sc *schedule) tick() {
	sc.ticks <- time.Time{}
	sc.ticks <- time.Time{}
}

// advanceTo moves the clock to hh:mm UTC of 2026-01-day.
func (s *seam) advanceTo(day, hh, mm int) {
	s.t.Helper()
	at := time.Date(2026, 1, day, hh, mm, 0, 0, time.UTC)
	if !at.After(s.clock.Now()) {
		s.t.Fatalf("advanceTo %s: the clock is at %s already", at, s.clock.Now())
	}
	s.clock.advance(at.Sub(s.clock.Now()))
}

// scheduledBackups lists the Database's scheduled Backups, newest first.
func (s *seam) scheduledBackups(id string) []map[string]any {
	s.t.Helper()
	got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
	var all, scheduled []map[string]any
	if err := json.Unmarshal([]byte(got.body), &all); got.status != http.StatusOK || err != nil {
		s.t.Fatalf("GET backups = %d %q, want 200 and a list", got.status, got.body)
	}
	for _, b := range all {
		if b["kind"] == "scheduled" {
			scheduled = append(scheduled, b)
		}
	}
	return scheduled
}

// wantScheduled checks the Database's scheduled Backups: their times,
// newest first, and states.
func (s *seam) wantScheduled(id, when string, want ...string) {
	s.t.Helper()
	var got []string
	for _, b := range s.scheduledBackups(id) {
		got = append(got, b["created_at"].(string)+" "+b["state"].(string))
	}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		s.t.Errorf("%s: scheduled Backups = %v, want %v", when, got, want)
	}
}

func TestTheDailyBackupIsTakenAt0200OnceADay(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main") // at 03:04 on the 2nd
	sc := s.runSchedule()

	first := "2026-01-02T03:04:05Z done"
	s.wantScheduled(id, "created after today's 02:00, so with no attempt since", first)
	s.advanceTo(3, 1, 59)
	sc.tick()
	s.wantScheduled(id, "at 01:59", first)

	s.advanceTo(3, 2, 0)
	sc.tick()
	s.wantScheduled(id, "at 02:00", "2026-01-03T02:00:00Z done", first)
	for _, at := range [][2]int{{2, 1}, {14, 0}, {23, 59}} {
		s.advanceTo(3, at[0], at[1])
		sc.tick()
	}
	s.wantScheduled(id, "through the day", "2026-01-03T02:00:00Z done", first)

	s.advanceTo(4, 2, 0)
	sc.tick()
	s.wantScheduled(id, "the next day", "2026-01-04T02:00:00Z done", "2026-01-03T02:00:00Z done", first)
}

func TestADailyBackupMissedWhilePantalanWasDownIsTakenAtItsStart(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.runSchedule().stop() // Pantalan stops, over the next 02:00
	first := "2026-01-02T03:04:05Z done"

	s.advanceTo(3, 5, 0)
	s.restartDatabases()
	sc := s.runSchedule()
	s.wantScheduled(id, "at the start after 02:00", "2026-01-03T05:00:00Z done", first)

	sc.stop()
	s.advanceTo(3, 6, 0)
	s.restartDatabases()
	s.runSchedule()
	s.wantScheduled(id, "at another start that day", "2026-01-03T05:00:00Z done", first)
}

func TestAStoppedDatabaseOrOneWithTheDailyBackupOffIsSkippedWithNoWarning(t *testing.T) {
	s := newSeam(t)
	stopped, off, on := s.runningDatabaseID("stopped"), s.runningDatabaseID("off"), s.runningDatabaseID("on")
	s.databaseAction(stopped, "stop")
	s.setBackupSchedule(off, `{"daily_backups":false,"keep_backups":7}`)
	sc := s.runSchedule()

	s.advanceTo(3, 2, 0)
	sc.tick()
	s.wantScheduled(on, "a running one with it on, at once and at 02:00", "2026-01-03T02:00:00Z done", "2026-01-02T03:04:05Z done")
	for _, id := range []string{stopped, off} {
		s.wantScheduled(id, "at 02:00")
		if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, "scheduled_backup_failed") {
			t.Errorf("GET a skipped Database = %q, want no warning", got.body)
		}
	}
}

func TestRetentionRemovesOnlyScheduledBackupsBeyondTheKeepLastNumber(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.setBackupSchedule(id, `{"daily_backups":true,"keep_backups":2}`)
	manual := s.backUp(id)
	s.waitForBackup(id, manual)
	sc := s.runSchedule()

	for day := 3; day <= 5; day++ {
		if day == 5 {
			s.runtime.streamAnswers(1, "", "pg_dump: error: connection lost\n")
		}
		s.advanceTo(day, 2, 0)
		sc.tick()
	}
	s.wantScheduled(id, "with a failed one past two done", "2026-01-05T02:00:00Z failed", "2026-01-04T02:00:00Z done", "2026-01-03T02:00:00Z done")

	s.runtime.streamAnswers(0, fakePGDump, "")
	s.advanceTo(6, 2, 0)
	sc.tick()
	s.wantScheduled(id, "a third done", "2026-01-06T02:00:00Z done", "2026-01-05T02:00:00Z failed", "2026-01-04T02:00:00Z done")
	if got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken)); !strings.Contains(got.body, manual) {
		t.Errorf("GET backups = %q, want the manual Backup kept", got.body)
	}
	if files := s.backupFiles(); len(files) != 3 {
		t.Errorf("backup files = %v, want the manual and two scheduled ones", files)
	}

	s.setBackupSchedule(id, `{"daily_backups":true,"keep_backups":1}`)
	s.advanceTo(7, 2, 0)
	sc.tick()
	s.wantScheduled(id, "keep lowered to 1", "2026-01-07T02:00:00Z done")
}

func TestAFailedScheduledBackupWarnsOnTheDatabaseUntilTheNextScheduledOneSucceeds(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	sc := s.runSchedule()
	warns := func() bool {
		t.Helper()
		got := s.get("/api/v1/databases?project_id="+s.project(), withToken(adminToken))
		return strings.Contains(got.body, `"scheduled_backup_failed":true`)
	}

	s.runtime.streamAnswers(1, "", "pg_dump: error: out of memory\n")
	s.advanceTo(3, 2, 0)
	sc.tick()
	if !warns() {
		t.Errorf("after a failed scheduled Backup, the Database has no warning")
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "scheduled_backup_failed") != true {
		t.Errorf("GET after a failed scheduled Backup = %q, want scheduled_backup_failed", got.body)
	}

	s.runtime.streamAnswers(0, fakePGDump, "")
	s.waitForBackup(id, s.backUp(id))
	if !warns() {
		t.Errorf("a manual Backup cleared the warning, want it kept until a scheduled one succeeds")
	}
	s.advanceTo(4, 2, 0)
	sc.tick()
	if warns() {
		t.Errorf("after a scheduled Backup succeeded, the Database still warns")
	}
}
