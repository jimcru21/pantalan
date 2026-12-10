package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

// Change password: an SQL statement run inside the Database's container,
// then the new value stored.

// changePassword POSTs password to the Database's password route.
func (s *seam) changePassword(id, password string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/databases/"+id+"/password", `{"password":"`+password+`"}`, withToken(adminToken))
}

// passwordOf is the Database's password, as its connection route shows it.
func (s *seam) passwordOf(id string) any {
	s.t.Helper()
	return field(s.t, s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken)), "password")
}

func TestAPasswordChangeIsRefusedUnlessTheDatabaseRunsAndTheEngineTakesIt(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	old := s.passwordOf(id)
	const next = "N3wPassword"

	if got := s.changePassword(id, "not-alphanumeric!"); got.status != http.StatusBadRequest || !strings.Contains(got.body, "letters and digits") {
		t.Errorf("POST a password with symbols = %d %q, want 400 naming the rule", got.status, got.body)
	}
	if got := s.changePassword("nope", next); got.status != http.StatusNotFound {
		t.Errorf("POST password of an unknown Database = %d %q, want 404", got.status, got.body)
	}

	s.runtime.execAnswers(1, "ERROR:  role \"shop\" does not exist")
	if got := s.changePassword(id, next); got.status/100 != 5 {
		t.Errorf("POST password the engine refuses = %d %q, want a server error", got.status, got.body)
	}
	s.runtime.execAnswers(0, "")

	held := s.runtime.holdStreams()
	backup := s.backUp(id)
	if got := s.changePassword(id, next); got.status != http.StatusConflict || !strings.Contains(got.body, "Backup") {
		t.Errorf("POST password while backing up = %d %q, want 409 about the Backup", got.status, got.body)
	}
	held.finish()
	s.waitForBackup(id, backup)

	s.databaseAction(id, "stop")
	if got := s.changePassword(id, next); got.status != http.StatusConflict || !strings.Contains(got.body, "isn't running") {
		t.Errorf("POST password of a stopped Database = %d %q, want 409, not running", got.status, got.body)
	}
	if got := s.passwordOf(id); got != old {
		t.Errorf("password after the refused changes = %q, want still %q", got, old)
	}
}

func TestChangingARunningDatabasesPasswordShowsTheNewOneOnThePasswordRoute(t *testing.T) {
	s := newSeam(t)
	id := s.runningDatabaseID("main")
	const next = "N3wPasswordN3wPasswordN3wPasswor"

	if got := s.changePassword(id, next); got.status != http.StatusNoContent {
		t.Fatalf("POST password = %d %q, want 204", got.status, got.body)
	}
	got := s.get("/api/v1/databases/"+id+"/connection", withToken(adminToken))
	if field(t, got, "password") != next || !strings.Contains(field(t, got, "url").(string), ":"+next+"@") {
		t.Errorf("GET connection after the change = %q, want the new password in it", got.body)
	}
	if got := s.get("/api/v1/databases/"+id, withToken(adminToken)); strings.Contains(got.body, next) {
		t.Errorf("GET the Database = %q, want no password in it", got.body)
	}
}
