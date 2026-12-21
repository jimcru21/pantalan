package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

const backupDestinationURL = "/api/v1/backup-destination"
const backupDestinationBody = `{"provider":"custom","endpoint":"https://objects.example.test","bucket":"shop-backups","region":"test-1","access_key":"fixture-access-key","secret_key":"fixture-secret-key"}`

func TestBackupDestinationRequiresHTTPSAndKeepsCredentialsWriteOnly(t *testing.T) {
	s := newSeam(t)
	for _, endpoint := range []string{"http://objects.example.test", "https://someone:password@objects.example.test", "https://objects.example.test/?token=oops", "https://objects.example.test/bucket"} {
		body := strings.Replace(backupDestinationBody, "https://objects.example.test", endpoint, 1)
		if got := s.do(http.MethodPut, backupDestinationURL, body, withToken(adminToken)); got.status != http.StatusBadRequest {
			t.Errorf("endpoint %q: PUT returned %d, want 400", endpoint, got.status)
		}
	}
	if got := s.do(http.MethodPut, backupDestinationURL, backupDestinationBody); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PUT = %d, want 401", got.status)
	}
	checkSaved := func(got response) {
		t.Helper()
		if got.status != http.StatusOK || !strings.Contains(got.body, `"bucket":"shop-backups"`) || strings.Contains(got.body, "fixture-") || strings.Contains(got.body, `"access_key"`) || strings.Contains(got.body, `"secret_key"`) {
			t.Fatalf("settings response = %d %q, want saved metadata only", got.status, got.body)
		}
	}
	checkSaved(s.do(http.MethodPut, backupDestinationURL, backupDestinationBody, withToken(adminToken)))
	s.restart()
	checkSaved(s.get(backupDestinationURL, withToken(adminToken)))
	if got := s.do(http.MethodDelete, backupDestinationURL, "", withToken(adminToken)); got.status != http.StatusOK || !strings.Contains(got.body, `"destination":null`) {
		t.Fatalf("DELETE = %d %q, want 200 with no destination", got.status, got.body)
	}
}
