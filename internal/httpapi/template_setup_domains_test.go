package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var domainCatalogEntry = strings.NewReplacer(
	`"type":"app-node","required":true}]`, `"type":"app-node","required":true},{"name":"public-hostname","type":"hostname","required":true}]`,
	`"volumes":[`, `"httpPort":8080,"domains":[{"name":"web","hostname":"public-hostname","scheme":"https"}],"settings":[{"name":"ORIGIN","source":"domain-https-origin","domain":"web"}],"readiness":{"path":"/health/ready"},"volumes":[`,
).Replace(catalogEntry)

func confirmSetupDomain(t *testing.T, review response, name, hostname string, options map[string]any) string {
	t.Helper()
	body := map[string]any{
		"identity": field(t, review, "identity"), "name": name,
		"inputs": map[string]string{"app-node": domain.FirstNodeID, "public-hostname": hostname},
	}
	if options != nil {
		body["domain_options"] = map[string]any{"public-hostname": options}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTemplateSetupDomainCorrectionAndInternalReadiness(t *testing.T) {
	templatePath := "/health/" + strings.Repeat("a", 4096)
	s := setupSeam(t, strings.Replace(domainCatalogEntry, "/health/ready", templatePath, 1))
	project := s.project()
	session := withSession(s.signedIn())
	review := s.setupReview(project, session)
	if strings.Contains(review.body, `"setup_blocker":`) {
		t.Fatalf("Domain Template should offer Setup: %s", review.body)
	}
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	rivalPath := "/api/v1/apps/" + s.createApp("rival") // claimed after review
	apps := s.get("/api/v1/apps", session)
	rival := s.get(rivalPath, session)
	for _, tc := range []struct {
		host string
		want int
	}{{"RIVAL.example.test", http.StatusConflict}, {"https://rival.example.test", http.StatusBadRequest}} {
		if got := s.do(http.MethodPut, path, confirmSetupDomain(t, review, "Workbench", tc.host, nil), session); got.status != tc.want || field(t, got, "field") != "inputs.public-hostname" {
			t.Fatalf("hostname %q: %d %s", tc.host, got.status, got.body)
		}
	}
	if got := s.get(path, session); got.status != http.StatusNotFound {
		t.Fatalf("rejected Setup exists: %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps", session); got.body != apps.body {
		t.Fatalf("rejection changed Apps: %s → %s", apps.body, got.body)
	}
	if got := s.get(rivalPath, session); got.body != rival.body {
		t.Fatalf("rejection changed the rival App: %s → %s", rival.body, got.body)
	}

	const hostname = "workbench.example.test"
	if got := s.do(http.MethodPut, path, confirmSetupDomain(t, review, "Workbench", "Workbench.example.test", nil), session); got.status != http.StatusAccepted {
		t.Fatalf("corrected hostname: %d %s", got.status, got.body)
	}
	complete := setupAppProgress(t, s.waitForSetup(path, session, "complete"), 1)[0]
	appID, depID := complete.ID, complete.DeploymentID
	appPath := "/api/v1/apps/" + appID
	if got := hostnamesIn(t, s.get(appPath, session)); !slices.Equal(got, []string{hostname}) {
		t.Fatalf("Domains before first Deployment ran = %v", got)
	}
	if got := s.get(appPath+"/env", session); got.status != http.StatusOK || !strings.Contains(got.body, "ORIGIN=https://"+hostname) {
		t.Fatalf("derived origin: %d %s", got.status, got.body)
	}
	before := s.get(appPath, session)
	settings := map[string]any{
		"project_id": project, "name": field(t, before, "name"), "build_type": "image",
		"image": field(t, before, "image"), "port": field(t, before, "port"),
		"http_health_timeout_seconds": 75,
	}
	if got := s.do(http.MethodPut, appPath, asJSON(t, settings), session); got.status != http.StatusOK || field(t, got, "http_health_path") != templatePath {
		t.Fatalf("updating timing lost the Template path: %d %s", got.status, got.body)
	}
	settings["http_health_path"] = templatePath
	if got := s.do(http.MethodPut, appPath, asJSON(t, settings), session); got.status != http.StatusOK {
		t.Fatalf("round-tripping the existing Template path: %d %s", got.status, got.body)
	}
	settings["http_health_path"] = "/new"
	if got := s.do(http.MethodPut, appPath, asJSON(t, settings), session); got.status != http.StatusOK || field(t, got, "http_health_path") != "/new" {
		t.Fatalf("editing the Template path: %d %s", got.status, got.body)
	}
	s.runQueued()
	if got := s.deploymentStatus(appID, depID); got != "live" {
		t.Fatalf("Deployment = %q, want live", got)
	}
	upstream := s.upstreamOf(appID, depID)
	if got := s.health.calls(); !slices.Equal(got, []string{upstream + templatePath}) {
		t.Fatalf("internal HTTP targets = %v", got)
	}
	s.wantRoutes("after Template cutover", map[string]string{hostname: upstream})
	app := decode[struct{ Domains []domain.Domain }](t, s.get(appPath, session))
	if d := app.Domains[0]; d.DNSRecord.Status != domain.DNSRecordManual || d.Certificate.Status != domain.CertificatePending {
		t.Fatalf("public Domain = %+v, want manual DNS and pending HTTPS", d)
	}
}

func connectSetupCloudflare(s *seam) {
	s.t.Helper()
	s.publicIP.set(publicIP)
	s.cloudflareToken("cf-token")
	if got := s.saveCloudflareToken("cf-token"); got.status != http.StatusOK {
		s.t.Fatalf("save Cloudflare Connection: %d %s", got.status, got.body)
	}
}

func TestTemplateSetupDomainUsesOrdinaryDNSAndCertificatePolicy(t *testing.T) {
	for _, replace := range []bool{false, true} {
		name := "keep"
		if replace {
			name = "replace"
		}
		t.Run(name, func(t *testing.T) {
			s := setupSeam(t, domainCatalogEntry)
			connectSetupCloudflare(s)
			other := conflicting[1]
			s.cloudflare.record(other)
			session := withSession(s.signedIn())
			project := s.project()
			review := s.setupReview(project, session)
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			confirm := func(host string, opts map[string]any) response {
				return s.do(http.MethodPut, path, confirmSetupDomain(t, review, "Workbench", host, opts), session)
			}
			conflict := confirm(other.Name, nil)
			if conflict.status != http.StatusConflict || field(t, conflict, "field") != "replace_dns_record.public-hostname" ||
				!strings.Contains(conflict.body, other.Content) {
				t.Fatalf("unanswered DNS conflict: %d %s", conflict.status, conflict.body)
			}
			for _, tc := range []struct {
				host string
				auth domain.CertificateAuthority
			}{{"workbench.example.test", domain.AuthorityCloudflareOriginCA}, {other.Name, domain.AuthorityNone}} {
				if got := confirm(tc.host, map[string]any{"certificate_authority": tc.auth}); got.status != http.StatusBadRequest ||
					field(t, got, "field") != "certificate_authority.public-hostname" {
					t.Fatalf("disallowed Certificate authority %q: %d %s", tc.auth, got.status, got.body)
				}
			}
			if got := s.get("/api/v1/apps", session); got.body != "[]\n" {
				t.Fatalf("rejection created Apps: %s", got.body)
			}
			if got := s.get(path, session); got.status != http.StatusNotFound {
				t.Fatalf("rejection saved Setup: %d %s", got.status, got.body)
			}
			s.wantRecords(other)
			opts := map[string]any{"replace_dns_record": replace, "certificate_authority": domain.AuthorityLetsEncryptStaging}
			if replace {
				opts["dns_conflict_token"] = field(t, conflict, "dns_conflict_token")
			}
			if got := confirm(other.Name, opts); got.status != http.StatusAccepted {
				t.Fatalf("explicit DNS answer: %d %s", got.status, got.body)
			}
			complete := setupAppProgress(t, s.waitForSetup(path, session, "complete"), 1)[0]
			app := decode[struct{ Domains []domain.Domain }](t, s.get("/api/v1/apps/"+complete.ID, session))
			if len(app.Domains) != 1 || app.Domains[0].CertificateAuthority != domain.AuthorityLetsEncryptStaging {
				t.Fatalf("App Domains = %+v", app.Domains)
			}
			want := domain.DNSRecordManual
			if replace {
				want = domain.DNSRecordManaged
				s.wantRecords(marked("z1", "rec1", other.Name))
			} else {
				s.wantRecords(other)
			}
			if got := app.Domains[0].DNSRecord.Status; got != want {
				t.Fatalf("DNS status = %q, want %q", got, want)
			}
		})
	}
}

func TestTemplateSetupDNSConsentDoesNotCoverLaterRecords(t *testing.T) {
	for _, change := range []string{"before acceptance", "while queued", "before DNS retry", "before Origin CA recovery"} {
		t.Run(change, func(t *testing.T) {
			s := setupSeam(t, domainCatalogEntry)
			connectSetupCloudflare(s)
			project, session := s.project(), withSession(s.signedIn())
			review := s.setupReview(project, session)
			base := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c8"
			path := base + "1"
			original := conflicting[1]
			s.cloudflare.record(original)
			opts := map[string]any{"certificate_authority": domain.AuthorityCloudflareOriginCA}
			confirm := func() response {
				return s.do(http.MethodPut, path, confirmSetupDomain(t, review, "Workbench", original.Name, opts), session)
			}
			conflict := confirm()
			if conflict.status != http.StatusConflict {
				t.Fatalf("review DNS conflict = %d %s", conflict.status, conflict.body)
			}
			token := field(t, conflict, "dns_conflict_token")
			opts["replace_dns_record"], opts["dns_conflict_token"] = true, token
			changed := original
			changed.Content = "changed.example.net"
			if change == "before acceptance" {
				s.cloudflare.forgetRecords()
				s.cloudflare.record(changed) // Same provider ID, different contents.
				if got := confirm(); got.status != http.StatusConflict || !strings.Contains(got.body, changed.Content) {
					t.Fatalf("old consent accepted a changed record: %d %s", got.status, got.body)
				}
				if got := s.get(path, session); got.status != http.StatusNotFound {
					t.Fatalf("Setup was accepted before new consent: %d", got.status)
				}
				s.wantRecords(changed)
				return
			}
			var unblock func()
			switch change {
			case "while queued":
				var admitting <-chan struct{}
				admitting, unblock = s.holdSetupAdmission()
				if got := s.do(http.MethodPut, base+"2", confirmSetupDomain(t, review, "Other", "first.example.test", nil), session); got.status != http.StatusAccepted {
					t.Fatalf("queue another Setup: %d %s", got.status, got.body)
				}
				awaitSetupAdmission(t, admitting)
			case "before DNS retry":
				s.cloudflare.mu.Lock()
				s.cloudflare.failWriteHost = original.Name
				s.cloudflare.mu.Unlock()
			case "before Origin CA recovery":
				s.cloudflare.setSSLMode(original.Zone, "flexible")
				unblock = s.cloudflare.stick("SetSSLMode")
			}
			if unblock != nil {
				t.Cleanup(unblock)
			}
			if got := confirm(); got.status != http.StatusAccepted {
				t.Fatalf("confirm reviewed replacement = %d %s", got.status, got.body)
			}
			switch change {
			case "while queued":
				s.cloudflare.forgetRecords()
				s.cloudflare.record(changed)
				unblock()
				s.waitForSetup(path, session, "blocked")
				s.wantRecords(changed)
			case "before DNS retry":
				s.waitForSetup(path, session, "complete")
				s.clock.waitForTimer(t)
				s.wantRecords()
				s.cloudflare.record(changed)
				s.cloudflare.mu.Lock()
				s.cloudflare.failWriteHost = ""
				s.cloudflare.mu.Unlock()
				s.clock.advance(5 * time.Minute)
				s.waitForSetupResponse("/api/v1/apps", session, func(r response) bool {
					return strings.Contains(r.body, changed.Content)
				})
				s.wantRecords(changed)
			case "before Origin CA recovery":
				s.cloudflare.waitAsked(t)
				kept := marked(original.Zone, "rec1", original.Name)
				kept.Proxied = true
				s.wantRecords(kept)
				s.stop()
				unblock()
				changed.ID = "later-record"
				s.cloudflare.record(changed)
				s.restartWithReopenedStore()
				s.waitForSetup(path, session, "blocked")
				s.wantRecords(kept, changed)
				if got := s.cloudflare.sslModeWrites(); !slices.Equal(got, []string{original.Zone + "=strict"}) {
					t.Fatalf("unfinished Origin CA change not restored: %v", got)
				}
			}
		})
	}
}

func TestTemplateSetupDomainClaimRacesOrdinaryDomainCreation(t *testing.T) {
	s := setupSeam(t, domainCatalogEntry)
	connectSetupCloudflare(s)
	session := withSession(s.signedIn())
	project := s.project()
	review := s.setupReview(project, session)
	base := "/api/v1/projects/" + project + "/template-setups/"
	path := base + "6b920ad4-01de-4c52-90f2-2858a1b50c81"
	rival := s.createPrivateApp("rival")
	const host = "rival.example.com"

	release := s.cloudflare.stick("Records")
	t.Cleanup(release)
	result := make(chan response, 1)
	body := confirmSetupDomain(t, review, "Workbench", host, nil)
	go func() { result <- s.do(http.MethodPut, path, body, session) }()
	s.cloudflare.waitAsked(t)
	if got := s.addDomainAnswering(rival, host, "false"); got.status != http.StatusCreated {
		t.Fatalf("ordinary Domain claiming hostname: %d %s", got.status, got.body)
	}
	before := s.get("/api/v1/apps", session)
	release()
	if got := <-result; got.status != http.StatusConflict || field(t, got, "field") != "inputs.public-hostname" {
		t.Fatalf("Setup accepted a hostname claimed during confirmation: %d %s", got.status, got.body)
	}
	if got := s.get(path, session); got.status != http.StatusNotFound {
		t.Fatalf("losing Setup exists: %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps", session); got.body != before.body {
		t.Fatalf("losing Setup changed Apps: %s → %s", before.body, got.body)
	}

	admitting, unblock := s.holdSetupAdmission()
	if got := s.do(http.MethodPut, path, confirmSetupDomain(t, review, "First", "first.example.test", nil), session); got.status != http.StatusAccepted {
		t.Fatalf("hold the worker: %d %s", got.status, got.body)
	}
	select {
	case <-admitting:
	case <-time.After(3 * time.Second):
		t.Fatal("the first Setup did not try to queue its Deployment")
	}
	next := base + "6b920ad4-01de-4c52-90f2-2858a1b50c82"
	const reserved = "reserved.example.test"
	if got := s.do(http.MethodPut, next, confirmSetupDomain(t, review, "Second", reserved, nil), session); got.status != http.StatusAccepted {
		t.Fatalf("reserve hostname: %d %s", got.status, got.body)
	}
	if got := s.addDomain(rival, "Reserved.example.test"); got.status != http.StatusConflict {
		t.Fatalf("ordinary Domain took an accepted Setup's hostname: %d %s", got.status, got.body)
	}
	if got := s.setDashboardDomain(reserved); got.status != http.StatusConflict {
		t.Fatalf("Dashboard took an accepted Setup's hostname: %d %s", got.status, got.body)
	}
	another := base + "6b920ad4-01de-4c52-90f2-2858a1b50c83"
	if got := s.do(http.MethodPut, another, confirmSetupDomain(t, review, "Third", reserved, nil), session); got.status != http.StatusConflict {
		t.Fatalf("another Setup took an accepted Setup's hostname: %d %s", got.status, got.body)
	}
	unblock()
	done := setupAppProgress(t, s.waitForSetup(next, session, "complete"), 1)[0]
	if got := hostnamesIn(t, s.get("/api/v1/apps/"+done.ID, session)); !slices.Equal(got, []string{reserved}) {
		t.Fatalf("accepted Setup's Domains = %v", got)
	}
	if got := hostnamesIn(t, s.get("/api/v1/apps/"+rival, session)); !slices.Equal(got, []string{host}) {
		t.Fatalf("rival's Domains = %v", got)
	}
}

var multiAppDomainEntry = strings.NewReplacer(
	`"type":"app-node","required":true}]`, `"type":"app-node","required":true},{"name":"web-host","type":"hostname","required":true},{"name":"worker-host","type":"hostname","required":true}]`,
	`"node":"app-node","volumes":[{"name":"data"`, `"node":"app-node","httpPort":8080,"domains":[{"name":"web","hostname":"web-host","scheme":"https"}],"volumes":[{"name":"data"`,
	`"node":"app-node","volumes":[{"name":"jobs"`, `"node":"app-node","httpPort":8081,"domains":[{"name":"worker","hostname":"worker-host","scheme":"http"}],"volumes":[{"name":"jobs"`,
).Replace(multiAppTemplate("app-node"))

func TestTemplateSetupDomainsOfEveryAppExistBeforeFirstAdmission(t *testing.T) {
	s := setupSeam(t, multiAppDomainEntry)
	session := withSession(s.signedIn())
	project := s.project()
	review := s.setupReview(project, session)
	path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	confirm := func(workerHost string) response {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"identity": field(t, review, "identity"),
			"inputs": map[string]string{
				"app-node": domain.FirstNodeID, "web-host": "web.example.test", "worker-host": workerHost,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodPut, path, string(body), session)
	}
	if got := confirm("Web.example.test"); got.status != http.StatusBadRequest || field(t, got, "field") != "inputs.worker-host" {
		t.Fatalf("duplicate hostname across Apps: %d %s", got.status, got.body)
	}
	if got := s.get("/api/v1/apps", session); got.body != "[]\n" {
		t.Fatalf("duplicate hostname created resources: %s", got.body)
	}
	admitted, unblock := s.holdSetupAdmission()
	if got := confirm("worker.example.test"); got.status != http.StatusAccepted {
		t.Fatalf("confirm distinct hostnames: %d %s", got.status, got.body)
	}
	awaitSetupAdmission(t, admitted)
	apps := setupAppProgress(t, s.get(path, session), 2)
	for i, want := range []struct {
		host string
		ca   domain.CertificateAuthority
	}{{"web.example.test", domain.AuthorityLetsEncrypt}, {"worker.example.test", domain.AuthorityNone}} {
		app := decode[struct{ Domains []domain.Domain }](t, s.get("/api/v1/apps/"+apps[i].ID, session))
		if len(app.Domains) != 1 || app.Domains[0].Hostname != want.host || app.Domains[0].CertificateAuthority != want.ca {
			t.Fatalf("Domains of %s at the first admission = %+v, want %s on %s", apps[i].Name, app.Domains, want.host, want.ca)
		}
	}
	unblock()
	s.waitForSetup(path, session, "complete")
}

func TestTemplateSetupReplaysMixedResourcesAfterDomainCheckpointInterrupt(t *testing.T) {
	for _, outcome := range []string{"resume", "abandon"} {
		t.Run(outcome, func(t *testing.T) {
			const webHost, workerHost = "web.example.test", "worker.example.test"
			hosts, mounts := [2]string{webHost, workerHost}, [2]string{"/data", "/jobs"}
			s := setupSeam(t, multiAppDomainEntry)
			project, session := s.project(), withSession(s.signedIn())
			rival := s.createPrivateApp("rival")
			path := "/api/v1/projects/" + project + "/template-setups/6b920ad4-01de-4c52-90f2-2858a1b50c81"
			review := s.setupReview(project, session)
			body, err := json.Marshal(map[string]any{
				"identity": field(t, review, "identity"),
				"inputs": map[string]string{
					"app-node": domain.FirstNodeID, "web-host": webHost, "worker-host": workerHost,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			exec := s.execStoreSQL()
			exec(`CREATE TRIGGER interrupt_web_domain BEFORE UPDATE ON template_setups
				WHEN NEW.step = 3 AND NEW.step > OLD.step
				BEGIN SELECT RAISE(ABORT, 'interrupted web Domain checkpoint'); END`)

			confirmed := s.do(http.MethodPut, path, string(body), session)
			if confirmed.status != http.StatusAccepted {
				t.Fatalf("confirmation = %d %s", confirmed.status, confirmed.body)
			}
			for i, app := range setupAppProgress(t, confirmed, 2) {
				if app.ID != "" || app.DeploymentID != "" ||
					!slices.Equal(app.Volumes, []domain.TemplateSetupVolume{{Path: mounts[i]}}) ||
					!slices.Equal(app.DomainHostnames, []string{hosts[i]}) {
					t.Fatalf("confirmation exposed unearned IDs or lost the plan: %s", confirmed.body)
				}
			}

			s.waitForLog("interrupted web Domain checkpoint")
			pending := s.get(path, session)
			progress := setupAppProgress(t, pending, 2)
			web, worker := progress[0], progress[1]
			if field(t, pending, "status") != "pending" || web.ID == "" || worker.ID == "" ||
				len(web.Volumes) != 1 || web.Volumes[0].ID == "" ||
				!slices.Equal(worker.Volumes, []domain.TemplateSetupVolume{{Path: "/jobs"}}) ||
				web.DeploymentID != "" || worker.DeploymentID != "" {
				t.Fatalf("interrupted Setup did not reflect saved progress: %s", pending.body)
			}
			webPath, workerPath := "/api/v1/apps/"+web.ID, "/api/v1/apps/"+worker.ID
			wantHosts := func(appPath string, want ...string) {
				t.Helper()
				if got := hostnamesIn(t, s.get(appPath, session)); !slices.Equal(got, want) {
					t.Fatalf("%s Domains = %v, want %v", appPath, got, want)
				}
			}
			wantEmpty := func(paths ...string) {
				t.Helper()
				for _, path := range paths {
					if got := s.get(path, session); got.status != http.StatusOK || got.body != "[]\n" {
						t.Fatalf("%s = %d %s, want no resources", path, got.status, got.body)
					}
				}
			}
			wantReserved := func(host string) {
				t.Helper()
				if got := s.addDomain(rival, host); got.status != http.StatusConflict {
					t.Fatalf("another App claimed %s: %d %s", host, got.status, got.body)
				}
				if got := s.setDashboardDomain(host); got.status != http.StatusConflict {
					t.Fatalf("Dashboard claimed %s: %d %s", host, got.status, got.body)
				}
			}
			wantHosts(webPath, webHost)
			wantHosts(workerPath)
			wantEmpty(workerPath+"/volumes", webPath+"/deployments", workerPath+"/deployments")

			s.restartWithReopenedStore()
			if got := s.get(path, session); got.status != http.StatusOK || got.body != pending.body {
				t.Fatalf("reopened Setup changed while its checkpoint was still interrupted: %d %s", got.status, got.body)
			}
			wantReserved(workerHost)

			if outcome == "abandon" {
				volumePath := webPath + "/volumes/" + web.Volumes[0].ID
				if got := s.do(http.MethodPatch, volumePath, `{"removed":true}`, session); got.status != http.StatusOK {
					t.Fatalf("mark the saved Volume removed: %d %s", got.status, got.body)
				}
				s.waitForSetup(path, session, "blocked")
				if got := s.do(http.MethodPost, path+"/abandon", "", session); got.status != http.StatusOK || field(t, got, "status") != "abandoned" {
					t.Fatalf("abandon = %d %s", got.status, got.body)
				}
				if got := s.addDomain(rival, workerHost); got.status != http.StatusCreated {
					t.Fatalf("abandoned reservation still claims %s: %d %s", workerHost, got.status, got.body)
				}
				wantHosts(webPath, webHost)
				wantHosts(workerPath)
				assertSetupList(t, s.get(webPath+"/volumes", session), web.Volumes[0].ID)
				wantEmpty(workerPath+"/volumes", webPath+"/deployments", workerPath+"/deployments")
				return
			}

			s.stop()
			// Pause again just after the worker's Volume write, to correct a missing
			// checkpointed Domain before it can affect the sibling's provisioning.
			exec(`CREATE TRIGGER interrupt_worker_volume BEFORE UPDATE ON template_setups
				WHEN NEW.step = 4 AND NEW.step > OLD.step
				BEGIN SELECT RAISE(ABORT, 'interrupted worker Volume checkpoint'); END`)
			exec(`DROP TRIGGER interrupt_web_domain`)
			s.restartWithReopenedStore()
			s.waitForLog("interrupted worker Volume checkpoint")
			wantHosts(webPath, webHost)
			wantReserved(webHost) // Still owned by the attached Domain.
			workerVolumeID := setupResourceID(t, s.get(workerPath+"/volumes", session))
			if got := s.removeDomain(web.ID, webHost); got.status != http.StatusOK {
				t.Fatalf("remove the checkpointed Domain: %d %s", got.status, got.body)
			}
			exec(`DROP TRIGGER interrupt_worker_volume`)
			blocked := s.waitForSetup(path, session, "blocked")
			if !strings.Contains(blocked.body, webHost) {
				t.Fatalf("missing checkpointed Domain did not block replay: %s", blocked.body)
			}
			wantHosts(webPath)
			wantHosts(workerPath)
			wantEmpty(webPath+"/deployments", workerPath+"/deployments")
			wantReserved(workerHost)

			// This ordinary add also proves the checkpoint released the reservation.
			if got := s.addDomain(web.ID, webHost); got.status != http.StatusCreated {
				t.Fatalf("restore the checkpointed Domain: %d %s", got.status, got.body)
			}
			admitted, unblock := s.holdSetupAdmission()
			if got := s.do(http.MethodPost, path+"/resume", "", session); got.status != http.StatusAccepted {
				t.Fatalf("resume = %d %s", got.status, got.body)
			}
			awaitSetupAdmission(t, admitted)
			atAdmission := setupAppProgress(t, s.get(path, session), 2)
			wantHosts(webPath, webHost)
			wantHosts(workerPath, workerHost)
			wantEmpty(webPath+"/deployments", workerPath+"/deployments")
			for i, appPath := range []string{webPath, workerPath} {
				wantVolumeID := []string{web.Volumes[0].ID, workerVolumeID}[i]
				app := atAdmission[i]
				if app.ID != progress[i].ID || app.NodeID != progress[i].NodeID || app.DeploymentID != "" ||
					!slices.Equal(app.Volumes, []domain.TemplateSetupVolume{{ID: wantVolumeID, Path: progress[i].Volumes[0].Path}}) {
					t.Fatalf("resource links before first admission changed or are incomplete: %+v", app)
				}
				assertSetupList(t, s.get(appPath+"/volumes", session), wantVolumeID)
			}
			unblock()

			complete := setupAppProgress(t, s.waitForSetup(path, session, "complete"), 2)
			queued := s.scheduler.take()
			if len(queued) != 2 {
				t.Fatalf("first Deployment admissions = %v, want one per App", queued)
			}
			for i, appPath := range []string{webPath, workerPath} {
				if complete[i].DeploymentID != queued[i] {
					t.Fatalf("%s Deployment link = %q, want its original admission %s", appPath, complete[i].DeploymentID, queued[i])
				}
				assertSetupList(t, s.get(appPath+"/deployments", session), queued[i], "queued")
			}
		})
	}
}
