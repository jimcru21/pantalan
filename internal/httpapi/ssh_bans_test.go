package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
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
				len(row.Origins) == 2 && row.Origins["node"].ExpiresAt.Equal(start.Add(10*time.Minute)) && row.Origins[app].ExpiresAt.Equal(later.Add(10*time.Minute)) && row.Nodes[app] == domain.BanConfirmed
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
				list.Shared[0].Nodes[app] == domain.BanConfirmed && list.Shared[0].Nodes[old] == domain.BanUpgrade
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
		return len(list.Shared) == 1 && list.Shared[0].Nodes[app] == domain.BanOffline && len(list.Shared[0].Origins) == 1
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
		return len(list.Shared) == 1 && list.Shared[0].Removing && list.Shared[0].Nodes[app] == domain.BanRemoving
	}
	waitForSSHBanList(t, s, fleet, pendingRemoval)
	s.restart()
	oldAgent.reconnect()
	waitForSSHBanList(t, s, fleet, pendingRemoval)
	agent.reconnect()
	// The fake boundary can apply the unban, but returning the delayed
	// pre-unban occurrence must not restore it at the controller either.
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool { return len(list.Shared) == 0 })
	agent.cut()
	s.nodeInList(app, `{"status":{"level":"unreachable","reasons":["Its Node agent isn't connected"]}}`)
	noPendingRemoval := func() {
		t.Helper()
		r := s.get("/api/v1/nodes/"+app+"/bans", withToken(adminToken))
		var list sshBanList
		if r.status != http.StatusOK || json.Unmarshal([]byte(r.body), &list) != nil || len(list.Shared) != 0 {
			t.Fatalf("verified removal became pending again: %d %s", r.status, r.body)
		}
	}
	noPendingRemoval()
	s.restart()
	noPendingRemoval()
	agent.reconnect()
	oldAgent.reconnect()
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
		return len(list.Shared) == 1 && list.Shared[0].Nodes[app] == domain.BanOff && list.Shared[0].Nodes["node"] == domain.BanConfirmed
	})
	s.do(http.MethodPost, settings+"enable", "", session)
	waitForSSHBanList(t, s, fleet, confirm(fresh.Add(10*time.Minute)))
	agent.cut()
	s.clock.advance(2 * time.Minute)
	agent.reconnect()
	waitForSSHBanList(t, s, fleet, func(list sshBanList) bool { return len(list.Shared) == 0 })
}

func TestSSHBanListShowsCapturedTicketUntilItsOriginReconciles(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addAppNode()
	report := make(chan struct{})
	const ip = "192.0.2.52"
	start := s.clock.Now()
	node := &delayedSSHBanNode{
		sharedProtectionNode: sharedProtectionNode{protectionNode: protectionNode{on: true, bans: []string{ip}}},
		report:               report, captured: map[string]time.Time{ip: start},
	}
	node.detect(domain.SSHBan{IP: ip, StartedAt: start, ExpiresAt: start.Add(domain.SSHBanDuration)})
	s.startNodeAgent(secret, "pending-ssh", func(a *nodelink.Agent) { a.SSHProtection = node })
	s.nodeInList(id, `{"status":{"level":"ok","reasons":["Healthy"]}}`)
	path := "/api/v1/nodes/" + id + "/bans"
	assertJSON(t, "captured SSH ban is pending", s.get(path, withToken(adminToken)), http.StatusOK,
		`{"nodes":[{"node_id":"`+id+`","node_name":"pending-ssh","state":"on","bans":[],"pending_ssh_bans":["`+ip+`"]}],"shared":[],"apps":[]}`)
	close(report)
	waitForSSHBanList(t, s, path, func(list sshBanList) bool {
		return len(list.Shared) == 1 && list.Shared[0].Origins[id].StartedAt.Equal(start) &&
			len(list.Nodes) == 1 && len(list.Nodes[0].PendingSSH) == 0
	})
}

type delayedSSHBanNode struct {
	sharedProtectionNode
	report   <-chan struct{}
	captured map[string]time.Time
}

func (n *delayedSSHBanNode) SSHProtection(ctx context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	s := n.protectionNode.SSHProtection(ctx, action, ip)
	s.BanSync, s.LegacyBans, s.CapturedBans = true, []string{}, n.captured
	return s
}

func (n *delayedSSHBanNode) SyncSSHBans(ctx context.Context, desired domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	select {
	case <-ctx.Done():
		return domain.SSHBanReport{}, ctx.Err()
	case <-n.report:
		return n.sharedProtectionNode.SyncSSHBans(ctx, desired)
	}
}

type sshBanList struct {
	Shared []domain.SharedSSHBan
	Nodes  []struct {
		PendingSSH []string `json:"pending_ssh_bans"`
	}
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
