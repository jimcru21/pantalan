package httpapi_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The Database Log: what a Database's container writes, streamed like
// the App Log. The fake runtime's containers are written to by name.

// databaseLogPath is the Database Log stream of the Database with ID id.
func databaseLogPath(id string) string { return "/api/v1/databases/" + id + "/log/stream" }

// runningDatabase creates a Database, waits for it to run, and returns
// its ID and its container's name.
func (s *seam) runningDatabase(name string) (id, ctr string) {
	s.t.Helper()
	id = s.createDatabase(name)
	if got := s.waitForDatabase(id); field(s.t, got, "state") != "running" {
		s.t.Fatalf("Database %s = %q, want running", name, got.body)
	}
	return id, "pantalan-db-" + id
}

func TestADatabaseLogStartsFromItsLast200LinesAndFollowsNewOutput(t *testing.T) {
	s := newSeam(t)
	id, ctr := s.runningDatabase("main")
	for i := 1; i <= 250; i++ {
		s.runtime.print(ctr, fmt.Sprintf("line %d\n", i))
	}

	es := s.stream(databaseLogPath(id), withToken(adminToken))
	text, _ := textUntil(t, es, "line 250\n")
	var want strings.Builder
	for i := 51; i <= 250; i++ {
		fmt.Fprintf(&want, "line %d\n", i)
	}
	if text != want.String() {
		t.Errorf("first look at the Database Log = %q..., want lines 51 to 250", text[:min(len(text), 40)])
	}

	s.runtime.printErr(ctr, "\x1b[1mLOG:\x1b[0m checkpoint starting\n")
	if text, _ := textUntil(t, es, "checkpoint starting\n"); text != "LOG: checkpoint starting\n" {
		t.Errorf("then = %q, want the new line from stderr without colour codes", text)
	}
}

func TestADatabaseLogGoesOnWhenDockerRestartsItsContainer(t *testing.T) {
	s := newSeam(t)
	id, ctr := s.runningDatabase("main")
	s.runtime.print(ctr, "ready\n")
	es := s.stream(databaseLogPath(id), withToken(adminToken))
	textUntil(t, es, "ready\n")

	s.runtime.restart(ctr) // a crash: Docker starts it again
	s.clock.waitForTimer(t)
	s.runtime.print(ctr, "ready again\n")
	s.clock.advance(time.Second)

	if text, _ := textUntil(t, es, "ready again\n"); text != "ready again\n" {
		t.Errorf("after the restart = %q, want only the new output", text)
	}
}

func TestADatabaseLogEndsWithDoneWhenTheDatabaseStops(t *testing.T) {
	s := newSeam(t)
	id, ctr := s.runningDatabase("main")
	s.runtime.print(ctr, "ready\n")
	es := s.stream(databaseLogPath(id), withToken(adminToken))
	textUntil(t, es, "ready\n")

	s.databaseAction(id, "stop")

	if ev, ok := es.next(); !ok || ev.event != "done" || ev.data != "stopped" {
		t.Fatalf("after Stop: %+v (open: %v), want done: stopped", ev, ok)
	}
	es.ended()

	// A stopped Database's log shows its last lines, then ends.
	again := s.stream(databaseLogPath(id), withToken(adminToken))
	textUntil(t, again, "ready\n")
	if ev, ok := again.next(); !ok || ev.event != "done" || ev.data != "stopped" {
		t.Fatalf("the log of a stopped Database: %+v (open: %v), want done: stopped", ev, ok)
	}
}

func TestAReconnectedDatabaseLogGoesOnAfterTheLastLineItGot(t *testing.T) {
	s := newSeam(t)
	id, ctr := s.runningDatabase("main")
	s.runtime.print(ctr, "one\n")
	es := s.stream(databaseLogPath(id), withToken(adminToken))
	_, lastID := textUntil(t, es, "one\n")
	es.close()
	nanos, err := strconv.ParseInt(lastID, 10, 64)
	if err != nil || nanos <= 0 || time.Unix(0, nanos).Year() != 2026 {
		t.Fatalf("Database Log event ID = %q, want a Unix nanosecond timestamp for the fixture's output", lastID)
	}

	s.runtime.print(ctr, "two\n")
	again := s.stream(databaseLogPath(id), withToken(adminToken), withHeader("Last-Event-ID", lastID))
	if text, _ := textUntil(t, again, "two\n"); text != "two\n" {
		t.Errorf("after reconnecting = %q, want only what came after one", text)
	}
}

func TestADatabaseLogRejectsInvalidCursorsButAcceptsAnOlderTimestamp(t *testing.T) {
	s := newSeam(t)
	id, ctr := s.runningDatabase("main")
	path := databaseLogPath(id)
	token := withToken(adminToken)
	s.runtime.print(ctr, "first retained line\n")
	s.databaseAction(id, "stop")

	for _, cursor := range []string{"abc", "0", "-1"} {
		got := s.get(path, token, withHeader("Last-Event-ID", cursor))
		if got.status != http.StatusBadRequest {
			t.Errorf("Last-Event-ID %q = %d %q, want 400", cursor, got.status, got.body)
		}
	}

	// A timestamp before the available history is not tied to a container
	// generation. It can replay retained output; it cannot recover pruned lines.
	es := s.stream(path, token, withHeader("Last-Event-ID", "1"))
	if ev, ok := es.next(); !ok || ev.event != "message" || ev.data != "first retained line\n" {
		t.Fatalf("reconnect from an older timestamp = %+v (open: %v), want the retained line", ev, ok)
	}
	if ev, ok := es.next(); !ok || ev.event != "done" || ev.data != "stopped" {
		t.Fatalf("after the retained line = %+v (open: %v), want done: stopped", ev, ok)
	}
	es.ended()
}

func TestTheLogOfAnUnknownDatabaseIsNotFound(t *testing.T) {
	s := newSeam(t)
	if got := s.get(databaseLogPath("nope"), withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET = %d %q, want 404", got.status, got.body)
	}
}
