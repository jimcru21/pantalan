package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Restoring a Backup: Pantalan first takes a "Before restore" Backup,
// then feeds the Backup's file to a restore command in the Database's
// container, through the runtime's stdin.

// restore POSTs a restore of the Backup and returns the response.
func (s *seam) restore(id, backupID string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/databases/"+id+"/backups/"+backupID+"/restore", "", withToken(adminToken))
}

// waitForRestore waits up to 5s for the Database's restore to end, and
// returns the Database as GET answers it.
func (s *seam) waitForRestore(id string) response {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.get("/api/v1/databases/"+id, withToken(adminToken))
		if !strings.Contains(got.body, "restoring") {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Database %s still restoring after 5s: %s", id, got.body)
		}
		time.Sleep(time.Millisecond)
	}
}

// backupWith takes a done Backup of the Database whose dump is dump.
func (s *seam) backupWith(id, dump string) string {
	s.t.Helper()
	s.runtime.streamAnswers(0, dump, "")
	b := s.backUp(id)
	if listed := s.waitForBackup(id, b); !strings.Contains(listed.body, `"state":"done"`) {
		s.t.Fatalf("GET backups = %q, want Backup %s done", listed.body, b)
	}
	return b
}

// beforeRestore is the Database's "Before restore" Backup as listed.
func (s *seam) beforeRestore(id string) map[string]any {
	s.t.Helper()
	got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
	var found map[string]any
	for _, b := range decode[[]map[string]any](s.t, got) {
		if b["kind"] == "before_restore" {
			if found != nil {
				s.t.Fatalf("GET backups = %q, want one Before restore Backup", got.body)
			}
			found = b
		}
	}
	if found == nil {
		s.t.Fatalf("GET backups = %q, want a Before restore Backup", got.body)
	}
	return found
}

func TestRestoringABackupTakesABeforeRestoreBackupThenLoadsTheBackup(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	s.runtime.streamAnswers(0, "PGDMP the data now", "")

	got := s.restore(id, old)
	if got.status != http.StatusAccepted || field(t, got, "activity") != "restoring" {
		t.Fatalf("POST restore = %d %q, want 202, restoring", got.status, got.body)
	}
	done := s.waitForRestore(id)
	if field(t, done, "state") != "running" || strings.Contains(done.body, "restore_error") {
		t.Errorf("GET after the restore = %q, want running, no restore error", done.body)
	}
	if restored := s.runtime.restoredInputs(); len(restored) != 1 || restored[0] != "PGDMP the old data" {
		t.Errorf("restore commands fed = %q, want the Backup's file", restored)
	}
	before := s.beforeRestore(id)
	if before["state"] != "done" {
		t.Errorf("Before restore Backup = %v, want done", before)
	}
	if dl := s.get("/api/v1/databases/"+id+"/backups/"+before["id"].(string)+"/download", withToken(adminToken)); dl.body != "PGDMP the data now" {
		t.Errorf("Before restore Backup's file = %q, want the data from just before", dl.body)
	}
}

func TestAMariaDBRestoreIsFedTheDumpGunzipped(t *testing.T) {
	s := newSeam(t)
	got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "engine", `"mariadb"`, "version", `"11.8"`), withToken(adminToken))
	id := field(t, got, "id").(string)
	s.waitForDatabase(id)
	dump := "CREATE TABLE `kept` (v text);\n-- Dump completed on 2026-01-02  3:04:05\n"
	old := s.backupWith(id, dump)

	if got := s.restore(id, old); got.status != http.StatusAccepted {
		t.Fatalf("POST restore = %d %q, want 202", got.status, got.body)
	}
	s.waitForRestore(id)
	if restored := s.runtime.restoredInputs(); len(restored) != 1 || restored[0] != dump {
		t.Errorf("restore commands fed = %q, want the dump as mariadb-dump wrote it", restored)
	}
}

func TestAFailedBeforeRestoreBackupStopsTheRestore(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	s.runtime.streamAnswers(1, "", "pg_dump: error: could not write: No space left on device\n")

	if got := s.restore(id, old); got.status != http.StatusAccepted {
		t.Fatalf("POST restore = %d %q, want 202", got.status, got.body)
	}
	done := s.waitForRestore(id)
	if msg, _ := field(t, done, "restore_error").(string); !strings.Contains(msg, "didn't start") || !strings.Contains(msg, "Before restore") {
		t.Errorf("GET after the restore = %q, want a restore error saying it didn't start for its Before restore Backup", done.body)
	}
	if restored := s.runtime.restoredInputs(); len(restored) != 0 {
		t.Errorf("restore commands fed = %q, want none", restored)
	}
	if before := s.beforeRestore(id); before["state"] != "failed" || !strings.Contains(before["error"].(string), "No space left") {
		t.Errorf("Before restore Backup = %v, want failed with its last lines", before)
	}
}

func TestAFailedRestoreShowsItsLastLinesAndNamesTheBeforeRestoreBackup(t *testing.T) {
	for _, tc := range []struct {
		engine, version, dump, stderr string
	}{
		{"postgresql", "17", "PGDMP the old data", "pg_restore: error: could not execute query: ERROR:  out of memory\n"},
		{"mariadb", "11.8", "CREATE TABLE t (v text);\n-- Dump completed on 2026-01-02\n", "ERROR 1114 (HY000) at line 40: The table 'kept' is full\n"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			s := newSeam(t)
			got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "engine", `"`+tc.engine+`"`, "version", `"`+tc.version+`"`), withToken(adminToken))
			id := field(t, got, "id").(string)
			s.waitForDatabase(id)
			old := s.backupWith(id, tc.dump)
			s.runtime.restoreAnswers(1, tc.stderr)

			if got := s.restore(id, old); got.status != http.StatusAccepted {
				t.Fatalf("POST restore = %d %q, want 202", got.status, got.body)
			}
			done := s.waitForRestore(id)
			msg, _ := field(t, done, "restore_error").(string)
			for _, want := range []string{strings.TrimSpace(tc.stderr), "Check the Database", "Before restore", "2026-01-02 03:04:05 UTC"} {
				if !strings.Contains(msg, want) {
					t.Errorf("restore error = %q, want it to say %q", msg, want)
				}
			}
			if field(t, done, "state") != "running" {
				t.Errorf("GET after a failed restore = %q, want still running", done.body)
			}
			if before := s.beforeRestore(id); before["state"] != "done" {
				t.Errorf("Before restore Backup = %v, want done", before)
			}

			s.runtime.restoreAnswers(0, "")
			s.restore(id, old)
			if done := s.waitForRestore(id); strings.Contains(done.body, "restore_error") {
				t.Errorf("GET after a restore that worked = %q, want the old error gone", done.body)
			}
		})
	}
}

func TestARestoreCutOffByAPantalanRestartIsFailedAndNamesTheBeforeRestoreBackup(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	s.setBackupSchedule(id, `{"daily_backups":false,"keep_backups":7}`) // none taken at the start after
	s.runtime.holdStreams()                                             // never let go: Pantalan stops meanwhile
	if got := s.restore(id, old); got.status != http.StatusAccepted || strings.Contains(got.body, "restore_error") {
		t.Fatalf("POST restore = %d %q, want 202 and no restore error", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, "restore_error") {
		t.Errorf("GET while restoring = %q, want no restore error", got.body)
	}

	s.restart()
	got := s.get("/api/v1/databases/"+id, withToken(adminToken))
	msg, _ := field(t, got, "restore_error").(string)
	for _, want := range []string{"Pantalan stopped", "Before restore", "2026-01-02 03:04:05 UTC"} {
		if !strings.Contains(msg, want) {
			t.Errorf("restore error after a restart = %q, want it to say %q", msg, want)
		}
	}
	if strings.Contains(got.body, "restoring") {
		t.Errorf("GET after a restart = %q, want no longer restoring", got.body)
	}
}

func TestTheAdminDismissesAFailedRestoresError(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	s.runtime.restoreAnswers(1, "pg_restore: error: out of memory\n")
	s.restore(id, old)
	if done := s.waitForRestore(id); !strings.Contains(done.body, "restore_error") {
		t.Fatalf("GET after a failed restore = %q, want a restore error", done.body)
	}

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id+"/restore-error", "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE restore-error = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, "restore_error") {
		t.Errorf("GET after dismissing = %q, want no restore error", got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/databases/nope/restore-error", "", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("DELETE restore-error of no Database = %d, want 404", got.status)
	}

	held := s.runtime.holdStreams()
	s.restore(id, old)
	<-held.logs
	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id+"/restore-error", "", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("DELETE restore-error while restoring = %d %q, want 409", got.status, got.body)
	}
	held.finish()
	s.waitForRestore(id)
}

func TestWhileARestoreRunsTheOtherActionsAreRefused(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.backupWith(id, "PGDMP the old data")
	held := s.runtime.holdStreams()
	s.restore(id, old)
	<-held.logs

	for _, req := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/databases/" + id + "/backups/" + old + "/restore", ""},
		{http.MethodDelete, "/api/v1/databases/" + id + "/backups/" + old, ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/backups", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/stop", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/restart", ""},
		{http.MethodPost, "/api/v1/databases/" + id + "/password", `{"password":"Fresh123abc"}`},
		{http.MethodDelete, "/api/v1/databases/" + id, ""},
	} {
		if got := s.do(req.method, req.path, req.body, withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "restore") {
			t.Errorf("%s %s while restoring = %d %q, want 409 about the restore", req.method, req.path, got.status, got.body)
		}
	}
	held.finish()
	if done := s.waitForRestore(id); strings.Contains(done.body, "activity") {
		t.Errorf("GET once restored = %q, want no activity", done.body)
	}
}

func TestMissingLocalDatabaseBackupIsUnavailableAfterRestart(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	if got := s.setBackupSchedule(id, `{"daily_backups":false,"keep_backups":7}`); got.status != http.StatusOK {
		t.Fatalf("disable scheduled Backups for this fixture: %d %s", got.status, got.body)
	}

	// Installation restore keeps the rows but excludes the local dumps.
	local := domain.Backup{ID: domain.NewID(), DatabaseID: id, Kind: domain.BackupManual, State: domain.BackupDone, Size: 128, CreatedAt: s.clock.Now()}
	remote := local
	remote.ID, remote.Bucket, remote.ObjectKey = domain.NewID(), "off-node", "backups/remote.dump"
	for _, b := range []domain.Backup{local, remote} {
		if err := s.store.CreateBackup(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	s.restartWithReopenedStore()

	path := "/api/v1/databases/" + id + "/backups"
	listed := s.get(path, withToken(adminToken))
	rows := decode[[]domain.Backup](t, listed)
	if listed.status != http.StatusOK || len(rows) != 2 {
		t.Fatalf("GET backups = %d %q, want both historical records", listed.status, listed.body)
	}
	for _, row := range rows {
		switch row.ID {
		case local.ID:
			if row.State != domain.BackupFailed || !strings.Contains(row.Error, "isn't available") {
				t.Errorf("missing local Backup presented as available: %+v", row)
			}
		case remote.ID:
			if row.State != domain.BackupDone || row.ObjectKey != remote.ObjectKey {
				t.Errorf("remote Backup lost its upload receipt: %+v", row)
			}
		default:
			t.Errorf("unexpected Backup: %+v", row)
		}
	}
	for _, got := range []response{
		s.get(path+"/"+local.ID+"/download", withToken(adminToken)),
		s.restore(id, local.ID),
	} {
		if got.status != http.StatusConflict || !strings.Contains(got.body, "isn't available") {
			t.Errorf("missing local Backup request = %d %q, want 409 unavailable", got.status, got.body)
		}
	}
	if saved, err := s.store.GetBackup(t.Context(), local.ID); err != nil || saved.State != domain.BackupDone || saved.Size != local.Size {
		t.Errorf("checking availability changed historical outcome: %+v, %v", saved, err)
	}
}

func TestRestoreIsRefusedUnlessRunningAndOnlyForTheDatabasesOwnDoneBackups(t *testing.T) {
	s := newSeam(t)
	id, other := s.runningDatabaseID("main"), s.runningDatabaseID("other")
	own, others := s.backupWith(id, "PGDMP main"), s.backupWith(other, "PGDMP other")
	s.runtime.streamAnswers(1, "", "pg_dump: error\n")
	failed := s.backUp(id)
	s.waitForBackup(id, failed)

	for backup, want := range map[string]int{others: http.StatusNotFound, "nope": http.StatusNotFound, failed: http.StatusConflict} {
		if got := s.restore(id, backup); got.status != want {
			t.Errorf("POST restore of %s = %d %q, want %d", backup, got.status, got.body, want)
		}
	}
	s.databaseAction(id, "stop")
	if got := s.restore(id, own); got.status != http.StatusConflict || !strings.Contains(got.body, "isn't running") {
		t.Errorf("POST restore of a stopped Database = %d %q, want 409, not running", got.status, got.body)
	}
	if restored := s.runtime.restoredInputs(); len(restored) != 0 {
		t.Errorf("restore commands fed = %q, want none", restored)
	}
}
