package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
)

// The fixture is the machine's privileged SSH boundary, not the Node link.
// Detections and replicas are separate so a copied decision cannot turn into an origin.
type sharedProtectionNode struct {
	protectionNode
	mu         sync.Mutex
	detections []domain.SSHBan
}

func (n *sharedProtectionNode) SyncSSHBans(_ context.Context, desired domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.protectionNode.mu.Lock()
	defer n.protectionNode.mu.Unlock()
	if !n.on {
		return domain.SSHBanReport{State: domain.SSHProtectionOff, RemovalsVerified: true}, nil
	}
	reported := append([]domain.SSHBan(nil), n.detections...)
	kept := n.detections[:0]
	for _, d := range n.detections {
		if d.StartedAt.After(desired.Removed[d.IP]) {
			kept = append(kept, d)
		}
	}
	n.detections = kept
	return domain.SSHBanReport{State: domain.SSHProtectionOn, Detected: reported, Enforced: desired.Active, RemovalsVerified: true, Families: []int{4, 6}}, nil
}

func (n *sharedProtectionNode) detect(d domain.SSHBan) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.detections = append(n.detections, d)
}

func TestSharedSSHBanGroupsAuthenticatedOriginsAndLiftsFromNodeView(t *testing.T) {
	first := &sharedProtectionNode{protectionNode: protectionNode{on: true}}
	s := newSeam(t, func(c *seamConfig) { c.sshProtection = first })
	app, secret := s.addAppNode()
	remote := &sharedProtectionNode{protectionNode: protectionNode{on: true}}
	s.startNodeAgent(secret, "remote-ssh", func(a *nodelink.Agent) { a.SSHProtection = remote })
	const ip = "2001:db8::8"
	start := s.clock.Now()
	first.detect(domain.SSHBan{IP: ip, StartedAt: start, ExpiresAt: start.Add(10 * time.Minute)})
	s.clock.advance(time.Minute)
	later := s.clock.Now()
	remote.detect(domain.SSHBan{IP: ip, StartedAt: later, ExpiresAt: later.Add(10 * time.Minute)})
	fleet, path := "/api/v1/bans", "/api/v1/nodes/"+app+"/bans"
	for _, p := range []string{fleet, path} {
		waitForSSHBanList(t, s, p, func(list sshBanList) bool {
			if len(list.Shared) != 1 {
				return false
			}
			row := list.Shared[0]
			return row.IP == ip && row.Scope == "ssh" && row.ExpiresAt.Equal(later.Add(10*time.Minute)) &&
				len(row.Origins) == 2 && row.Origins["node"].ExpiresAt.Equal(start.Add(10*time.Minute)) && row.Origins[app].ExpiresAt.Equal(later.Add(10*time.Minute)) && row.Nodes[app] == domain.SSHBanConfirmed
		})
	}
	remove := path + "/ssh/" + ip
	if got := s.do(http.MethodDelete, remove, "", withToken(adminToken)); got.status != http.StatusUnauthorized {
		t.Fatalf("Admin Token removal = %d, want 401", got.status)
	}
	if got := s.do(http.MethodDelete, remove, "", withSession(s.signedIn())); got.status != http.StatusNoContent {
		t.Fatalf("session removal = %d %s, want 204", got.status, got.body)
	}
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool { return len(list.Shared) == 0 })
}

func TestSharedSSHBanSurvivesDisconnectRestartAndDiscardsOldReports(t *testing.T) {
	first := &sharedProtectionNode{protectionNode: protectionNode{on: true}}
	s := newSeam(t, func(c *seamConfig) { c.sshProtection = first })
	app, secret := s.addAppNode()
	remote := &sharedProtectionNode{protectionNode: protectionNode{on: true}}
	agent := s.startNodeAgent(secret, "remote-ssh", func(a *nodelink.Agent) { a.SSHProtection = remote })
	old, oldSecret := s.addAppNode()
	oldAgent := s.startNodeAgent(oldSecret, "old-agent", func(a *nodelink.Agent) {
		a.SSHProtection = &protectionNode{on: true, bans: []string{"192.0.2.9"}}
	})
	const ip = "192.0.2.33"
	const fleet = "/api/v1/bans"
	confirm := func(expiry time.Time) func(sshBanList) bool {
		return func(list sshBanList) bool {
			return len(list.Shared) == 1 && list.Shared[0].ExpiresAt.Equal(expiry) &&
				list.Shared[0].Nodes[app] == domain.SSHBanConfirmed && list.Shared[0].Nodes[old] == domain.SSHBanUpgrade
		}
	}
	start := s.clock.Now()
	first.detect(domain.SSHBan{IP: ip, StartedAt: start, ExpiresAt: start.Add(10 * time.Minute)})
	waitForSSHBanList(t, s, fleet, confirm(start.Add(10*time.Minute)))
	agent.cut()
	s.clock.advance(4 * time.Minute)
	beforeLift := s.clock.Now()
	remote.detect(domain.SSHBan{IP: ip, StartedAt: beforeLift, ExpiresAt: beforeLift.Add(10 * time.Minute)})
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool {
		return len(list.Shared) == 1 && list.Shared[0].Nodes[app] == domain.SSHBanOffline && len(list.Shared[0].Origins) == 1
	})
	s.clock.advance(time.Minute)
	session := withSession(s.signedIn())
	remove := fleet + "/ssh/" + ip
	if got := s.do(http.MethodDelete, remove, "", session, withHeader("Origin", "https://elsewhere.test")); got.status != http.StatusForbidden {
		t.Fatalf("cross-origin removal = %d, want 403", got.status)
	}
	if got := s.do(http.MethodDelete, remove, "", session); got.status != http.StatusNoContent {
		t.Fatalf("session removal = %d %s, want 204", got.status, got.body)
	}
	pendingRemoval := func(list sshBanList) bool {
		return len(list.Shared) == 1 && list.Shared[0].Removing && list.Shared[0].Nodes[app] == domain.SSHBanRemoving
	}
	waitForSSHBanList(t, s, fleet, pendingRemoval)
	s.restart()
	oldAgent.reconnect()
	waitForSSHBanList(t, s, fleet, pendingRemoval)
	agent.reconnect()
	// The fake boundary can apply the unban, but returning the delayed
	// pre-unban occurrence must not restore it at the controller either.
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool { return len(list.Shared) == 0 })
	s.clock.advance(time.Minute)
	fresh := s.clock.Now()
	remote.detect(domain.SSHBan{IP: ip, StartedAt: fresh, ExpiresAt: fresh.Add(10 * time.Minute)})
	waitForSSHBanList(t, s, fleet, confirm(fresh.Add(10*time.Minute)))
	agent.cut()
	s.clock.advance(8 * time.Minute)
	agent.reconnect()
	waitForSSHBanList(t, s, fleet, confirm(fresh.Add(10*time.Minute)))
	settings := "/api/v1/nodes/" + app + "/ssh/protection/"
	s.do(http.MethodPost, settings+"disable", "", session)
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool {
		return len(list.Shared) == 1 && list.Shared[0].Nodes[app] == domain.SSHBanOff && list.Shared[0].Nodes["node"] == domain.SSHBanConfirmed
	})
	s.do(http.MethodPost, settings+"enable", "", session)
	waitForSSHBanList(t, s, fleet, confirm(fresh.Add(10*time.Minute)))
	agent.cut()
	s.clock.advance(2 * time.Minute)
	agent.reconnect()
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool { return len(list.Shared) == 0 })
}

type sshBanList struct {
	Shared []domain.SharedSSHBan
}

func waitForSSHBanList(t *testing.T, s *seam, path string, want func(sshBanList) bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r := s.get(path, withToken(adminToken))
		var list sshBanList
		if r.status == http.StatusOK && json.Unmarshal([]byte(r.body), &list) == nil && want(list) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("unexpected ban list from %s: %d %s", path, r.status, r.body)
		}
	}
}
