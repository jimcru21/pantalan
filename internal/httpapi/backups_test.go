package httpapi_test

import (
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Backups of a Database: a dump taken inside its container and streamed
// out through the runtime. What a dump writes is set on the runtime fake.

// fakePGDump is what the fake's dump writes unless a test says otherwise:
// a PostgreSQL custom-format archive starts with PGDMP.
const fakePGDump = "PGDMP fake custom-format archive"

// backUp POSTs Back up now and returns the Backup's ID.
func (s *seam) backUp(id string) string {
	s.t.Helper()
	got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/backups", "", withToken(adminToken))
	if got.status != http.StatusCreated || field(s.t, got, "state") != "running" || field(s.t, got, "kind") != "manual" {
		s.t.Fatalf("POST backups = %d %q, want 201, a running manual Backup", got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

// waitForBackup waits up to 5s for the Backup to leave running, and
// returns the Database's Backups as GET lists them.
func (s *seam) waitForBackup(id, backupID string) response {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
		if got.status != http.StatusOK {
			s.t.Fatalf("GET backups = %d %q, want 200", got.status, got.body)
		}
		if !strings.Contains(got.body, `"id":"`+backupID+`"`) {
			s.t.Fatalf("GET backups = %q, want Backup %s listed", got.body, backupID)
		}
		if !strings.Contains(got.body, `"state":"running"`) {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Backup %s still running after 5s: %s", backupID, got.body)
		}
		time.Sleep(time.Millisecond)
	}
}

// runningDatabaseID creates a Database and waits for it to run.
func (s *seam) runningDatabaseID(name string) string {
	s.t.Helper()
	id := s.createDatabase(name)
	if got := s.waitForDatabase(id); field(s.t, got, "state") != "running" {
		s.t.Fatalf("Database %s = %q, want running", id, got.body)
	}
	return id
}

func TestBackUpNowTakesABackupThatIsListedAndDownloadsAsStored(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("Shop DB")

	backup := s.backUp(id)
	listed := s.waitForBackup(id, backup)
	for _, want := range []string{`"state":"done"`, `"kind":"manual"`, `"size":32`, `"created_at":"2026-01-02T03:04:05Z"`} {
		if !strings.Contains(listed.body, want) {
			t.Errorf("GET backups = %q, want %s", listed.body, want)
		}
	}

	got := s.get("/api/v1/databases/"+id+"/backups/"+backup+"/download", withToken(adminToken))
	if got.status != http.StatusOK || got.body != fakePGDump {
		t.Fatalf("GET download = %d %q, want 200 and the dump as stored", got.status, got.body)
	}
	if kind, params, _ := mime.ParseMediaType(got.header.Get("Content-Disposition")); kind != "attachment" || params["filename"] != "shop-db-2026-01-02-030405.dump" {
		t.Errorf("Content-Disposition = %q, want an attachment named after the Database and the time", got.header.Get("Content-Disposition"))
	}
}

func TestAFailedOrIncompleteDumpIsAFailedBackupWithItsLastLinesAndNoFile(t *testing.T) {
	for name, tc := range map[string]struct {
		code           int
		stdout, stderr string
		want           string
	}{
		"exit 1":     {1, "PGDMP half an archive", "pg_dump: error: query failed: out of memory\n", "out of memory"},
		"incomplete": {0, "not an archive", "pg_dump: warning: something odd\n", "incomplete"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			id := s.runningDatabaseID("main")
			s.runtime.streamAnswers(tc.code, tc.stdout, tc.stderr)

			backup := s.backUp(id)
			listed := s.waitForBackup(id, backup)
			if !strings.Contains(listed.body, `"state":"failed"`) || !strings.Contains(listed.body, tc.want) {
				t.Errorf("GET backups = %q, want a failed Backup saying %s", listed.body, tc.want)
			}
			if got := s.get("/api/v1/databases/"+id+"/backups/"+backup+"/download", withToken(adminToken)); got.status != http.StatusConflict {
				t.Errorf("GET download of a failed Backup = %d %q, want 409", got.status, got.body)
			}
			if files := s.backupFiles(); len(files) != 0 {
				t.Errorf("files kept after a failed Backup: %v, want none", files)
			}
		})
	}
}

// backupFiles are the files in the data directory's Backups folder.
func (s *seam) backupFiles() []string {
	s.t.Helper()
	var files []string
	_ = filepath.WalkDir(s.backupDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	return files
}

func TestAMariaDBBackupIsItsDumpGzipped(t *testing.T) {
	s := newSeam(t)
	got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "engine", `"mariadb"`, "version", `"11.8"`), withToken(adminToken))
	id := field(t, got, "id").(string)
	s.waitForDatabase(id)
	dump := "CREATE TABLE `kept` (v text);\n-- Dump completed on 2026-01-02  3:04:05\n"
	s.runtime.streamAnswers(0, dump, "")

	backup := s.backUp(id)
	if listed := s.waitForBackup(id, backup); !strings.Contains(listed.body, `"state":"done"`) {
		t.Fatalf("GET backups = %q, want done", listed.body)
	}
	got = s.get("/api/v1/databases/"+id+"/backups/"+backup+"/download", withToken(adminToken))
	_, params, _ := mime.ParseMediaType(got.header.Get("Content-Disposition"))
	if got.status != http.StatusOK || !strings.HasSuffix(params["filename"], ".sql.gz") {
		t.Fatalf("GET download = %d, %q, want 200 and a .sql.gz", got.status, got.header.Get("Content-Disposition"))
	}
	zr, err := gzip.NewReader(strings.NewReader(got.body))
	if err != nil {
		t.Fatalf("download isn't gzipped: %v", err)
	}
	if sql, _ := io.ReadAll(zr); string(sql) != dump {
		t.Errorf("gunzipped download = %q, want the dump", sql)
	}

	s.runtime.streamAnswers(0, "CREATE TABLE `kept` (v text);\n", "")
	cut := s.backUp(id)
	if listed := s.waitForBackup(id, cut); !strings.Contains(listed.body, "incomplete") {
		t.Errorf("GET backups = %q, want a dump with no completion line failed as incomplete", listed.body)
	}
}

func TestWhileABackupRunsAnotherAndTheOtherActionsAreRefused(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	<-held.logs

	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); field(t, got, "activity") != "backing_up" || field(t, got, "state") != "running" {
		t.Errorf("GET while backing up = %q, want running, backing_up", got.body)
	}
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/databases/" + id + "/backups"},
		{http.MethodPost, "/api/v1/databases/" + id + "/stop"},
		{http.MethodPost, "/api/v1/databases/" + id + "/restart"},
		{http.MethodDelete, "/api/v1/databases/" + id},
		{http.MethodDelete, "/api/v1/databases/" + id + "/backups/" + backup},
	} {
		if got := s.do(req.method, req.path, "", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "Backup") {
			t.Errorf("%s %s while backing up = %d %q, want 409 about the Backup", req.method, req.path, got.status, got.body)
		}
	}

	held.finish()
	s.waitForBackup(id, backup)
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, "activity") {
		t.Errorf("GET once the Backup is done = %q, want no activity", got.body)
	}
	if got := s.databaseAction(id, "stop"); field(t, got, "state") != "stopped" {
		t.Errorf("POST stop once the Backup is done = %q, want stopped", got.body)
	}
	if got := s.do(http.MethodPost, "/api/v1/databases/"+id+"/backups", "", withToken(adminToken)); got.status != http.StatusConflict || !strings.Contains(got.body, "isn't running") {
		t.Errorf("POST backups of a stopped Database = %d %q, want 409, not running", got.status, got.body)
	}
}

func TestABackupCutOffByAPantalanRestartIsFailed(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	tick(s.backupTicks)
	kept := s.backupFiles()
	if len(kept) != 1 {
		t.Fatalf("files before the interrupted Backup = %v, want one scheduled dump", kept)
	}
	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	<-held.logs // and never released: Pantalan stopped mid-dump

	s.restart()
	listed := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
	if !strings.Contains(listed.body, `"state":"failed"`) || !strings.Contains(listed.body, "Pantalan stopped") {
		t.Errorf("GET backups after a restart = %q, want Backup %s failed", listed.body, backup)
	}
	if files := s.backupFiles(); !slices.Equal(files, kept) {
		t.Errorf("files kept after the restart: %v, want only the scheduled dump %v", files, kept)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, "activity") {
		t.Errorf("GET after the restart = %q, want no activity", got.body)
	}
}

func TestDeletingABackupAndDeletingItsDatabase(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	first, second := s.backUp(id), ""
	s.waitForBackup(id, first)
	second = s.backUp(id)
	s.waitForBackup(id, second)

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id+"/backups/"+first, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE backup = %d %q, want 204", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken)); strings.Contains(got.body, first) || !strings.Contains(got.body, second) {
		t.Errorf("GET backups after deleting one = %q, want only %s", got.body, second)
	}
	if got := s.get("/api/v1/databases/"+id+"/backups/"+first+"/download", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET download of a deleted Backup = %d, want 404", got.status)
	}
	if files := s.backupFiles(); len(files) != 1 {
		t.Errorf("backup files = %v, want the one left", files)
	}

	if got := s.do(http.MethodDelete, "/api/v1/databases/"+id, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the Database = %d %q, want 204", got.status, got.body)
	}
	if files := s.backupFiles(); len(files) != 0 {
		t.Errorf("backup files after deleting the Database = %v, want none", files)
	}
	if got := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET backups of a deleted Database = %d, want 404", got.status)
	}
}

func TestABackupOfAnotherDatabaseIsNotFound(t *testing.T) {
	s := newSeam(t)
	id, other := s.runningDatabaseID("main"), s.runningDatabaseID("other")
	backup := s.backUp(other)
	s.waitForBackup(other, backup)
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/databases/" + id + "/backups/" + backup + "/download"},
		{http.MethodDelete, "/api/v1/databases/" + id + "/backups/" + backup},
		{http.MethodGet, "/api/v1/databases/nope/backups"},
		{http.MethodPost, "/api/v1/databases/nope/backups"},
	} {
		if got := s.do(req.method, req.path, "", withToken(adminToken)); got.status != http.StatusNotFound {
			t.Errorf("%s %s = %d %q, want 404", req.method, req.path, got.status, got.body)
		}
	}
}
