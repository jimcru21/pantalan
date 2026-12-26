package backupstorage

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestDownloadVolumeBackupReportsFullScratchDisk(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "artifact bytes")
	}))
	defer srv.Close()
	err := downloadFrom(t.Context(), srv.Client().Transport, domain.BackupObject{Endpoint: srv.URL, Bucket: bucket, Region: "region-1", Key: key},
		service.VolumeRestoreCredentials{AccessKey: accessKey, SecretKey: secretKey}, fullScratchDisk{})
	if err == nil || !strings.Contains(err.Error(), "Not enough space on Pantalan's Node") {
		t.Fatalf("expected local capacity failure, got %v", err)
	}
}

type fullScratchDisk struct{}

func (fullScratchDisk) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

func TestDownloadExactVolumeBackup(t *testing.T) {
	for _, outcome := range []string{"exact object", "redirect", "missing object", "access denied", "partial response", "wrong version", "missing version", "incomplete body"} {
		t.Run(outcome, func(t *testing.T) {
			const objectKey = "volumes/app-1/a +?#%.backup"
			const version = "+version/1="
			var redirected atomic.Bool
			redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				redirected.Store(true)
				w.WriteHeader(http.StatusOK)
			}))
			defer redirect.Close()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/backup-bucket/"+objectKey || r.URL.Query().Get("versionId") != version || r.Header.Get("Range") != "" {
					t.Errorf("unexpected object request: %s %s", r.Method, r.URL)
				}
				if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=restore-access/") || !strings.Contains(auth, "/region-1/s3/aws4_request") || r.Header.Get("X-Amz-Security-Token") != "restore-session" {
					t.Error("request did not sign with the operation's credentials and signing region")
				}
				switch outcome {
				case "exact object":
					w.Header().Set("x-amz-version-id", version)
					io.WriteString(w, "encrypted bytes")
				case "redirect":
					http.Redirect(w, r, redirect.URL, http.StatusTemporaryRedirect)
				case "access denied":
					w.WriteHeader(http.StatusForbidden)
					io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>provider text restore-secret</Message></Error>")
				case "missing object":
					w.WriteHeader(http.StatusNotFound)
					io.WriteString(w, "<Error><Code>NoSuchKey</Code><Message>provider text restore-secret</Message></Error>")
				case "partial response":
					w.WriteHeader(http.StatusPartialContent)
					io.WriteString(w, "partial bytes")
				case "wrong version":
					w.Header().Set("x-amz-version-id", "another-version")
					io.WriteString(w, "unrequested bytes")
				case "missing version":
					io.WriteString(w, "unconfirmed bytes")
				case "incomplete body":
					w.Header().Set("x-amz-version-id", version)
					w.Header().Set("Content-Length", "100")
					io.WriteString(w, "truncated bytes")
				}
			}))
			defer srv.Close()
			var out bytes.Buffer
			err := downloadFrom(t.Context(), srv.Client().Transport, domain.BackupObject{Endpoint: srv.URL, Bucket: bucket, Region: "region-1", Key: objectKey, VersionID: version},
				service.VolumeRestoreCredentials{AccessKey: "restore-access", SecretKey: "restore-secret", SessionToken: "restore-session"}, &out)
			if outcome == "exact object" {
				if err != nil || out.String() != "encrypted bytes" {
					t.Fatalf("downloaded %q, %v", out.String(), err)
				}
			} else if err == nil || strings.Contains(err.Error(), "restore-secret") || strings.Contains(err.Error(), "provider text") || outcome != "incomplete body" && out.Len() != 0 {
				t.Fatalf("unsafe download result: %d bytes, %v", out.Len(), err)
			}
			if redirected.Load() {
				t.Fatal("S3 redirected the download to another origin")
			}
			want := map[string]error{
				"missing object":  service.ErrBackupObjectNotFound,
				"access denied":   service.ErrBackupObjectDenied,
				"incomplete body": service.ErrBackupObjectIncomplete,
			}[outcome]
			if want != nil && !errors.Is(err, want) {
				t.Fatalf("download error = %v, want %v", err, want)
			}
		})
	}
}
