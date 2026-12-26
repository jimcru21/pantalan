package backupstorage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	bucket    = "backup-bucket"
	key       = "database/backup.sql"
	accessKey = "fixture-access"
	secretKey = "fixture-secret"
)

func destinationAt(endpoint string) domain.BackupDestinationConfig {
	return domain.BackupDestinationConfig{
		Destination: domain.BackupDestination{Endpoint: endpoint, Region: "region-1", Bucket: bucket},
		AccessKey:   accessKey, SecretKey: secretKey,
	}
}

func TestUploadHTTPS(t *testing.T) {
	for _, result := range []int{http.StatusOK, http.StatusAccepted, http.StatusForbidden, http.StatusFound} {
		t.Run(http.StatusText(result), func(t *testing.T) {
			var redirected atomic.Bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Query().Has("versioning") {
					io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
					return
				}
				if r.URL.Path == "/redirect" {
					redirected.Store(true)
					return
				}
				if r.Method != http.MethodPut || r.URL.Path != "/backup-bucket/database/backup.sql" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=fixture-access/") || !strings.Contains(auth, "/region-1/s3/aws4_request") {
					t.Error("request did not use configured S3 access key and region")
				}
				checkNoOptionalChecksum(t, r)
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != "validated backup" {
					t.Errorf("unexpected request body: %q, %v", body, err)
				}
				if result == http.StatusFound {
					w.Header().Set("Location", "/redirect")
				}
				if result == http.StatusOK || result == http.StatusAccepted {
					w.Header().Set("ETag", `"backup"`)
					w.Header().Set("X-Amz-Version-Id", "put-version")
				}
				w.WriteHeader(result)
				if result == http.StatusForbidden {
					io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>provider text fixture-access fixture-secret</Message></Error>")
				}
			}))
			defer srv.Close()
			f := backupFile(t, 0, "validated backup")
			version, err := uploadTo(t.Context(), srv.Client().Transport, destinationAt(srv.URL), key, f, true)
			if result == http.StatusOK && (err != nil || version != "put-version") {
				t.Fatalf("upload version %q, err: %v", version, err)
			}
			if result != http.StatusOK && (err == nil || strings.Contains(err.Error(), "fixture-") || strings.Contains(err.Error(), "provider text")) {
				t.Fatalf("expected a sanitized upload failure, got %v", err)
			}
			if redirected.Load() {
				t.Error("upload followed an HTTP redirect")
			}
		})
	}
}

func TestUploadIgnoresUnaddressableVersionReceipt(t *testing.T) {
	for _, outcome := range []struct {
		name, status, want string
		deny               bool
	}{
		{name: "unversioned bucket"},
		{name: "versioned bucket", status: "<Status>Enabled</Status>", want: "upload-receipt"},
		{name: "write-only credential", deny: true, want: "upload-receipt"},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Query().Has("versioning"):
					if outcome.deny {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					io.WriteString(w, "<VersioningConfiguration>"+outcome.status+"</VersioningConfiguration>")
				case r.Method == http.MethodPut:
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("ETag", `"backup"`)
					w.Header().Set("X-Amz-Version-Id", "upload-receipt")
				default:
					t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()
			version, err := uploadTo(t.Context(), srv.Client().Transport, destinationAt(srv.URL), key, backupFile(t, 0, "contents"), true)
			if err != nil || version != outcome.want {
				t.Fatalf("upload version = %q, err = %v; want %q", version, err, outcome.want)
			}
		})
	}
}

func TestUploadRejectsInsecureEndpoint(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("upload reached an untrusted endpoint")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	f := backupFile(t, 0, "validated backup")
	for _, endpoint := range []string{srv.URL, strings.Replace(srv.URL, "https:", "http:", 1)} {
		if err := Upload(t.Context(), destinationAt(endpoint), key, f); err == nil {
			t.Errorf("upload accepted insecure endpoint %s", endpoint)
		}
	}
}

func TestUploadMultipart(t *testing.T) {
	for _, outcome := range []string{"complete", "reject completion", "defer completion", "cancel part"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var completion, abort atomic.Bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				checkNoOptionalChecksum(t, r)
				q := r.URL.Query()
				switch {
				case r.Method == http.MethodGet && q.Has("versioning"):
					io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
				case r.Method == http.MethodPost && q.Has("uploads"):
					io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>fixture-id</UploadId></InitiateMultipartUploadResult>")
				case r.Method == http.MethodPut && q.Get("uploadId") == "fixture-id":
					if outcome == "cancel part" {
						cancel()
						return
					}
					switch q.Get("partNumber") {
					case "1":
						if n, err := io.Copy(io.Discard, r.Body); n != 8<<20 || err != nil {
							t.Errorf("first part: %d bytes, %v", n, err)
						}
						w.Header().Set("ETag", `"first"`)
					case "2":
						if b, err := io.ReadAll(r.Body); string(b) != "tail" || err != nil {
							t.Errorf("last part: %q, %v", b, err)
						}
						w.Header().Set("ETag", `"last"`)
					default:
						t.Errorf("unexpected part number: %q", q.Get("partNumber"))
					}
				case r.Method == http.MethodPost && q.Get("uploadId") == "fixture-id":
					completion.Store(true)
					w.Header().Set("X-Amz-Version-Id", "multipart-version")
					b, err := io.ReadAll(r.Body)
					if err != nil || !strings.Contains(string(b), "<PartNumber>1</PartNumber>") || !strings.Contains(string(b), "<PartNumber>2</PartNumber>") {
						t.Errorf("invalid completion document: %q, %v", b, err)
					}
					if outcome == "reject completion" {
						io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>fixture-secret</Message></Error>")
						return
					}
					if outcome == "defer completion" {
						w.WriteHeader(http.StatusAccepted)
					}
					io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"complete"</ETag></CompleteMultipartUploadResult>`)
				case r.Method == http.MethodDelete && q.Get("uploadId") == "fixture-id":
					abort.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()
			f := backupFile(t, 8<<20, "tail")
			version, err := uploadTo(ctx, srv.Client().Transport, destinationAt(srv.URL), key, f, true)
			switch outcome {
			case "complete":
				if err != nil || !completion.Load() || abort.Load() || version != "multipart-version" {
					t.Fatalf("expected completed upload without abort, got version %q, err: %v", version, err)
				}
			case "reject completion", "defer completion":
				if err == nil || strings.Contains(err.Error(), secretKey) || !completion.Load() || !abort.Load() {
					t.Fatalf("expected sanitized rejection and abort, got %v", err)
				}
			case "cancel part":
				if !errors.Is(err, context.Canceled) || completion.Load() || !abort.Load() {
					t.Fatalf("expected canceled upload and abort, got %v", err)
				}
			}
		})
	}
}

func backupFile(t *testing.T, offset int64, contents string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "backup")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err := f.WriteAt([]byte(contents), offset); err != nil {
		t.Fatal(err)
	}
	return f
}

func checkNoOptionalChecksum(t *testing.T, r *http.Request) {
	t.Helper()
	for name := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "x-amz-checksum-") || name == "x-amz-sdk-checksum-algorithm" || name == "x-amz-trailer" {
			t.Errorf("unexpected optional checksum header: %s", name)
		}
	}
}
