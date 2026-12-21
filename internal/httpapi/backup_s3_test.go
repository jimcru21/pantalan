package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *seam) setBackupDestination() {
	s.t.Helper()
	if got := s.do(http.MethodPut, backupDestinationURL, backupDestinationBody, withToken(adminToken)); got.status != http.StatusOK {
		s.t.Fatalf("setting S3 = %d %q", got.status, got.body)
	}
}

func TestS3BackupsKeepTheirLocationAndDoNotKeepAStagingFile(t *testing.T) {
	for _, name := range []string{"first Node", "added App Node"} {
		t.Run(name, func(t *testing.T) {
			type object struct{ bucket, key, data string }
			stored := make(chan object, 2)
			s := newSeam(t, func(c *seamConfig) {
				c.backupUpload = func(_ context.Context, config domain.BackupDestinationConfig, key string, f *os.File) error {
					data, err := io.ReadAll(f)
					stored <- object{config.Destination.Bucket, key, string(data)}
					return err
				}
			})
			rt := s.runtime
			if name == "added App Node" {
				node, _, _ := s.readyAppNode("node-b")
				s.onNode(node)
				rt = s.appNode(node)
			}
			id := s.runningDatabaseID("main")
			local := s.backUp(id)
			s.waitForBackup(id, local)
			s.setBackupDestination()
			rt.streamAnswers(0, "PGDMP data from "+name, "")
			remote := s.backUp(id)
			listed := s.waitForBackup(id, remote)
			var obj object
			select {
			case obj = <-stored:
			default:
				t.Fatalf("no uploaded object: %s", listed.body)
			}
			if obj.bucket != "shop-backups" || !strings.HasSuffix(obj.key, "/"+remote+".dump") || obj.data != "PGDMP data from "+name {
				t.Fatalf("uploaded object = %+v", obj)
			}
			if files := s.backupFiles(); len(files) != 1 || filepath.Base(files[0]) != local+".dump" {
				t.Fatalf("local files = %v, want only the old local Backup", files)
			}
			replacement := strings.NewReplacer("objects.example.test", "new.example.test", "test-1", "test-2").Replace(backupDestinationBody)
			if got := s.do(http.MethodPut, backupDestinationURL, replacement, withToken(adminToken)); got.status != http.StatusOK {
				t.Fatalf("replacing S3 = %d %q", got.status, got.body)
			}
			path := "/api/v1/databases/" + id + "/backups"
			checkLocations := func() {
				t.Helper()
				listed := s.get(path, withToken(adminToken))
				var rows []domain.Backup
				if err := json.Unmarshal([]byte(listed.body), &rows); listed.status != http.StatusOK || err != nil || len(rows) != 2 {
					t.Fatalf("list Backups = %d %q: %v", listed.status, listed.body, err)
				}
				remoteRow, localRow := rows[0], rows[1]
				if remoteRow.ID != remote || remoteRow.Bucket != obj.bucket || remoteRow.ObjectKey != obj.key ||
					remoteRow.Endpoint != "https://objects.example.test" || remoteRow.Region != "test-1" {
					t.Errorf("S3 Backup lost its original location: %+v", remoteRow)
				}
				if localRow.ID != local || localRow.Endpoint != "" || localRow.Region != "" {
					t.Errorf("local Backup gained S3 location metadata: %+v", localRow)
				}
			}
			checkLocations()
			s.do(http.MethodDelete, backupDestinationURL, "", withToken(adminToken))
			checkLocations()
			if got := s.get(path+"/"+remote+"/download", withToken(adminToken)); got.status != http.StatusConflict {
				t.Errorf("downloading S3 Backup = %d, want 409", got.status)
			}
			if got := s.restore(id, remote); got.status != http.StatusConflict {
				t.Errorf("restoring S3 Backup = %d, want 409", got.status)
			}
			if got := s.get(path+"/"+local+"/download", withToken(adminToken)); got.status != http.StatusOK {
				t.Errorf("downloading the old local Backup = %d, want 200", got.status)
			}
		})
	}
}

func TestS3UploadFailureRetainsOnlyValidatedBackupsAndBlocksRestore(t *testing.T) {
	uploaded := make(chan string, 3)
	s := newSeam(t, func(c *seamConfig) {
		c.backupUpload = func(_ context.Context, config domain.BackupDestinationConfig, _ string, f *os.File) error {
			data, _ := io.ReadAll(f)
			uploaded <- string(data)
			return errors.New("untrusted provider response with " + config.SecretKey)
		}
	})
	id := s.runningDatabaseID("main")
	local := s.backUp(id)
	s.waitForBackup(id, local)
	s.setBackupDestination()

	s.runtime.streamAnswers(0, "not a dump", "")
	partial := s.backUp(id)
	if listed := s.waitForBackup(id, partial); !strings.Contains(listed.body, "incomplete") || strings.Contains(listed.body, "staging_path") {
		t.Fatalf("incomplete Backup response: %s", listed.body)
	}
	if len(uploaded) != 0 || len(s.backupFiles()) != 1 {
		t.Fatal("an incomplete dump was uploaded or left on disk")
	}

	s.runtime.streamAnswers(0, "PGDMP new data to preserve", "")
	if got := s.restore(id, local); got.status != http.StatusAccepted {
		t.Fatalf("starting restore = %d %s", got.status, got.body)
	}
	if got := s.waitForRestore(id); !strings.Contains(got.body, "its \\\"Before restore\\\" Backup failed") || len(s.runtime.restoredInputs()) != 0 {
		t.Fatalf("restore did not stop safely: %s", got.body)
	}
	select {
	case data := <-uploaded:
		if data != "PGDMP new data to preserve" {
			t.Fatalf("uploaded data = %q", data)
		}
	default:
		t.Fatal("before-restore Backup was not uploaded")
	}
	path := "/api/v1/databases/" + id + "/backups"
	listed := s.get(path, withToken(adminToken))
	if strings.Contains(listed.body, "object_key") || strings.Contains(listed.body, "fixture-secret-key") || strings.Contains(s.notifyLog.String(), "fixture-secret-key") {
		t.Fatal("failed upload was reported as stored, or leaked credentials")
	}
	var all []map[string]any
	if err := json.Unmarshal([]byte(listed.body), &all); err != nil {
		t.Fatal(err)
	}
	var before, staged string
	for _, b := range all {
		if b["kind"] == "before_restore" {
			before, _ = b["id"].(string)
			staged, _ = b["staging_path"].(string)
		}
	}
	if data, err := os.ReadFile(staged); err != nil || string(data) != "PGDMP new data to preserve" {
		t.Fatalf("staging file %q did not preserve the validated data: %v", staged, err)
	}
	if got := s.do(http.MethodDelete, path+"/"+before, "", withToken(adminToken)); got.status != http.StatusNoContent || len(s.backupFiles()) != 1 {
		t.Fatalf("discarding staged data = %d, files = %v", got.status, s.backupFiles())
	}
}

func TestS3ScheduledBackupFailureNotifiesAndDoesNotPruneLocalBackups(t *testing.T) {
	s := newSeam(t, func(c *seamConfig) {
		c.backupUpload = func(context.Context, domain.BackupDestinationConfig, string, *os.File) error {
			return errors.New("connection dropped after upload")
		}
	})
	id := s.runningDatabaseID("main")
	s.setBackupSchedule(id, `{"daily_backups":true,"keep_backups":1}`)
	tick(s.backupTicks)
	s.setBackupDestination()
	s.advanceTo(3, 2, 0)
	tick(s.backupTicks)
	s.wantScheduled(id, "after an interrupted S3 upload", "2026-01-03T02:00:00Z failed", "2026-01-02T03:04:05Z done")
	files := s.backupFiles()
	if len(files) != 2 {
		t.Fatalf("want old local Backup and retained S3 staging file, got %v", files)
	}
	for _, n := range s.listNotifications() {
		if n.Kind == string(domain.NotificationBackupFailed) && n.Subject.ID == id && strings.Contains(n.Message, "S3 upload was not confirmed") {
			return
		}
	}
	t.Fatal("no notification explained the interrupted scheduled S3 Backup")
}

func TestConfirmedS3UploadWithFailedCleanupStillSucceeds(t *testing.T) {
	s := newSeam(t, func(c *seamConfig) {
		c.backupUpload = func(_ context.Context, _ domain.BackupDestinationConfig, _ string, f *os.File) error {
			// A nonempty directory at the staging pathname makes unlink
			// fail even if the test runs as root.
			staged := f.Name()
			moved := staged + ".kept"
			if err := os.Rename(staged, moved); err != nil {
				return err
			}
			if err := os.Mkdir(staged, 0o700); err != nil {
				return err
			}
			return os.Rename(moved, filepath.Join(staged, "retained.dump"))
		}
	})
	id := s.runningDatabaseID("main")
	s.setBackupDestination()
	backup := s.backUp(id)
	got := s.waitForBackup(id, backup)
	for _, want := range []string{`"state":"done"`, `"object_key":`, `"staging_path":`, `"cleanup_error":`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("cleanup failure response missing %s: %s", want, got.body)
		}
	}
}

func TestS3BeforeRestoreBackupMustFinishBeforeDatabaseDataIsReplaced(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	s := newSeam(t, func(c *seamConfig) {
		c.backupUpload = func(ctx context.Context, _ domain.BackupDestinationConfig, _ string, _ *os.File) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	id := s.runningDatabaseID("main")
	local := s.backUp(id)
	s.waitForBackup(id, local)
	s.setBackupDestination()
	if got := s.restore(id, local); got.status != http.StatusAccepted {
		t.Fatalf("restore = %d %q", got.status, got.body)
	}
	<-started
	if got := s.runtime.restoredInputs(); len(got) != 0 {
		t.Fatalf("restore ran before upload confirmation: %v", got)
	}
	close(release)
	released = true
	if got := s.waitForRestore(id); strings.Contains(got.body, "restore_error") {
		t.Fatalf("restore after confirmed S3 Backup = %s", got.body)
	}
	if got := s.runtime.restoredInputs(); len(got) != 1 || got[0] != fakePGDump {
		t.Fatalf("restored data = %v, want the local Backup", got)
	}
	if before := s.beforeRestore(id); before["state"] != "done" || before["object_key"] == nil {
		t.Fatalf("Before restore Backup = %v, want completed S3 object", before)
	}
}

func TestRestartRecoversS3BackupsAtEachOnDiskPhase(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	s.setBackupSchedule(id, `{"daily_backups":false,"keep_backups":7}`)
	want := map[string]struct {
		staged, partial, confirmed bool
	}{
		"staging":               {partial: true},
		"upload interrupted":    {staged: true},
		"confirmation recorded": {staged: true, confirmed: true},
		"file unlinked":         {confirmed: true},
	}

	// Seed the durable state at each crash boundary without letting
	// work from a previous in-process instance continue after restart.
	for phase, expected := range want {
		b := domain.Backup{ID: domain.NewID(), DatabaseID: id, Kind: domain.BackupManual, State: domain.BackupRunning, CreatedAt: s.clock.Now(), Bucket: "prior-bucket"}
		if err := s.store.CreateBackup(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(s.backupDir, id, b.ID+".dump")
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if expected.partial {
			if err := os.WriteFile(name+".tmp", []byte("incomplete"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if expected.staged {
			if err := os.WriteFile(name, []byte(fakePGDump), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if expected.confirmed {
			if err := s.store.ConfirmBackupUpload(t.Context(), b.ID, "backups/"+id+"/"+b.ID+".dump", int64(len(fakePGDump))); err != nil {
				t.Fatal(err)
			}
		}
		t.Run(phase, func(t *testing.T) {
			s.restart()
			answer := s.get("/api/v1/databases/"+id+"/backups", withToken(adminToken))
			var rows []domain.Backup
			if err := json.Unmarshal([]byte(answer.body), &rows); answer.status != http.StatusOK || err != nil {
				t.Fatalf("GET backups = %d %q (%v)", answer.status, answer.body, err)
			}
			var found bool
			for _, row := range rows {
				if row.ID != b.ID {
					continue
				}
				found = true
				if expected.confirmed {
					if row.State != domain.BackupDone || row.ObjectKey == "" || row.StagingPath != "" || row.CleanupError != "" {
						t.Errorf("confirmed Backup did not finish cleanly: %+v", row)
					}
				} else if row.State != domain.BackupFailed || row.ObjectKey != "" || (row.StagingPath != "") != expected.staged {
					t.Errorf("unconfirmed Backup has wrong outcome: %+v", row)
				}
				break
			}
			if !found {
				t.Fatal("Backup disappeared after restart")
			}
			if _, err := os.Stat(name + ".tmp"); !os.IsNotExist(err) {
				t.Errorf("incomplete file survived recovery: %v", err)
			}
			if expected.staged && !expected.confirmed {
				if data, err := os.ReadFile(name); err != nil || string(data) != fakePGDump {
					t.Errorf("validated file wasn't preserved: %v", err)
				}
			} else if _, err := os.Stat(name); !os.IsNotExist(err) {
				t.Errorf("confirmed or incomplete Backup left a stage: %v", err)
			}
		})
	}
}
