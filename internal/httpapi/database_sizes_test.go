package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// Sizes: how much CPU and memory a Database's container may use, and
// the engine settings Pantalan tunes for it.

func TestADatabaseGetsItsSizesCPUAndMemoryAndItsEngineTunedForItsConnections(t *testing.T) {
	for _, size := range []struct {
		name        string
		cpus        float64
		memory      int64
		connections int
	}{
		{"small", 0.5, 256 << 20, 30},
		{"medium", 1, 512 << 20, 50},
		{"large", 1, 1 << 30, 100},
		{"xlarge", 2, 2 << 30, 150},
		{"2xlarge", 2, 4 << 30, 200},
	} {
		for engine, flag := range map[string][]string{
			"postgresql": {"-c", fmt.Sprintf("max_connections=%d", size.connections)},
			"mariadb":    {fmt.Sprintf("--max_connections=%d", size.connections)},
		} {
			t.Run(size.name+" "+engine, func(t *testing.T) {
				s := newSeam(t)
				version := map[string]string{"postgresql": "17", "mariadb": "11.4"}[engine]
				got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main",
					"engine", fmt.Sprintf("%q", engine), "version", fmt.Sprintf("%q", version), "size", fmt.Sprintf("%q", size.name)), withToken(adminToken))
				if got.status != http.StatusCreated || field(t, got, "size") != size.name {
					t.Fatalf("POST with size %s = %d %q, want 201 with that size", size.name, got.status, got.body)
				}
				id := field(t, got, "id").(string)
				s.waitForDatabase(id)
				c, ok := s.runtime.databaseContainer(id)
				switch {
				case !ok:
					t.Fatalf("no container runs Database %s", id)
				case c.cpus != size.cpus || c.memory != size.memory:
					t.Errorf("container limits = %v CPUs, %d bytes; want %v, %d", c.cpus, c.memory, size.cpus, size.memory)
				case !containsRun(c.args, flag):
					t.Errorf("args = %q, want %q among them", c.args, flag)
				}
			})
		}
	}
}

// containsRun reports whether want appears in args, in order and side
// by side.
func containsRun(args, want []string) bool {
	for i := range args {
		if slices.Equal(args[i:min(len(args), i+len(want))], want) {
			return true
		}
	}
	return false
}

func TestOnlyTheFiveSizesAreAcceptedAndSmallIsTheDefault(t *testing.T) {
	s := newSeam(t)
	for _, size := range []string{"tiny", "Small", "3xlarge", "custom"} {
		got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "size", fmt.Sprintf("%q", size)), withToken(adminToken))
		if got.status != http.StatusBadRequest || field(t, got, "field") != "size" {
			t.Errorf("POST with size %q = %d %q, want 400 about size", size, got.status, got.body)
		}
	}
	got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main"), withToken(adminToken))
	if got.status != http.StatusCreated || field(t, got, "size") != "small" {
		t.Errorf("POST with no size = %d %q, want 201, small", got.status, got.body)
	}
}

func TestASizeAboveTheNodesCPUsOrMemoryIsRefused(t *testing.T) {
	s := newSeam(t)
	s.runtime.nodeHas(1, 1<<30)
	for _, size := range []string{"xlarge", "2xlarge"} {
		got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "main", "size", fmt.Sprintf("%q", size)), withToken(adminToken))
		if got.status != http.StatusBadRequest || field(t, got, "field") != "size" || !strings.Contains(got.body, "Node") {
			t.Errorf("POST %s on a 1-CPU, 1 GB Node = %d %q, want 400 about size and the Node", size, got.status, got.body)
		}
	}
	id := s.runningDatabaseID("main")
	if got := s.changeSize(id, "large"); got.status != http.StatusOK {
		t.Errorf("PUT size large, the Node's whole = %d %q, want 200", got.status, got.body)
	}
	s.waitForDatabase(id)
	if got := s.changeSize(id, "xlarge"); got.status != http.StatusBadRequest || field(t, got, "field") != "size" {
		t.Errorf("PUT size xlarge on a 1-CPU Node = %d %q, want 400 about size", got.status, got.body)
	}
}

func TestTheCapacityRouteGivesTheNodesTotalsAndTheMemoryDatabasesAlreadyHave(t *testing.T) {
	s := newSeam(t)
	s.runtime.nodeHas(4, 8<<30)
	session := withSession(s.signedIn())
	got := s.get(capacityOf(s.project()), session)
	if got.status != http.StatusOK || got.body != "{\"cpus\":4,\"memory\":8589934592,\"committed_memory\":0}\n" {
		t.Fatalf("GET capacity with no Database = %d %q, want the Node's totals and 0", got.status, got.body)
	}
	s.createDatabase("one")
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "two", "size", `"xlarge"`), session); got.status != http.StatusCreated {
		t.Fatalf("POST xlarge = %d %q", got.status, got.body)
	}
	// Every Database counts, whatever its Project or state.
	other := s.createProject("Other")
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(other, "three", "size", `"medium"`), session); got.status != http.StatusCreated {
		t.Fatalf("POST medium = %d %q", got.status, got.body)
	}
	if got := s.get(capacityOf(s.project()), session); field(t, got, "committed_memory") != float64(256<<20+2<<30+512<<20) {
		t.Errorf("GET capacity = %q, want committed_memory the sum of their Sizes' memory", got.body)
	}
	if got := s.get(capacityOf(s.project())); got.status != http.StatusUnauthorized {
		t.Errorf("GET capacity with no credential = %d, want 401", got.status)
	}
}

// capacityOf is the capacity route of the App Node of the Project with
// ID project.
func capacityOf(project string) string {
	return "/api/v1/databases/capacity?project_id=" + project
}

func TestTheCapacityRouteGivesTheTotalsAndCommittedMemoryOfTheProjectsAppNode(t *testing.T) {
	s := newSeam(t)
	s.runtime.nodeHas(4, 8<<30)
	here := s.project()
	s.createDatabase("here")
	node, _, _ := s.readyAppNode("node-b")
	s.appNode(node).nodeHas(2, 4<<30)
	s.onNode(node)
	if got := s.do(http.MethodPost, "/api/v1/databases", databaseBody(s.project(), "there", "size", `"medium"`, "node_id", `"`+node+`"`), withToken(adminToken)); got.status != http.StatusCreated {
		t.Fatalf("POST medium on node-b = %d %q", got.status, got.body)
	}

	if got := s.get(capacityOf(s.project()), withToken(adminToken)); got.body != "{\"cpus\":2,\"memory\":4294967296,\"committed_memory\":536870912}\n" {
		t.Errorf("GET node-b's capacity = %d %q, want its totals and its one medium Database", got.status, got.body)
	}
	if got := s.get(capacityOf(here), withToken(adminToken)); got.body != "{\"cpus\":4,\"memory\":8589934592,\"committed_memory\":268435456}\n" {
		t.Errorf("GET the first Node's capacity = %d %q, want its totals and its one small Database", got.status, got.body)
	}
	if got := s.get("/api/v1/databases/capacity", withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("GET capacity of no Project = %d %q, want 400", got.status, got.body)
	}
}
