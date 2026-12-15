package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// An added Node's Usage: once a minute, a point from the samples its Node
// agent read of that minute, while the Node agent is connected.

func (s *seam) addedNodeUsage(id, r string, opts ...option) nodeUsageBody {
	s.t.Helper()
	if len(opts) == 0 {
		opts = []option{withToken(adminToken)}
	}
	got := s.get("/api/v1/nodes/"+id+"/usage?range="+r, opts...)
	if got.status != http.StatusOK {
		s.t.Fatalf("GET /api/v1/nodes/%s/usage?range=%s = %d %q, want 200", id, r, got.status, got.body)
	}
	var u nodeUsageBody
	if err := json.Unmarshal([]byte(got.body), &u); err != nil {
		s.t.Fatalf("node usage body %q: %v", got.body, err)
	}
	return u
}

func TestAnAddedNodesUsageIsRecordedEachMinuteOnlyWhileItsNodeAgentIsConnected(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	s.clock.advance(55 * time.Second) // to 03:05:00: the Node's minute is the 60 s before Pantalan asks

	s.sampledMinuteOn(agent.host, nodeSample(25, 6, 1, 50), nodeSample(75, 4, 2, 40)) // 03:06
	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	s.sampledMinuteOn(agent.host, nodeSample(50, 6, 1, 50)) // 03:07: not connected, a gap
	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	s.sampledMinuteOn(agent.host, nodeSample(10, 7, 3, 20)) // 03:08

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		hour := s.addedNodeUsage(id, "1h", cred)
		b := hour.Buckets[57]
		if b.At != "2026-01-02T03:06:00Z" || val(b.CPU) != 0.5 || val(b.MemoryUsed) != 4*gib || val(b.MemoryTotal) != 8*gib || val(b.Load1) != 2 ||
			len(b.Disks) != 1 || b.Disks[0].Path != "/" || b.Disks[0].Used != 60*gib || b.Disks[0].Total != 100*gib {
			t.Errorf("with %s, 03:06 = %+v, want CPU 0.5, 4 of 8 GiB, load 2 and / 60 of 100 GiB", name, b)
		}
		if gap := hour.Buckets[58]; gap.CPU != nil || gap.MemoryUsed != nil || len(gap.Disks) != 0 {
			t.Errorf("with %s, 03:07, while the Node agent wasn't connected = %+v, want a gap", name, gap)
		}
		if b := hour.Buckets[59]; b.At != "2026-01-02T03:08:00Z" || val(b.CPU) != 0.1 || val(b.MemoryUsed) != 1*gib {
			t.Errorf("with %s, 03:08 = %+v, want CPU 0.1 and 1 GiB", name, b)
		}
	}
	if week := s.addedNodeUsage(id, "7d"); week.StepSeconds != 1800 || len(week.Buckets) != 336 || week.Buckets[335].CPU == nil {
		t.Errorf("7d: step %d, %d buckets, last %+v; want 336 of 1800 s, the last holding the minutes", week.StepSeconds, len(week.Buckets), week.Buckets[335])
	}
}

func TestAnAddedNodeIsReadWithItsHostnameRoleStatusAndDockerVersion(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	agent.docker.change(func(d *fakeDocker) {
		dockerOnItsOwnDisk(d)
		d.summary.Info.ServerVersion = "29.1.2"
	})
	s.nodeInList(id, readyNode(id, "build-1"))

	for name, cred := range map[string]option{
		"the Admin Token":     withToken(adminToken),
		"the Admin's session": withSession(s.signedIn()),
	} {
		assertJSON(t, "GET an added Node with "+name, s.get("/api/v1/nodes/"+id, cred), http.StatusOK, `{
			"id": "`+id+`", "role": "build", "name": "build-1", "hostname": "build-1",
			"status": {"level": "ok", "reasons": ["Healthy"]},
			"host": {
				"hostname": "build-1", "os": "", "uptime_seconds": 0, "load": [0, 0, 0],
				"cpu": {"ratio": 0.3, "history": []},
				"memory": {"total": 8589934592, "available": 6442450944, "used": 2147483648, "swap_total": 0, "swap_used": 0, "history": []},
				"disks": [{"path": "/var/lib/docker", "total": 214748364800, "free": 161061273600}, {"path": "/", "total": 107374182400, "free": 53687091200}]
			},
			"docker_version": "29.1.2"
		}`)
	}

	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	assertJSON(t, "GET an added Node that can't be reached", s.get("/api/v1/nodes/"+id, withToken(adminToken)), http.StatusOK, `{
		"id": "`+id+`", "role": "build", "name": "build-1", "hostname": "build-1",
		"status": {"level": "unreachable", "reasons": ["Its Node agent isn't connected"]}
	}`)
	if got := s.get("/api/v1/nodes/nope", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET /api/v1/nodes/nope = %d %q, want 404", got.status, got.body)
	}
	if got := s.get("/api/v1/nodes/" + id); got.status != http.StatusUnauthorized {
		t.Errorf("GET an added Node with no credentials = %d, want 401", got.status)
	}
}

func TestTheFirstNodeIsReadAsTheNodesListAndTheOverviewHaveIt(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)

	got := s.get("/api/v1/nodes/node", withToken(adminToken))
	list := field(t, wrapped(s.get("/api/v1/nodes", withToken(adminToken))), "list").([]any)
	overview := s.get("/api/v1/node", withToken(adminToken))
	if field(t, got, "docker_version") != "27.3.1" || field(t, overview, "docker.version") != "27.3.1" || asJSON(t, field(t, got, "status")) != asJSON(t, list[0].(map[string]any)["status"]) ||
		asJSON(t, field(t, got, "host")) != asJSON(t, list[0].(map[string]any)["host"]) {
		t.Errorf("GET /api/v1/nodes/node = %s, want the list's status and host and the Overview's Docker version", got.body)
	}
}

func TestTheFirstNodesUsageHoldsNoneOfAnAddedNodes(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	s.host.set(nodeinfo.Snapshot{}) // the first Node has no sample
	s.clock.advance(55 * time.Second)

	s.sampledMinuteOn(agent.host, nodeSample(25, 6, 1, 50))

	for _, u := range []nodeUsageBody{s.nodeUsage("1h"), s.addedNodeUsage("node", "1h")} {
		if b := u.Buckets[59]; b.CPU != nil || b.MemoryUsed != nil || len(b.Disks) != 0 {
			t.Errorf("the first Node's last minute = %+v, want a gap: only the added Node had samples", b)
		}
	}
	if b := s.addedNodeUsage(id, "1h").Buckets[59]; val(b.CPU) != 0.25 {
		t.Errorf("the added Node's last minute = %+v, want CPU 0.25", b)
	}
}

func TestTheUsageOfANodeThatDoesntExistIsA404(t *testing.T) {
	s := newSeam(t)
	if got := s.get("/api/v1/nodes/nope/usage?range=1h", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET /api/v1/nodes/nope/usage = %d %q, want 404", got.status, got.body)
	}
	id, _ := s.addBuildNode()
	if got := s.get("/api/v1/nodes/"+id+"/usage?range=2w", withToken(adminToken)); got.status != http.StatusBadRequest {
		t.Errorf("GET an added Node's usage with range 2w = %d %q, want 400", got.status, got.body)
	}
	if got := s.get("/api/v1/nodes/" + id + "/usage?range=1h"); got.status != http.StatusUnauthorized {
		t.Errorf("GET an added Node's usage with no credentials = %d, want 401", got.status)
	}
}
