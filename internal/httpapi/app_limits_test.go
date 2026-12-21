package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

// Limits: the CPU and memory an App's container may use, set in its
// settings and applied from its next Deployment.

// setLimits saves the App's settings as createPrivateApp made them, with
// limits (JSON fields, such as `"cpu_limit":0.5`) added.
func (s *seam) setLimits(app, name, limits string) response {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"name":%q,"repo_url":"https://example.test/acme/%s.git","branch":"main","port":8080`, s.project(), name, name)
	if limits != "" {
		body += "," + limits
	}
	return s.do(http.MethodPut, "/api/v1/apps/"+app, body+"}", withToken(adminToken))
}

func TestAnAppsLimitsAreSetChangedAndClearedEachOnItsOwn(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "cpu_limit") != nil || field(t, got, "memory_limit_mb") != nil {
		t.Fatalf("a new App = %q, want no Limits", got.body)
	}
	for _, step := range []struct {
		limits   string
		cpu, mem any
	}{
		{`"cpu_limit":0.5,"memory_limit_mb":512`, 0.5, 512.0},
		{`"cpu_limit":2.25`, 2.25, nil},
		{`"memory_limit_mb":64`, nil, 64.0},
		{"", nil, nil},
	} {
		got := s.setLimits(app, "web", step.limits)
		if got.status != http.StatusOK || field(t, got, "cpu_limit") != step.cpu || field(t, got, "memory_limit_mb") != step.mem {
			t.Errorf("PUT with {%s} = %d %q, want 200 with cpu_limit %v and memory_limit_mb %v", step.limits, got.status, got.body, step.cpu, step.mem)
		}
		if read := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, read, "cpu_limit") != step.cpu || field(t, read, "memory_limit_mb") != step.mem {
			t.Errorf("GET after PUT {%s} = %q, want cpu_limit %v and memory_limit_mb %v", step.limits, read.body, step.cpu, step.mem)
		}
	}
}

func TestLimitsOutsideWhatTheNodeHasAreRefusedOnTheFieldAtFault(t *testing.T) {
	s := newSeam(t)
	s.runtime.nodeHas(4, 8<<30)
	app := s.createApp("web")
	for limits, fault := range map[string]string{
		`"cpu_limit":0.001`:                    "cpu_limit",
		`"cpu_limit":0`:                        "cpu_limit",
		`"cpu_limit":4.5`:                      "cpu_limit",
		`"memory_limit_mb":5`:                  "memory_limit_mb",
		`"memory_limit_mb":-1`:                 "memory_limit_mb",
		`"memory_limit_mb":8193`:               "memory_limit_mb",
		`"cpu_limit":1,"memory_limit_mb":1e12`: "memory_limit_mb",
	} {
		if got := s.setLimits(app, "web", limits); got.status != http.StatusBadRequest || field(t, got, "field") != fault {
			t.Errorf("PUT with {%s} on a 4-CPU, 8 GB Node = %d %q, want 400 about %s", limits, got.status, got.body, fault)
		}
	}
	for _, limits := range []string{`"cpu_limit":0.01,"memory_limit_mb":6`, `"cpu_limit":4,"memory_limit_mb":8192`} {
		if got := s.setLimits(app, "web", limits); got.status != http.StatusOK {
			t.Errorf("PUT with {%s} on a 4-CPU, 8 GB Node = %d %q, want 200", limits, got.status, got.body)
		}
	}
}

// limitsOf is the CPUs and memory (bytes) the container with ID id was
// started with.
func (r *fakeRuntime) limitsOf(id string) (float64, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.containers[id]
	return c.cpus, c.memory
}

func TestEachDeploymentStartsItsContainerWithTheLimitsTheAppHasThen(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	first := s.deploy(app, "v1")
	s.runQueued()
	unlimited := s.liveContainer(app)
	if cpus, memory := s.runtime.limitsOf(unlimited); cpus != 0 || memory != 0 {
		t.Fatalf("an App with no Limits started with %v CPUs, %d bytes; want no limit", cpus, memory)
	}

	if got := s.setLimits(app, "web", `"cpu_limit":1.5,"memory_limit_mb":512`); got.status != http.StatusOK {
		t.Fatalf("PUT Limits = %d %q", got.status, got.body)
	}
	if live := s.liveContainer(app); live != unlimited {
		t.Errorf("after saving Limits the live container = %s, want %s left running", live, unlimited)
	}
	if cpus, memory := s.runtime.limitsOf(unlimited); cpus != 0 || memory != 0 {
		t.Errorf("after saving Limits the live container has %v CPUs, %d bytes; want it untouched", cpus, memory)
	}

	s.deploy(app, "v2")
	s.runQueued()
	if cpus, memory := s.runtime.limitsOf(s.liveContainer(app)); cpus != 1.5 || memory != 512<<20 {
		t.Errorf("the next Deployment started with %v CPUs, %d bytes; want 1.5 and 512 MB", cpus, memory)
	}

	// A redeploy of a Deployment made before the Limits uses them too.
	if got := s.setLimits(app, "web", `"memory_limit_mb":256`); got.status != http.StatusOK {
		t.Fatalf("PUT Limits = %d %q", got.status, got.body)
	}
	if got := s.redeploy(app, first, withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("redeploy = %d %q", got.status, got.body)
	}
	s.runQueued()
	if cpus, memory := s.runtime.limitsOf(s.liveContainer(app)); cpus != 0 || memory != 256<<20 {
		t.Errorf("the redeploy started with %v CPUs, %d bytes; want the App's current Limits: no CPU limit, 256 MB", cpus, memory)
	}
}

func TestTheCapacityCountsAppsMemoryLimitsWithTheDatabasesSizes(t *testing.T) {
	s := newSeam(t)
	s.createDatabase("db") // small: 256 MB
	limited, other := s.createApp("limited"), s.createApp("other")
	s.createApp("unlimited")
	for app, limits := range map[string]string{limited: `"memory_limit_mb":512`, other: `"cpu_limit":2`} {
		name := map[string]string{limited: "limited", other: "other"}[app]
		if got := s.setLimits(app, name, limits); got.status != http.StatusOK {
			t.Fatalf("PUT Limits = %d %q", got.status, got.body)
		}
	}
	if got := s.get("/api/v1/nodes/node/capacity", withToken(adminToken)); field(t, got, "committed_memory") != float64(256<<20+512<<20) {
		t.Errorf("GET capacity = %q, want committed_memory the small Database's 256 MB and the one App memory Limit's 512 MB", got.body)
	}
}
