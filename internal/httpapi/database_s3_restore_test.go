package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
)

func TestS3DatabaseRestoreOnCleanInstallation(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	for engine, version := range map[domain.Engine]string{domain.EnginePostgreSQL: "18", domain.EngineMariaDB: "11.8"} {
		t.Run(string(engine), func(t *testing.T) {
			objects := map[string][]byte{}
			var objectMu sync.Mutex
			put := func(key string, data []byte) {
				objectMu.Lock()
				defer objectMu.Unlock()
				objects[key] = data
			}
			get := func(key string) []byte {
				objectMu.Lock()
				defer objectMu.Unlock()
				return objects[key]
			}
			source := newSeam(t, func(c *seamConfig) {
				c.backupUpload = func(_ context.Context, cfg domain.BackupDestinationConfig, key string, f *os.File) error {
					if cfg.Destination.Bucket != "shop-backups" {
						return errors.New("wrong upload bucket")
					}
					data, err := io.ReadAll(f)
					put(key, data)
					return err
				}
			})
			sourceID, sourceSQL := createS3TestDatabase(t, source, engine, version, "shop")
			sourceSQL("CREATE TABLE kept (v VARCHAR(100)); INSERT INTO kept VALUES ('from object')")
			source.setBackupDestination()
			backup := source.waitForBackup(sourceID, source.backUp(sourceID))
			rows := decode[[]domain.Backup](t, backup)
			if len(rows) != 1 || rows[0].State != domain.BackupDone || len(get(rows[0].ObjectKey)) == 0 {
				t.Fatalf("source Backup was not uploaded: %s", backup.body)
			}
			key := rows[0].ObjectKey
			target := newSeam(t, func(c *seamConfig) {
				c.backupUpload = func(context.Context, domain.BackupDestinationConfig, string, *os.File) error {
					return errors.New("S3 unavailable for safety Backup")
				}
			})
			target.edges.BackupDownload = func(_ context.Context, object domain.BackupObject, creds service.BackupReadCredentials, out io.Writer) error {
				if object.Endpoint != "https://objects.example.test" || object.Bucket != "shop-backups" ||
					object.Region != "test-1" || creds.AccessKey != "restore-access" || creds.SecretKey != "restore-secret" || creds.SessionToken != "restore-session" {
					return service.ErrBackupObjectDenied
				}
				if object.Key == "denied" {
					return service.ErrBackupObjectDenied
				}
				if data := get(object.Key); data != nil {
					_, err := out.Write(data)
					return err
				}
				return service.ErrBackupObjectNotFound
			}
			targetUser := "shop"
			if engine == domain.EnginePostgreSQL {
				targetUser = "replacement"
			}
			id, sql := createS3TestDatabase(t, target, engine, version, targetUser)
			list := func() []domain.Backup {
				return decode[[]domain.Backup](t, target.get("/api/v1/databases/"+id+"/backups", withToken(adminToken)))
			}
			destination := target.get(backupDestinationURL, withToken(adminToken))
			if len(list()) != 0 || destination.status != http.StatusOK || field(t, destination, "destination") != nil {
				t.Fatal("fresh installation unexpectedly has Backup history or an S3 destination")
			}
			restore := func(objectKey string) response {
				t.Helper()
				got := target.do(http.MethodPost, "/api/v1/databases/"+id+"/backups/restore-s3",
					fmt.Sprintf(`{"object":{"endpoint":"https://objects.example.test","bucket":"shop-backups","region":"test-1","key":%q},"read_credentials":{"access_key":"restore-access","secret_key":"restore-secret","session_token":"restore-session"}}`, objectKey),
					withToken(adminToken))
				if got.status != http.StatusAccepted || field(t, got, "activity") != "restoring" {
					t.Fatalf("S3 restore: %d %s", got.status, got.body)
				}
				deadline := time.Now().Add(45 * time.Second)
				for {
					got = target.get("/api/v1/databases/"+id, withToken(adminToken))
					if got.status != http.StatusOK {
						t.Fatalf("GET Database: %d %s", got.status, got.body)
					}
					if field(t, got, "activity") != "restoring" {
						for _, secret := range []string{"restore-access", "restore-secret", "restore-session"} {
							if strings.Contains(got.body, secret) || strings.Contains(target.notifyLog.String(), secret) {
								t.Fatal("restore leaked read credentials")
							}
						}
						return got
					}
					if time.Now().After(deadline) {
						t.Fatalf("Database still restoring: %s", got.body)
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			if done := restore(key); field(t, done, "restore_error") != nil {
				t.Fatalf("restore failed: %s", done.body)
			}
			if got := sql("SELECT v FROM kept"); got != "from object" {
				t.Fatalf("restored value = %q", got)
			}
			sql("UPDATE kept SET v = 'before second restore'")
			dump := get(key)
			put("truncated", dump[:len(dump)*2/3])
			put("wrong-engine", []byte("not a database dump"))
			rejected := map[string]string{
				"missing": "not found", "denied": "denied", "truncated": "complete", "wrong-engine": "Backup",
			}
			if engine == domain.EngineMariaDB {
				put("wrong-name", editMariaBackup(t, dump, func(sql string) string {
					return strings.ReplaceAll(sql, "`shop`", "`different`")
				}))
				rejected["wrong-name"] = "different Database"
				put("invalid-sql", editMariaBackup(t, dump, func(sql string) string {
					return strings.Replace(sql, "INSERT INTO", "INVALID SQL INTO", 1)
				}))
				rejected["invalid-sql"] = "in isolation"
				sql("CREATE TABLE target_only (v INT); INSERT INTO target_only VALUES (42)")
				put("missing-drop", editMariaBackup(t, dump, func(sql string) string {
					lines := strings.Split(sql, "\n")
					for i, line := range lines {
						if strings.Contains(line, "DROP DATABASE") {
							return strings.Join(append(lines[:i], lines[i+1:]...), "\n")
						}
					}
					return sql
				}))
				rejected["missing-drop"] = "replace"
			} else {
				tooNew := bytes.Clone(dump)
				tooNew[len("PGDMP")] = 99 // Unsupported custom archive version.
				put("newer-format", tooNew)
				rejected["newer-format"] = "PostgreSQL version"
			}
			for badKey, want := range rejected {
				done := restore(badKey)
				if reason, _ := field(t, done, "restore_error").(string); !strings.Contains(strings.ToLower(reason), strings.ToLower(want)) {
					t.Errorf("restore of %s did not explain the error: %s", badKey, done.body)
				}
				if got := sql("SELECT v FROM kept"); got != "before second restore" {
					t.Fatalf("restore of %s changed target data to %q", badKey, got)
				}
			}
			if engine == domain.EngineMariaDB && sql("SELECT v FROM target_only") != "42" {
				t.Fatal("invalid restore changed the target-only table")
			}
			if done := restore(key); field(t, done, "restore_error") != nil {
				t.Fatalf("restore of populated target failed: %s", done.body)
			}
			if engine == domain.EngineMariaDB && sql("SHOW TABLES LIKE 'target_only'") != "" {
				t.Fatal("valid restore merged into the old target instead of replacing it")
			}
			backups := list()
			if len(backups) != 2 || backups[0].State != domain.BackupDone || backups[0].Kind != domain.BackupBeforeRestore {
				t.Fatalf("wanted only two completed Before restore Backups, got %+v", backups)
			}
			if got := target.restore(id, backups[0].ID); got.status != http.StatusAccepted {
				t.Fatalf("local restore: %d %s", got.status, got.body)
			}
			if done := target.waitForRestore(id); field(t, done, "restore_error") != nil {
				t.Fatalf("local restore failed: %s", done.body)
			}
			if got := sql("SELECT v FROM kept"); got != "before second restore" {
				t.Fatalf("Before restore Backup did not contain the data it replaced: %q", got)
			}

			target.setBackupDestination()
			if done := restore(key); !strings.Contains(done.body, `its \"Before restore\" Backup failed`) {
				t.Fatalf("restore did not report the failed safety Backup: %s", done.body)
			}
			if got := sql("SELECT v FROM kept"); got != "before second restore" {
				t.Fatalf("failed safety Backup did not prevent replacement: %q", got)
			}
		})
	}
}

func editMariaBackup(t *testing.T, data []byte, edit func(string) string) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dump, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	edited := edit(string(dump))
	if edited == string(dump) {
		t.Fatal("test did not change MariaDB dump")
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := io.WriteString(w, edited); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func createS3TestDatabase(t *testing.T, s *seam, engine domain.Engine, version, user string) (string, func(string) string) {
	t.Helper()
	rt := docker.New()
	s.edges.Runtime = s3RestoreTestRuntime{Runtime: rt, watcher: s.runtime}
	s.edges.After = time.After
	s.restart()
	project := s.project()
	created := s.do(http.MethodPost, "/api/v1/databases",
		databaseBody(project, "shop", "engine", fmt.Sprintf("%q", engine), "version", fmt.Sprintf("%q", version), "username", fmt.Sprintf("%q", user)),
		withToken(adminToken))
	if created.status != http.StatusCreated {
		t.Fatalf("create Database: %d %s", created.status, created.body)
	}
	id := field(t, created, "id").(string)
	container := service.DatabaseContainer(domain.Database{ID: id, ProjectID: project, Engine: engine, Version: version, Size: "small"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = rt.Remove(ctx, container.Name)
		_ = rt.RemoveVolume(ctx, container.Mounts[0].Volume)
	})
	deadline := time.Now().Add(45 * time.Second)
	for {
		got := s.get("/api/v1/databases/"+id, withToken(adminToken))
		if got.status != http.StatusOK {
			t.Fatalf("GET Database: %d %s", got.status, got.body)
		}
		if field(t, got, "state") == "running" {
			break
		}
		if field(t, got, "state") != "starting" || time.Now().After(deadline) {
			t.Fatalf("Database did not start: %s", got.body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return id, func(query string) string {
		t.Helper()
		cmd := []string{"psql", "-U", user, "-d", "shop", "-tAc", query}
		if engine == domain.EngineMariaDB {
			cmd = []string{"mariadb", "-h127.0.0.1", "-u" + user, "-pSecret123abc", "-D", "shop", "-NBe", query}
		}
		if code, out, err := rt.Exec(t.Context(), container.Name, cmd); err != nil || code != 0 {
			t.Fatalf("query %q: %d %s %v", query, code, out, err)
		} else {
			return strings.TrimSpace(out)
		}
		return ""
	}
}

type s3RestoreTestRuntime struct {
	*docker.Runtime
	watcher *fakeRuntime
}

func (r s3RestoreTestRuntime) OutOfMemoryKills(ctx context.Context, label string, report func(string, time.Time)) error {
	return r.watcher.OutOfMemoryKills(ctx, label, report)
}

// The drill connects through Docker exec only and doesn't need project bridges.
func (s3RestoreTestRuntime) EnsureNetwork(context.Context, string, map[string]string) error {
	return nil
}

func (r s3RestoreTestRuntime) Start(ctx context.Context, spec service.ContainerSpec) (service.Container, error) {
	spec.Network, spec.AlsoNetwork, spec.Alias = "none", "", ""
	return r.Runtime.Start(ctx, spec)
}
