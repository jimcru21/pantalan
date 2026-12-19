package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// An App's and a Database's Usage: once a minute, a point from the
// stats of their running container, charted per range.

// usageMinute moves the clock a minute on and runs the Usage collector
// for that minute, returning once it has recorded it.
func (s *seam) usageMinute() {
	s.t.Helper()
	s.clock.advance(time.Minute)
	s.usageTicks <- s.clock.Now()
	// Taken once that minute is recorded; a minute already recorded
	// records nothing.
	s.usageTicks <- time.Time{}
}

// usageBody is the JSON of GET …/usage.
type usageBody struct {
	Range       string `json:"range"`
	StepSeconds int    `json:"step_seconds"`
	Buckets     []struct {
		At          string   `json:"at"`
		CPU         *float64 `json:"cpu"`
		MemoryUsed  *float64 `json:"memory_used"`
		MemoryLimit *float64 `json:"memory_limit"`
		Requests    *float64 `json:"requests"`
		Errors      *float64 `json:"errors"`
		P95Ms       *float64 `json:"p95_ms"`
		Connections *float64 `json:"connections"`
		DataBytes   *float64 `json:"data_bytes"`
	} `json:"buckets"`
	MaxConnections int  `json:"max_connections"`
	NoLimit        bool `json:"no_limit"`
	Deployments    []struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
		LiveAt   string `json:"live_at"`
	} `json:"deployments"`
	Crashes []usageCrash `json:"crashes"`
}

// usage reads GET path?range=r, failing unless it is a 200.
func (s *seam) usage(path, r string) usageBody {
	s.t.Helper()
	got := s.get(path+"?range="+r, withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET %s?range=%s = %d %q, want 200", path, r, got.status, got.body)
	}
	var u usageBody
	if err := json.Unmarshal([]byte(got.body), &u); err != nil {
		s.t.Fatalf("GET %s body %q: %v", path, got.body, err)
	}
	return u
}

// appContainer is a running container of the App's Deployment dep.
func appContainer(id, app, dep string) nodeinfo.Container {
	return nodeinfo.Container{ID: id, State: "running", Labels: map[string]string{domain.AppLabel: app, domain.DeploymentLabel: dep}}
}

func ptr[T any](v T) *T { return &v }

// val is *p, or -1 for a gap.
func val(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestAMinutesPointHoldsTheAverageCPUOverTheMinuteAndTheMemoryRead(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	live := s.deploy(app, "")
	s.runQueued()
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live)}
		d.stats = map[string]nodeinfo.ContainerStats{"c-web": {MemUsed: 100 << 20, MemLimit: 1 << 30, CPUTotal: 10e9, SystemCPUTotal: 400e9, OnlineCPUs: 4}}
	})
	s.usageMinute()
	// 30 s of CPU in the minute, on a Node with 4 CPUs: half a CPU.
	s.docker.change(func(d *fakeDocker) {
		d.stats["c-web"] = nodeinfo.ContainerStats{MemUsed: 300 << 20, MemLimit: 1 << 30, CPUTotal: 40e9, SystemCPUTotal: 640e9, OnlineCPUs: 4}
	})
	s.usageMinute()

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	last, before := u.Buckets[len(u.Buckets)-1], u.Buckets[len(u.Buckets)-2]
	if last.At != "2026-01-02T03:06:00Z" || val(last.CPU) != 0.5 || val(last.MemoryUsed) != 300<<20 || val(last.MemoryLimit) != 1<<30 {
		t.Errorf("the last minute = %+v at %s, want CPU 0.5 and 300 MiB of 1 GiB at 03:06", last, last.At)
	}
	if before.At != "2026-01-02T03:05:00Z" || before.CPU != nil || val(before.MemoryUsed) != 100<<20 {
		t.Errorf("the first minute = %+v at %s, want no CPU yet and 100 MiB at 03:05", before, before.At)
	}
}

func TestEachRangeAnswersEveryGroupWithCPUAveragedMemoryHighestAndGapsAsNull(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	live := s.deploy(app, "")
	s.runQueued()
	s.clock.advance(55 * time.Second) // to 03:05:00, a whole 5 minutes
	// Each minute: 15 s of CPU more (a quarter of a CPU), then 45 s (three
	// quarters), on a Node with 1 CPU; memory 100, 300, then 200 MiB.
	reads := []nodeinfo.ContainerStats{
		{MemUsed: 100 << 20, MemLimit: 1 << 30, CPUTotal: 0, SystemCPUTotal: 0, OnlineCPUs: 1},
		{MemUsed: 300 << 20, MemLimit: 1 << 30, CPUTotal: 15e9, SystemCPUTotal: 60e9, OnlineCPUs: 1},
		{MemUsed: 200 << 20, MemLimit: 1 << 30, CPUTotal: 60e9, SystemCPUTotal: 120e9, OnlineCPUs: 1},
	}
	s.docker.change(func(d *fakeDocker) { d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live)} })
	for _, read := range reads {
		s.docker.change(func(d *fakeDocker) { d.stats = map[string]nodeinfo.ContainerStats{"c-web": read} })
		s.usageMinute() // 03:06, 03:07, 03:08
	}
	s.docker.change(func(d *fakeDocker) { d.stats = nil }) // a failed read
	s.usageMinute()                                        // 03:09: a gap

	for _, tc := range []struct {
		rng       string
		buckets   int
		step      int
		at        string // the group holding the points
		cpu, used float64
	}{
		{"1h", 60, 60, "2026-01-02T03:08:00Z", 0.75, 200 << 20},
		{"24h", 288, 300, "2026-01-02T03:05:00Z", 0.5, 300 << 20},
		{"7d", 336, 1800, "2026-01-02T03:00:00Z", 0.5, 300 << 20},
	} {
		u := s.usage("/api/v1/apps/"+app+"/usage", tc.rng)
		if u.Range != tc.rng || u.StepSeconds != tc.step || len(u.Buckets) != tc.buckets {
			t.Fatalf("%s: range %q, step %d, %d buckets, want %d of %d s", tc.rng, u.Range, u.StepSeconds, len(u.Buckets), tc.buckets, tc.step)
		}
		var held []string
		for _, b := range u.Buckets {
			if b.MemoryUsed != nil {
				held = append(held, b.At)
			}
		}
		if tc.rng != "1h" {
			b := u.Buckets[len(u.Buckets)-1]
			if b.At != tc.at || val(b.CPU) != tc.cpu || val(b.MemoryUsed) != tc.used || len(held) != 1 {
				t.Errorf("%s: the last group = %+v at %s (groups with points %v), want only it, at %s, CPU %v, memory %v", tc.rng, b, b.At, held, tc.at, tc.cpu, tc.used)
			}
			continue
		}
		if want := []string{"2026-01-02T03:06:00Z", "2026-01-02T03:07:00Z", "2026-01-02T03:08:00Z"}; !slices.Equal(held, want) {
			t.Errorf("1h: minutes with points %v, want %v: the failed read a gap", held, want)
		}
		if first, last := u.Buckets[0], u.Buckets[59]; first.At != "2026-01-02T02:10:00Z" || first.CPU != nil || first.MemoryUsed != nil || last.At != "2026-01-02T03:09:00Z" || last.MemoryUsed != nil {
			t.Errorf("1h: first %+v at %s, last %+v at %s, want gaps at 02:10 and 03:09", first, first.At, last, last.At)
		}
	}
}

func TestNoPointIsRecordedForAStoppedAppOrDatabaseOrAContainerThatIsNoLongerLive(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	old := s.deploy(app, "")
	s.runQueued()
	live := s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")
	stopped := s.runningDatabaseID("old")
	s.databaseAction(stopped, "stop")
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			appContainer("c-old", app, old),
			{ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: db}},
			{ID: "c-stopped", State: "exited", Labels: map[string]string{domain.DatabaseLabel: stopped}},
		}
		d.stats = map[string]nodeinfo.ContainerStats{
			"c-old":     {MemUsed: 1 << 20, MemLimit: 1 << 30},
			"c-db":      {MemUsed: 50 << 20, MemLimit: 256 << 20},
			"c-stopped": {MemUsed: 1 << 20, MemLimit: 256 << 20},
		}
	})
	_ = live
	s.usageMinute()

	if u := s.usage("/api/v1/apps/"+app+"/usage", "1h"); u.Buckets[59].MemoryUsed != nil {
		t.Errorf("the App's minute = %+v, want a gap: only its old Deployment's container ran", u.Buckets[59])
	}
	if u := s.usage("/api/v1/databases/"+stopped+"/usage", "1h"); u.Buckets[59].MemoryUsed != nil {
		t.Errorf("the stopped Database's minute = %+v, want a gap", u.Buckets[59])
	}
	if u := s.usage("/api/v1/databases/"+db+"/usage", "1h"); val(u.Buckets[59].MemoryUsed) != 50<<20 || val(u.Buckets[59].MemoryLimit) != 256<<20 {
		t.Errorf("the running Database's minute = %+v, want 50 MiB of 256 MiB", u.Buckets[59])
	}
}

func TestAnAppsHistoryGoesOnAcrossANewDeploymentAndARename(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	first := s.deploy(app, "")
	s.runQueued()
	read := nodeinfo.ContainerStats{MemUsed: 100 << 20, MemLimit: 1 << 30}
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-1", app, first)}
		d.stats = map[string]nodeinfo.ContainerStats{"c-1": read}
	})
	s.usageMinute()

	second := s.deploy(app, "")
	s.runQueued()
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-2", app, second)}
		d.stats = map[string]nodeinfo.ContainerStats{"c-2": read}
	})
	s.usageMinute()

	if got := s.editApp(app, "web", s.project(), "Web Two"); got.status != http.StatusOK {
		t.Fatalf("rename = %d %q, want 200", got.status, got.body)
	}
	s.usageMinute()

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	for _, b := range u.Buckets[57:] {
		if b.MemoryUsed == nil {
			t.Errorf("minute %s = a gap, want a point: the history goes on", b.At)
		}
	}
}

func TestTheDeploymentsThatWentLiveInTheRangeAreListedWithTheirRevision(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	early := s.deploy(app, "v1")
	s.runQueued()
	later := s.deploy(app, "v2")
	s.runQueued()
	s.deploy(app, "") // queued, never live
	// The Deployer goes by the wall clock: set when each went live.
	wentLive := func(id string, ago time.Duration) {
		dep, err := s.store.GetDeployment(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		at := s.clock.Now().Add(-ago)
		dep.FinishedAt = &at
		if err := s.store.SaveDeployment(t.Context(), dep); err != nil {
			t.Fatal(err)
		}
	}
	wentLive(early, 2*time.Hour)
	wentLive(later, 10*time.Minute)

	before := s.deploymentReads.historyReads.Load()
	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if len(u.Deployments) != 1 || u.Deployments[0].ID != later || u.Deployments[0].Revision != "commit-of-v2" || u.Deployments[0].LiveAt != "2026-01-02T02:54:05Z" {
		t.Errorf("1h deployments = %+v, want only %s, commit-of-v2, live at 02:54:05", u.Deployments, later)
	}
	u = s.usage("/api/v1/apps/"+app+"/usage", "24h")
	if len(u.Deployments) != 2 || u.Deployments[0].ID != later || u.Deployments[1].ID != early || u.Deployments[1].Revision != "commit-of-v1" {
		t.Errorf("24h deployments = %+v, want %s then %s", u.Deployments, later, early)
	}
	if !u.NoLimit {
		t.Errorf("no_limit = false, want true for an App with no memory Limit")
	}
	cutoff := s.clock.Now().Truncate(time.Minute).Add(-59 * time.Minute)
	wentLive(early, s.clock.Now().Sub(cutoff))
	u = s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if len(u.Deployments) != 2 || u.Deployments[0].ID != later || u.Deployments[1].ID != early {
		t.Errorf("Deployments including the exact first bucket boundary = %+v, want %s then %s", u.Deployments, later, early)
	}
	if reads := s.deploymentReads.historyReads.Load() - before; reads != 0 {
		t.Errorf("Usage read full Deployment history %d times", reads)
	}
}

func TestPointsOlderThan7DaysAreDeletedHourlyAndWithTheirAppOrDatabase(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	live := s.deploy(app, "")
	s.runQueued()
	db := s.runningDatabaseID("main")
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			appContainer("c-web", app, live),
			{ID: "c-db", State: "running", Labels: map[string]string{domain.DatabaseLabel: db}},
		}
		d.stats = map[string]nodeinfo.ContainerStats{"c-web": {MemUsed: 1}, "c-db": {MemUsed: 1}}
	})
	s.usageMinute()
	first := s.clock.Now().Truncate(time.Minute)
	points := func(subject string) int {
		t.Helper()
		// No range reaches past 7 days, so only the store shows a point
		// older than that is gone.
		got, err := s.store.ListUsagePoints(t.Context(), subject, time.Time{}, first.Add(30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}

	s.clock.advance(7*24*time.Hour - time.Minute)
	s.usageMinute() // 7 days after the first
	if n := points(app); n != 2 {
		t.Fatalf("points after exactly 7 days = %d, want 2: the first is kept until it is older", n)
	}
	s.clock.advance(time.Hour)
	s.usageMinute()
	if n := points(app); n != 2 {
		t.Errorf("points an hour later = %d, want 2: the first deleted, a new one recorded", n)
	}

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App = %d %q", got.status, got.body)
	}
	if got := s.do(http.MethodDelete, "/api/v1/databases/"+db, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the Database = %d %q", got.status, got.body)
	}
	if a, d := points(app), points(db); a != 0 || d != 0 {
		t.Errorf("points after deleting = App %d, Database %d, want none", a, d)
	}
}

func TestAnAppsTrafficIsSummedWithItsP95HighestPerGroupEvenWhileItIsDown(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	live := s.deploy(app, "")
	s.runQueued()
	s.clock.advance(55 * time.Second) // to 03:05:00, a whole 5 minutes
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live)}
		d.stats = map[string]nodeinfo.ContainerStats{"c-web": {MemUsed: 100 << 20, MemLimit: 1 << 30}}
	})
	s.router.served(app, service.Traffic{Requests: 10, Errors: 1, P95: 50 * time.Millisecond})
	s.usageMinute() // 03:06
	// Its container gone: the proxy answers 502 for it.
	s.docker.change(func(d *fakeDocker) { d.summary.Containers, d.stats = nil, nil })
	s.router.served(app, service.Traffic{Requests: 5, Errors: 5, P95: 250 * time.Millisecond})
	s.usageMinute() // 03:07
	s.usageMinute() // 03:08: nothing counted, a gap

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	up, down, none := u.Buckets[57], u.Buckets[58], u.Buckets[59]
	if up.At != "2026-01-02T03:06:00Z" || val(up.Requests) != 10 || val(up.Errors) != 1 || val(up.P95Ms) != 50 || val(up.MemoryUsed) != 100<<20 {
		t.Errorf("03:06 = %+v at %s, want 10 requests, 1 a 5xx, p95 50 ms and 100 MiB", up, up.At)
	}
	if val(down.Requests) != 5 || val(down.Errors) != 5 || val(down.P95Ms) != 250 || down.MemoryUsed != nil {
		t.Errorf("03:07 = %+v, want 5 requests, all 5xx, p95 250 ms, and no memory", down)
	}
	if none.Requests != nil || none.Errors != nil || none.P95Ms != nil {
		t.Errorf("03:08 = %+v, want a gap", none)
	}
	g := s.usage("/api/v1/apps/"+app+"/usage", "24h").Buckets[287]
	if g.At != "2026-01-02T03:05:00Z" || val(g.Requests) != 15 || val(g.Errors) != 6 || val(g.P95Ms) != 250 {
		t.Errorf("24h's last group = %+v at %s, want 15 requests, 6 5xx and p95 250 ms", g, g.At)
	}
}

// throughProxy sends GET / for host through the seam's proxy (withProxy)
// and returns the status it answered.
func (s *seam) throughProxy(host string) int {
	s.t.Helper()
	rec := httptest.NewRecorder()
	s.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
	return rec.Code
}

func TestRequestsThroughTheProxyAddUpAcrossDomainsAndRedeploysWithAnUnreachableAppCountedAs5xx(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("web")
	s.mustAddDomain(app, "www.web.example.test")
	if got := s.addRedirect(app, "web.test", "web.example.test"); got.status != http.StatusCreated {
		t.Fatalf("add a redirect = %d %q", got.status, got.body)
	}
	s.deploy(app, "")
	s.runQueued()

	for _, host := range []string{"web.example.test", "www.web.example.test", "web.test"} {
		s.throughProxy(host)
	}
	s.deploy(app, "") // its route replaced mid-minute
	s.runQueued()
	if got := s.throughProxy("web.example.test"); got != http.StatusOK {
		t.Fatalf("after the redeploy = %d, want 200", got)
	}
	s.usageMinute()
	backend.Close() // unreachable: the proxy answers 502
	if got := s.throughProxy("www.web.example.test"); got != http.StatusBadGateway {
		t.Fatalf("unreachable = %d, want 502", got)
	}
	s.usageMinute()

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	served, down := u.Buckets[58], u.Buckets[59]
	if val(served.Requests) != 3 || val(served.Errors) != 0 {
		t.Errorf("first minute = %v requests, %v 5xx, want 3 (both Domains, across the redeploy, not the redirect) and 0", val(served.Requests), val(served.Errors))
	}
	if val(down.Requests) != 1 || val(down.Errors) != 1 {
		t.Errorf("unreachable minute = %v requests, %v 5xx, want 1 and 1", val(down.Requests), val(down.Errors))
	}
}

func TestAStoppedAppGetsNoTrafficPointUnlessItWasRequested(t *testing.T) {
	s := newSeam(t, withProxy())
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(backend.Close)
	s.runtime.listenAt(backend.Listener.Addr().String())
	app := s.createApp("web")
	live := s.deploy(app, "")
	s.runQueued()
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{appContainer("c-web", app, live)}
		d.stats = map[string]nodeinfo.ContainerStats{"c-web": {MemUsed: 1}}
	})
	s.usageMinute() // running, routed, no request: 0
	s.appAction(app, "stop")
	s.docker.change(func(d *fakeDocker) { d.summary.Containers, d.stats = nil, nil })
	s.usageMinute() // stopped, no request: no point
	s.throughProxy("web.example.test")
	s.usageMinute() // stopped, requested: counted

	u := s.usage("/api/v1/apps/"+app+"/usage", "1h")
	if running, stopped, requested := u.Buckets[57], u.Buckets[58], u.Buckets[59]; val(running.Requests) != 0 || stopped.Requests != nil || val(requested.Requests) != 1 {
		t.Errorf("requests = %v running, %v stopped, %v stopped but requested; want 0, -1 (no point) and 1", val(running.Requests), val(stopped.Requests), val(requested.Requests))
	}
}

func TestADatabasesMinuteHoldsItsOpenConnectionsAndDataSizeAgainstItsSizesMaximum(t *testing.T) {
	s := newSeam(t)
	db := s.runningDatabaseFrom(databaseBody(s.project(), "main", "size", `"medium"`))
	s.clock.advance(55 * time.Second) // to 03:05:00, a whole 5 minutes
	running := func(state string) {
		s.docker.change(func(d *fakeDocker) {
			d.summary.Containers = []nodeinfo.Container{{ID: "c-db", State: state, Labels: map[string]string{domain.DatabaseLabel: db}}}
			d.stats = map[string]nodeinfo.ContainerStats{"c-db": {MemUsed: 50 << 20, MemLimit: 512 << 20}}
		})
	}
	running("running")
	s.runtime.execAnswers(0, "12 3000000\n") // connections, data bytes
	s.usageMinute()                          // 03:06
	s.runtime.execAnswers(0, "7\t5000000\n")
	s.usageMinute() // 03:07
	s.runtime.execAnswers(2, "psql: error: connection refused")
	s.usageMinute() // 03:08: the query failed, a gap
	s.runtime.execAnswers(0, "9 6000000\n")
	running("exited")
	s.usageMinute() // 03:09: stopped, a gap

	u := s.usage("/api/v1/databases/"+db+"/usage", "1h")
	if u.MaxConnections != 50 {
		t.Errorf("max_connections = %d, want 50, the Medium Size's", u.MaxConnections)
	}
	for i, want := range []struct{ connections, data float64 }{{12, 3000000}, {7, 5000000}, {-1, -1}, {-1, -1}} {
		b := u.Buckets[56+i]
		if val(b.Connections) != want.connections || val(b.DataBytes) != want.data {
			t.Errorf("%s: %v connections, %v bytes, want %v and %v (-1 a gap)", b.At, val(b.Connections), val(b.DataBytes), want.connections, want.data)
		}
	}
	if b := u.Buckets[58]; val(b.MemoryUsed) != 50<<20 {
		t.Errorf("03:08 memory = %v, want 50 MiB: only the query failed", val(b.MemoryUsed))
	}
	g := s.usage("/api/v1/databases/"+db+"/usage", "24h").Buckets[287]
	if g.At != "2026-01-02T03:05:00Z" || val(g.Connections) != 12 || val(g.DataBytes) != 5000000 {
		t.Errorf("24h's last group = %v connections, %v bytes at %s, want the highest, 12, and the last, 5000000, at 03:05", val(g.Connections), val(g.DataBytes), g.At)
	}
	if log := s.notifyLog.String(); !strings.Contains(log, "connection refused") {
		t.Errorf("log = %q, want the failed query logged", log)
	}
	if got := s.get("/api/v1/notifications", withToken(adminToken)); strings.Contains(got.body, db) {
		t.Errorf("notifications = %q, want none for a failed query", got.body)
	}
}

func TestUsageIsA404ForNoSuchAppOrDatabaseAndA400ForAnUnknownRange(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	for path, want := range map[string]int{
		"/api/v1/apps/nope/usage?range=1h":        http.StatusNotFound,
		"/api/v1/databases/nope/usage?range=1h":   http.StatusNotFound,
		"/api/v1/apps/" + app + "/usage?range=2w": http.StatusBadRequest,
		"/api/v1/apps/" + app + "/usage":          http.StatusBadRequest,
	} {
		if got := s.get(path, withToken(adminToken)); got.status != want {
			t.Errorf("GET %s = %d %q, want %d", path, got.status, got.body, want)
		}
	}
	if got := s.get("/api/v1/apps/" + app + "/usage?range=1h"); got.status != http.StatusUnauthorized {
		t.Errorf("GET usage with no credentials = %d, want 401", got.status)
	}
}
