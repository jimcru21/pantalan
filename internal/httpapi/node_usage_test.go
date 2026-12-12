package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// The Node's Usage: once a minute, a point from the host sampler's
// samples of that minute, charted per range as an App's is.

// nodeUsageBody is the JSON of GET /api/v1/node/usage.
type nodeUsageBody struct {
	Range       string `json:"range"`
	StepSeconds int    `json:"step_seconds"`
	Buckets     []struct {
		At          string   `json:"at"`
		CPU         *float64 `json:"cpu"`
		MemoryUsed  *float64 `json:"memory_used"`
		MemoryTotal *float64 `json:"memory_total"`
		Load1       *float64 `json:"load1"`
		Disks       []struct {
			Path  string  `json:"path"`
			Used  float64 `json:"used"`
			Total float64 `json:"total"`
		} `json:"disks"`
	} `json:"buckets"`
}

func (s *seam) nodeUsage(r string) nodeUsageBody {
	s.t.Helper()
	got := s.get("/api/v1/node/usage?range="+r, withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET /api/v1/node/usage?range=%s = %d %q, want 200", r, got.status, got.body)
	}
	var u nodeUsageBody
	if err := json.Unmarshal([]byte(got.body), &u); err != nil {
		s.t.Fatalf("node usage body %q: %v", got.body, err)
	}
	return u
}

// nodeSample is a sample of the host: CPU busy cpu %, 8 GiB of memory
// with availGiB available, the 1-minute load, and / on filesystem 1
// with 100 GiB, freeGiB of it free.
func nodeSample(cpu float64, availGiB, load float64, freeGiB uint64) nodeinfo.Sample {
	smp := sample(cpu, true, 0)
	smp.Memory.Available = uint64(availGiB * gib)
	smp.Load[0] = load
	smp.Disk.Free = freeGiB * gib
	return smp
}

// sampledMinute sets the host's samples to those of the coming minute,
// 5 s apart, after an older one that isn't of it, then records the
// minute.
func (s *seam) sampledMinute(samples ...nodeinfo.Sample) {
	s.t.Helper()
	s.sampledMinuteOn(s.host, samples...)
}

// sampledMinuteOn is sampledMinute on host, the first Node's or an added
// Node's.
func (s *seam) sampledMinuteOn(host *fakeHost, samples ...nodeinfo.Sample) {
	s.t.Helper()
	start := s.clock.Now().Truncate(time.Minute)
	old := nodeSample(100, 0, 9, 0) // the minute before's: counts for nothing
	old.At = start.Add(-5 * time.Second)
	history := []nodeinfo.Sample{old}
	for i, smp := range samples {
		smp.At = start.Add(time.Duration(i) * 5 * time.Second)
		history = append(history, smp)
	}
	host.set(nodeinfo.Snapshot{History: history})
	s.usageMinute()
}

// dockerOnItsOwnDisk is a Docker whose data is on a filesystem of its
// own, 200 GiB with 150 free.
func dockerOnItsOwnDisk(d *fakeDocker) {
	d.summary.Info.DockerRootDir = "/var/lib/docker"
	d.summary.RootDisk = nodeinfo.Disk{Path: "/var/lib/docker", Total: 200 * gib, Free: 150 * gib, FSID: fsid(2)}
}

func TestTheNodesMinutePointHoldsItsSamplesAverageCPUHighestMemoryLastLoadAndEachPanelDisk(t *testing.T) {
	s := newSeam(t)
	s.docker.change(dockerOnItsOwnDisk)
	var samples []nodeinfo.Sample
	for i := range 12 {
		// CPU 25 % and 75 % in turn; memory lowest available 2 GiB in
		// the 4th; the load ends at 1.5; / ends 40 GiB free.
		cpu, avail := 25.0, 4.0
		if i%2 == 1 {
			cpu = 75
		}
		if i == 3 {
			avail = 2
		}
		samples = append(samples, nodeSample(cpu, avail, 0.5+float64(i)/11, 50-uint64(i)))
	}
	s.sampledMinute(samples...)

	b := s.nodeUsage("1h").Buckets[59]
	if val(b.CPU) != 0.5 || val(b.MemoryUsed) != 6*gib || val(b.MemoryTotal) != 8*gib || val(b.Load1) != 1.5 {
		t.Errorf("the minute = %+v, want CPU 0.5 (of all CPUs), 6 of 8 GiB and load 1.5", b)
	}
	if len(b.Disks) != 2 || b.Disks[0].Path != "/" || b.Disks[0].Used != 61*gib || b.Disks[0].Total != 100*gib ||
		b.Disks[1].Path != "/var/lib/docker" || b.Disks[1].Used != 50*gib || b.Disks[1].Total != 200*gib {
		t.Errorf("the minute's disks = %+v, want / 61 of 100 GiB and /var/lib/docker 50 of 200 GiB", b.Disks)
	}
}

func TestTheNodesUsageIsGroupedPerRangeWithGapsAndKept7Days(t *testing.T) {
	s := newSeam(t)
	s.docker.change(dockerOnItsOwnDisk)
	s.clock.advance(55 * time.Second)         // to 03:05:00, a whole 5 minutes
	s.sampledMinute(nodeSample(25, 6, 1, 50)) // 03:06
	s.sampledMinute(nodeSample(75, 2, 2, 30)) // 03:07
	s.sampledMinute()                         // 03:08: no sample, a gap

	day := s.nodeUsage("24h")
	if day.Range != "24h" || day.StepSeconds != 300 || len(day.Buckets) != 288 {
		t.Fatalf("24h: range %q, step %d, %d buckets, want 288 of 300 s", day.Range, day.StepSeconds, len(day.Buckets))
	}
	g := day.Buckets[287]
	if g.At != "2026-01-02T03:05:00Z" || val(g.CPU) != 0.5 || val(g.MemoryUsed) != 6*gib || val(g.Load1) != 1.5 ||
		len(g.Disks) != 2 || g.Disks[0].Path != "/" || g.Disks[0].Used != 70*gib {
		t.Errorf("24h's last group = %+v, want CPU and load averaged (0.5, 1.5), memory and disk the highest (6 GiB, 70 GiB)", g)
	}
	hour := s.nodeUsage("1h")
	if gap := hour.Buckets[59]; gap.At != "2026-01-02T03:08:00Z" || gap.CPU != nil || gap.MemoryUsed != nil || gap.Load1 != nil || len(gap.Disks) != 0 {
		t.Errorf("1h's 03:08 = %+v, want a gap", gap)
	}
	if b := hour.Buckets[57]; b.At != "2026-01-02T03:06:00Z" || val(b.CPU) != 0.25 || val(b.MemoryUsed) != 2*gib {
		t.Errorf("1h's 03:06 = %+v, want CPU 0.25 and 2 GiB", b)
	}

	first := s.clock.Now().Truncate(time.Minute)
	points := func() int {
		t.Helper()
		got, err := s.store.ListUsagePoints(t.Context(), "node", time.Time{}, first.Add(30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := points(); n != 6 {
		t.Fatalf("points = %d, want 6: the Node's and its 2 disks', for 2 minutes", n)
	}
	s.clock.advance(7*24*time.Hour + time.Hour)
	s.sampledMinute(nodeSample(25, 6, 1, 50))
	if n := points(); n != 3 {
		t.Errorf("points 7 days and an hour on = %d, want 3: the old ones deleted, a new minute recorded", n)
	}
}

func TestTheNodesUsageIsA400ForAnUnknownRange(t *testing.T) {
	s := newSeam(t)
	if got := s.get("/api/v1/node/usage?range=2w", withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("GET node usage range 2w = %d %q, want 400", got.status, got.body)
	}
	if got := s.get("/api/v1/node/usage?range=1h"); got.status != http.StatusUnauthorized {
		t.Errorf("GET node usage with no credentials = %d, want 401", got.status)
	}
}
