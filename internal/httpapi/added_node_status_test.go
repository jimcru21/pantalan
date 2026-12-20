package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// An added Node's status: the first Node's rule on what its Node agent
// reads, with "can't be reached" while the Node agent isn't connected.
// A tick of the status check also starts the check after it, so a check
// can see a link that is dropping: its reason says the Node agent
// doesn't answer rather than isn't connected.

func TestAnAddedNodeShowsItsStatusAndCurrentCPUMemoryAndDiskByTheFirstNodesRule(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	agent.docker.change(dockerOnItsOwnDisk) // its host has one healthy sample

	s.nodeInList(id, `{
		"id": "`+id+`", "role": "build", "hostname": "build-1",
		"status": {"level": "ok", "reasons": ["Healthy"]},
		"host": {
			"hostname": "build-1", "os": "", "uptime_seconds": 0, "load": [0, 0, 0],
			"cpu": {"ratio": 0.3, "history": []},
			"memory": {"total": 8589934592, "available": 6442450944, "used": 2147483648, "swap_total": 0, "swap_used": 0, "history": []},
			"disks": [{"path": "/var/lib/docker", "total": 214748364800, "free": 161061273600}, {"path": "/", "total": 107374182400, "free": 53687091200}]
		}
	}`)

	full := sample(30, true, 6)
	full.Disk.Free = 5 * gib
	agent.host.set(nodeinfo.Snapshot{History: []nodeinfo.Sample{full}})
	s.nodeInList(id, `{"id": "`+id+`", "status": {
		"level": "warn",
		"reasons": ["Disk / has under 10% free"],
		"reason_details": [{"kind": "disk", "level": "warn", "message": "Disk / has under 10% free", "resource": "/"}]
	}}`)
}

// fillDisk leaves the added Node's / with 5 GiB free of 100, a warning;
// clearDisk 50 again.
func (fa *fakeNodeAgent) fillDisk(free uint64) {
	smp := sample(30, true, 6)
	smp.Disk.Free = free * gib
	fa.host.set(nodeinfo.Snapshot{History: []nodeinfo.Sample{smp}})
}

func TestAnAddedNodeGettingWorseNotifiesNamingItAndGettingBetterDoesNot(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)
	s.wantNoNotification("while the added Node is healthy")

	agent.fillDisk(5)
	tick(s.nodeTicks)
	n := s.onlyNotification("after its disk filled")
	if n.Kind != "node_status_worse" || n.Subject.ID != id || n.Subject.Name != "build-1" || n.Message != "build-1 has a warning: Disk / has under 10% free" {
		t.Errorf("Notification = %+v, want a node_status_worse of build-1, with its warning", n)
	}

	agent.fillDisk(50)
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)
	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	ns := s.listNotifications()
	if len(ns) != 2 || ns[0].Subject.ID != id || !strings.HasPrefix(ns[0].Message, "build-1 can't be reached: Its Node agent") {
		t.Fatalf("Notifications after it got better, then went unreachable = %+v, want a second, that it can't be reached", ns)
	}

	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications after it came back = %+v, want still 2", ns)
	}
}

func TestAReadyAddedNodeDoesntNotifyThatItCantBeReachedWhilePantalanRestarts(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))

	s.restart() // checks every Node at once, before its Node agent is back
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)
	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)

	s.wantNoNotification("after Pantalan restarted and the Node agent connected again")
}

func TestAnAddedNodeAtAWarningNotifiesOnceNotEveryHour(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)

	agent.fillDisk(5)
	for range 125 {
		tick(s.nodeTicks)
		s.clock.advance(time.Minute)
	}

	if ns := s.listNotifications(); len(ns) != 1 {
		t.Errorf("Notifications in two hours at a warning = %+v, want 1", ns)
	}
}

func TestTheSameFailureOfAnAddedNodeNotifiesAtMostOnceAnHourWhileAnotherFailureStillDoes(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)

	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)
	s.clock.advance(30 * time.Minute)
	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	if ns := s.listNotifications(); len(ns) != 1 {
		t.Fatalf("Notifications after it went unreachable twice in half an hour = %+v, want 1", ns)
	}

	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)
	agent.fillDisk(5)
	tick(s.nodeTicks)
	if ns := s.listNotifications(); len(ns) != 2 || ns[0].Message != "build-1 has a warning: Disk / has under 10% free" {
		t.Fatalf("Notifications after its disk filled = %+v, want a second: another failure", ns)
	}
}

func TestAnAddedNodeSwitchedOffNotifiesOnceAnHourUntilItIsBack(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))

	tick(s.nodeTicks)
	s.pastReconnectGrace()
	for range 59 {
		s.clock.advance(time.Minute)
		tick(s.nodeTicks)
	}
	if ns := s.listNotifications(); len(ns) != 1 {
		t.Fatalf("Notifications in its first hour unreachable = %+v, want 1", ns)
	}
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)
	if ns := s.listNotifications(); len(ns) != 2 || ns[0].Message != "build-1 can't be reached: Its Node agent isn't connected" {
		t.Fatalf("Notifications an hour on = %+v, want a second, that it can't be reached", ns)
	}

	agent.reconnect()
	s.nodeInList(id, readyNode(id, "build-1"))
	agent.fillDisk(50)
	for range 61 {
		s.clock.advance(time.Minute)
		tick(s.nodeTicks)
	}
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications in the hour after it came back = %+v, want still 2", ns)
	}
}

func TestANotificationAboutAnAddedNodeGoesToTheNotificationWebhook(t *testing.T) {
	s := newSeam(t)
	hook := s.webhookAt("chat.example.test")
	s.setWebhook("https://chat.example.test/hooks/pantalan")
	id, secret := s.addBuildNode()
	agent := s.startNodeAgent(secret, "build-1")
	s.nodeInList(id, readyNode(id, "build-1"))
	tick(s.nodeTicks)

	agent.cut()
	s.nodeInList(id, unreachableNode(id, "build-1"))
	tick(s.nodeTicks)
	s.pastReconnectGrace()

	call := hook.nextCall(t)
	body, _ := call.body.(map[string]any)
	subject, _ := body["subject"].(map[string]any)
	if !strings.HasPrefix(fmt.Sprint(body["message"]), "build-1 can't be reached: Its Node agent") || subject["id"] != id || subject["name"] != "build-1" {
		t.Errorf("the webhook got %v, want the added Node's Notification", call.body)
	}
}

// pastReconnectGrace moves the clock past the time an added Node's Node
// agent has to connect again before its Node counts as can't be reached,
// and checks every Node's status.
func (s *seam) pastReconnectGrace() {
	s.clock.advance(2 * time.Minute)
	tick(s.nodeTicks)
}
