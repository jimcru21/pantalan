package httpapi_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// For each Domain in a zone the Cloudflare Connection sees, Pantalan
// keeps an A record pointing at the Public IP of its App Node, marked as
// managed by Pantalan and not proxied, from when the Domain is added
// until it is removed. It never touches a record it hasn't marked.

const publicIP = "203.0.113.7"

// withCloudflare is a seam whose first Node's Public IP is publicIP,
// with a Cloudflare Connection seeing aliceZones.
func withCloudflare(t *testing.T, opts ...seamOption) *seam {
	t.Helper()
	s := newSeam(t, opts...)
	s.publicIP.set(publicIP)
	s.cloudflareToken("cf-token")
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		t.Fatalf("save the Cloudflare Connection: %d %s", got.status, got.body)
	}
	return s
}

// marked is the A record Pantalan keeps for hostname in zone.
func marked(zone, id, hostname string) fakeRecord {
	return fakeRecord{Zone: zone, ID: id, Type: "A", Name: hostname, Content: publicIP, Managed: true}
}

// dnsRecordOf is the DNS record status of the App's Domain hostname, as
// the App's answer got shows it.
func dnsRecordOf(t *testing.T, got response, hostname string) string {
	t.Helper()
	status, _ := dnsRecordErrorOf(t, got, hostname)
	return status
}

// dnsRecordErrorOf is dnsRecordOf with the error a failed one shows.
func dnsRecordErrorOf(t *testing.T, got response, hostname string) (status, reason string) {
	t.Helper()
	type app struct {
		Domains []struct {
			Hostname  string `json:"hostname"`
			DNSRecord struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			} `json:"dns_record"`
		} `json:"domains"`
	}
	for _, d := range decode[app](t, got).Domains {
		if d.Hostname == hostname {
			return d.DNSRecord.Status, d.DNSRecord.Error
		}
	}
	t.Fatalf("no Domain %s in %s", hostname, got.body)
	return "", ""
}

// wantRecords fails unless Cloudflare's zones hold want, oldest first.
func (s *seam) wantRecords(want ...fakeRecord) {
	s.t.Helper()
	if got := s.cloudflare.recordsNow(); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		s.t.Errorf("records = %+v, want %+v", got, want)
	}
}

func TestAddingADomainInAZoneTheConnectionSeesCreatesItsMarkedARecordAtThePublicIP(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")

	got := s.addDomain(app, "shop.example.com")

	if got.status != http.StatusCreated {
		t.Fatalf("add: %d %s", got.status, got.body)
	}
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
		t.Errorf("dns record = %q, want managed", st)
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
}

func TestADomainsZoneIsTheVisibleZoneWithTheLongestSuffix(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set(publicIP)
	s.cloudflare.token("cf-token", domain.CloudflareConnection{Zones: []domain.CloudflareZone{{ID: "z1", Name: "example.com"}, {ID: "z3", Name: "eu.example.com"}}})
	s.saveCloudflareToken("cf-token")
	app := s.createPrivateApp("shop")

	s.mustAddDomain(app, "shop.eu.example.com")
	s.mustAddDomain(app, "eu.example.com")
	s.mustAddDomain(app, "neu.example.com")

	s.wantRecords(marked("z3", "rec1", "shop.eu.example.com"), marked("z3", "rec2", "eu.example.com"), marked("z1", "rec3", "neu.example.com"))
}

func TestAnARecordAlreadyAtThePublicIPIsAdoptedByMarkingIt(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "mine", Type: "A", Name: "shop.example.com", Content: publicIP})
	app := s.createPrivateApp("shop")

	got := s.addDomain(app, "shop.example.com")

	if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
		t.Errorf("dns record = %q, want managed", st)
	}
	s.wantRecords(marked("z1", "mine", "shop.example.com"))
}

func TestADomainInAZoneTheConnectionDoesntSeeIsManualAndTouchesNoRecord(t *testing.T) {
	for name, s := range map[string]*seam{"no Connection": newSeam(t), "another zone": withCloudflare(t)} {
		s.publicIP.set(publicIP)
		app := s.createPrivateApp("shop")

		got := s.addDomain(app, "shop.example.net")

		if got.status != http.StatusCreated {
			t.Fatalf("%s: add: %d %s", name, got.status, got.body)
		}
		if st := dnsRecordOf(t, got, "shop.example.net"); st != "manual" {
			t.Errorf("%s: dns record = %q, want manual", name, st)
		}
		s.wantRecords()
	}
}

func TestADomainIsAddedWhileCloudflareFailsAndShowsFailedWithTheReason(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")

	got := s.addDomain(app, "shop.example.com")

	if got.status != http.StatusCreated {
		t.Fatalf("add: %d %s", got.status, got.body)
	}
	if st, reason := dnsRecordErrorOf(t, got, "shop.example.com"); st != "failed" || !strings.Contains(reason, "503 Service Unavailable") {
		t.Errorf("dns record = %q %q, want failed with Cloudflare's error", st, reason)
	}
}

func TestRemovingADomainDeletesItsMarkedRecordAndNoOther(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "www", Type: "A", Name: "www.example.com", Content: publicIP})
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "manual", Type: "A", Name: "blog.example.com", Content: "198.51.100.1"})
	if got := s.addDomainAnswering(app, "blog.example.com", "false"); got.status != http.StatusCreated {
		t.Fatalf("add blog.example.com, keeping its record: %d %s", got.status, got.body)
	}

	for _, h := range []string{"shop.example.com", "blog.example.com"} {
		if got := s.removeDomain(app, h); got.status != http.StatusOK {
			t.Fatalf("remove %s: %d %s", h, got.status, got.body)
		}
	}

	s.wantRecords(
		fakeRecord{Zone: "z1", ID: "www", Type: "A", Name: "www.example.com", Content: publicIP},
		fakeRecord{Zone: "z1", ID: "manual", Type: "A", Name: "blog.example.com", Content: "198.51.100.1"})
}

func TestDeletingAnAppDeletesItsDomainsMarkedRecords(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", got.status, got.body)
	}

	s.wantRecords()
}

func TestARedirectingOrTurnedOffDomainKeepsItsRecord(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	if got := s.addRedirect(app, "www.example.com", "shop.example.com"); got.status != http.StatusCreated {
		t.Fatalf("add redirect: %d %s", got.status, got.body)
	}

	got := s.setEnabled(app, "www.example.com", false)

	for _, h := range []string{"shop.example.com", "www.example.com"} {
		if st := dnsRecordOf(t, got, h); st != "managed" {
			t.Errorf("%s: dns record = %q, want managed", h, st)
		}
	}
	s.wantRecords(marked("z1", "rec1", "shop.example.com"), marked("z1", "rec2", "www.example.com"))
}

func TestWhoKeepsADomainsDNSRecordSurvivesARestart(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.mustAddDomain(app, "shop.example.net")

	s.restart()

	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	for h, want := range map[string]string{"shop.example.com": "managed", "shop.example.net": "manual"} {
		if st := dnsRecordOf(t, got, h); st != want {
			t.Errorf("%s after a restart: dns record = %q, want %s", h, st, want)
		}
	}
}

func TestAConflictSurvivesARestartWithItsReplaceAction(t *testing.T) {
	s := withCloudflare(t)
	app := conflictLater(s)

	s.restart()

	if c := dnsConflictOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); c != "a CNAME record pointing at shops.example.net" {
		t.Errorf("conflict after a restart = %q, want the CNAME record", c)
	}
	got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/domains/shop.example.com/dns-record/replace", "", withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.com"); got.status != http.StatusOK || st != "managed" {
		t.Errorf("replace after a restart = %d, dns record %q, want 200 and managed", got.status, st)
	}
}

func TestAFailedDNSRecordStaysFailedAfterARestartAndIsRetried(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	s.restart()

	if st := dnsRecordOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); st != "failed" {
		t.Errorf("dns record after a restart = %q, want failed", st)
	}
	s.cloudflare.fail("")
	s.clock.waitForTimer(t)
	s.clock.advance(5 * time.Minute)
	s.waitForRecords(marked("z1", "rec1", "shop.example.com"))
}

// The retry a stopped Pantalan had scheduled doesn't run: only the one
// started since retries, so the record is created once.
func TestADNSRetryScheduledBeforeARestartDoesntRunAfterIt(t *testing.T) {
	s := withCloudflare(t)
	s.cloudflare.fail("503 Service Unavailable")
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")

	s.restart()

	s.cloudflare.fail("")
	release := s.cloudflare.stick("Records") // holds the retry, so a second one is counted too
	s.clock.advance(5 * time.Minute)
	s.cloudflare.waitAsked(t)
	// A second retry's moment to ask: 10ms is too short under -race.
	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline) && s.cloudflare.timesAsked() == 1; time.Sleep(time.Millisecond) {
	}
	if n := s.cloudflare.timesAsked(); n != 1 {
		t.Errorf("retries reading the records = %d, want 1", n)
	}
	release()
	s.waitForRecords(marked("z1", "rec1", "shop.example.com"))
}

func TestARecordLeftAtAnOldPublicIPIsSyncedAtStartup(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.publicIP.set(nodeBIP) // the Node's Public IP changed while Pantalan was stopped

	s.restart()

	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Managed: true})
}

func TestAnAddedAppNodesRecordsAreSyncedOnceItsNodeAgentReconnects(t *testing.T) {
	for _, blockedOn := range []string{"Public IP", "Cloudflare"} {
		t.Run(blockedOn, func(t *testing.T) {
			s := withCloudflare(t)
			node, _, agent := s.readyAppNode("node-b")
			agent.publicIP.set(nodeBIP)
			s.onNode(node)
			app := s.createPrivateApp("shop")
			s.mustAddDomain(app, "shop.example.com")

			s.restart() // node-b's Node agent waits to reconnect

			// Stop with reconnect-triggered DNS reconciliation in flight.
			if blockedOn == "Public IP" {
				asked, release := make(chan struct{}, 1), make(chan struct{})
				agent.publicIP.mu.Lock()
				agent.publicIP.beforeRead = func() {
					select {
					case asked <- struct{}{}:
					default:
					}
					<-release
				}
				agent.publicIP.mu.Unlock()
				defer close(release)
				agent.reconnect()
				select {
				case <-asked:
				case <-time.After(5 * time.Second):
					t.Fatal("the Node agent did not read its Public IP")
				}
				s.stop()
				agent.publicIP.mu.Lock()
				agent.publicIP.beforeRead = nil
				agent.publicIP.mu.Unlock()
			} else {
				release := s.cloudflare.stick("Records")
				t.Cleanup(release)
				agent.reconnect()
				s.cloudflare.waitAsked(t)
				s.stop()
				release()
			}
			s.startAfterRestart()

			if st := dnsRecordOf(t, s.get("/api/v1/apps/"+app, withToken(adminToken)), "shop.example.com"); st != "managed" {
				t.Errorf("dns record while node-b can't be reached = %q, want managed", st)
			}
			s.wantNoNotification("while node-b can't be reached")
			agent.publicIP.set("198.51.100.21")
			agent.reconnect()
			s.waitForRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: "198.51.100.21", Managed: true})
		})
	}
}

func TestARecordIsMadeAtThePublicIPTheAdminSetWhileItsAppNodeCantBeReached(t *testing.T) {
	s := withCloudflare(t)
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set("198.51.100.21")
	s.onNode(node)
	app := s.createPrivateApp("shop")
	if got := s.setPublicIP(node, nodeBIP); got.status != http.StatusOK {
		t.Fatalf("set node-b's Public IP = %d %s", got.status, got.body)
	}
	agent.cut()

	s.mustAddDomain(app, "shop.example.com")

	s.waitForRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Managed: true})
}

func TestTheDashboardDomainAndRenamingANodeTouchNoRecord(t *testing.T) {
	s := withCloudflare(t)

	if got := s.setDashboardDomain("pantalan.example.com"); got.status != http.StatusOK {
		t.Fatalf("set the Dashboard Domain: %d %s", got.status, got.body)
	}
	if got := s.renameNode("node", "web"); got.status != http.StatusOK {
		t.Fatalf("rename: %d %s", got.status, got.body)
	}

	s.wantRecords()
}

// moveToNodeB queues a Deployment targeting a legacy assignment on node-b.
func (s *seam) moveToNodeB(app string) {
	s.t.Helper()
	node, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)
	s.backendOn(node)
	s.queueLegacyNodeMove(app, node)
}

const nodeBIP = "198.51.100.20"

func TestMovingALiveAppToAnotherAppNodeSwitchesItsMarkedRecordsOnceItIsLiveThere(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	manual := fakeRecord{Zone: "z1", ID: "manual", Type: "A", Name: "blog.example.com", Content: publicIP}
	s.cloudflare.record(fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"})
	if got := s.addDomainAnswering(app, "blog.example.com", "false"); got.status != http.StatusCreated {
		t.Fatalf("add blog.example.com, keeping its record: %d %s", got.status, got.body)
	}
	s.cloudflare.record(manual)
	if _, status, failure := s.deployed(app); status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}

	s.moveToNodeB(app)

	// The first Node serves it until it is live on node-b.
	s.wantRecords(marked("z1", "rec1", "shop.example.com"),
		fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"}, manual)
	s.runQueued()
	s.wantRecords(fakeRecord{Zone: "z1", ID: "rec1", Type: "A", Name: "shop.example.com", Content: nodeBIP, Managed: true},
		fakeRecord{Zone: "z1", ID: "cname", Type: "CNAME", Name: "blog.example.com", Content: "blogs.example.net"}, manual)
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
		t.Errorf("dns record after the move = %q, want managed", st)
	}
}

func TestChangingProjectsWithNothingLiveKeepsItsMarkedRecords(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	_, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)

	if got := s.editApp(app, "shop", s.createProject("Elsewhere"), "shop"); got.status != http.StatusOK {
		t.Fatalf("PUT a Project move = %d %q, want 200", got.status, got.body)
	}

	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if field(t, got, "serving_public_ip") != publicIP {
		t.Errorf("GET the moved App = %s, want it still Serving at %s", got.body, publicIP)
	}
}

func TestChangingProjectsWithALiveDeploymentKeepsItsMarkedRecords(t *testing.T) {
	s := withCloudflare(t)
	app := s.createPrivateApp("shop")
	s.mustAddDomain(app, "shop.example.com")
	s.deployed(app)
	s.cloudflare.fail("503 Service Unavailable") // any call to Cloudflare would fail
	_, _, agent := s.readyAppNode("node-b")
	agent.publicIP.set(nodeBIP)
	target := s.createProject("Elsewhere")

	if got := s.editApp(app, "shop", target, "shop"); got.status != http.StatusOK {
		t.Fatalf("PUT a move = %d %q", got.status, got.body)
	}
	s.runQueued()

	s.cloudflare.fail("")
	s.wantRecords(marked("z1", "rec1", "shop.example.com"))
	got := s.get("/api/v1/apps/"+app, withToken(adminToken))
	if st := dnsRecordOf(t, got, "shop.example.com"); st != "managed" {
		t.Errorf("dns record after the move = %q, want managed", st)
	}
}
