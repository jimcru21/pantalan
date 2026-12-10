package httpapi_test

import (
	"net/http"
	"testing"
)

func TestADatabaseReportsTheStorageItsVolumeUses(t *testing.T) {
	s := newSeam(t)
	id, _ := s.runningDatabase("main")
	s.runtime.writeVolume(s.volumeOf(id), "twelve bytes")

	got := s.get("/api/v1/databases/"+id+"/storage", withToken(adminToken))
	if got.status != http.StatusOK || field(t, got, "used") != 12.0 {
		t.Errorf("GET storage = %d %q, want 200 and 12 bytes used", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/nope/storage", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET storage of an unknown Database = %d, want 404", got.status)
	}
}
