//go:build installtest

package installtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

const drillDomain = "recovered.example.test"

func TestCleanNodeRecoveryDrill(t *testing.T) {
	if os.Getenv("INSTALLTEST_RECOVERY_DRILL") != "1" {
		t.Skip("opt-in: see docs/development.md for the real Dashboard and disposable Docker requirements")
	}
	d := recoveryDrillDistro(t)
	source := installAppNode(t, d)
	dest := substrate.Boot(t, d, DockerOK)
	if source.Addr() == dest.Addr() {
		t.Fatal("the replacement did not get a different IP")
	}
	survivor := substrate.Boot(t, d, DockerOK)
	trustPantalan(t, survivor, "root", source.publicKey(t), false)
	setupLog, done := source.addNode(t, survivor, "app", "root", "")
	if done != "ready" {
		t.Fatalf("added App Node setup = %q", done)
	}
	nodes := source.addedNodes(t)
	if len(nodes) != 1 || nodes[0]["address"] != survivor.Addr() {
		t.Fatal("could not find the surviving App Node")
	}
	nodeID := nodes[0]["id"].(string)
	tlsFP := sh(t, source, "pantalan tls fingerprint")
	client := pinned(tlsFP)
	original := drillAPI{addr: source.Addr() + ":8443", token: source.token, client: client}
	replacement := drillAPI{addr: dest.Addr() + ":8443", token: source.token, client: client}
	oldSession := original.signIn(t, source.adminPassword)
	original.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, 200)
	projectID := func(name string) string {
		t.Helper()
		var project struct{ ID string }
		mustJSON(t, original.request(t, "POST", "/api/v1/projects", map[string]string{"name": name}, nil, 201), &project)
		return project.ID
	}
	localProject, survivingProject := projectID("Replaced workloads"), projectID("Surviving workloads")
	makeDrillRepo(t, source)
	var app struct{ ID string }
	mustJSON(t, original.request(t, "POST", "/api/v1/apps", httpapi.CreateAppRequest{
		ProjectID: localProject, NodeID: domain.FirstNodeID, Name: "recovered", RepoURL: "/var/lib/pantalan/drill-app", Port: 8080,
	}, nil, 201), &app)
	appPath := "/api/v1/apps/" + app.ID
	original.request(t, "POST", appPath+"/domains", map[string]string{"hostname": drillDomain, "certificate_authority": "none"}, nil, 201)
	original.deploy(t, appPath)
	assertRecoveryHTTP(t, source, "drill response from a new Deployment")

	dbPassword := "Drill" + randomHex(12)
	createDB := func(name, node, project string, persistent bool) string {
		t.Helper()
		var db struct{ ID, State, Error string }
		mustJSON(t, original.request(t, "POST", "/api/v1/databases", httpapi.DatabaseSettings{
			ProjectID: project, NodeID: node, Name: name, Engine: "redis", Version: "8.4",
			Password: dbPassword, Persistence: &persistent,
		}, nil, 201), &db)
		awaitRecovery(t, name+" Database running", func() bool {
			mustJSON(t, original.request(t, "GET", "/api/v1/databases/"+db.ID, nil, nil, 200), &db)
			if db.State == "failed" {
				t.Fatalf("%s Database failed to start: %s", name, db.Error)
			}
			return db.State == "running"
		})
		return db.ID
	}
	ledger := createDB("surviving-data", nodeID, survivingProject, true)
	cache := createDB("lost-cache", domain.FirstNodeID, localProject, false)
	containerID := sh(t, survivor, "docker ps --no-trunc -q --filter label=pantalan.database="+shellQuote(ledger))
	if containerID == "" {
		t.Fatal("surviving Database has no live container")
	}
	redis := func(command string) string {
		t.Helper()
		r := survivor.Run(t, Cmd{
			Script: "docker exec -e REDISCLI_AUTH " + shellQuote(containerID) + " redis-cli --raw " + command,
			Env:    []string{"REDISCLI_AUTH=" + dbPassword},
		})
		if r.Code != 0 {
			t.Fatalf("surviving Redis command failed: %d", r.Code)
		}
		return strings.TrimSpace(r.Stdout)
	}
	if redis("SET revision at-capture") != "OK" {
		t.Fatal("could not seed the surviving Database")
	}
	dockerState := func() string {
		return sh(t, survivor, "docker inspect -f '{{.Id}} {{.State.Pid}} {{.State.StartedAt}} {{json .Mounts}}' "+shellQuote(containerID))
	}
	before := dockerState()

	s3Config, reader, s3Requests := recoveryStorage(t, source, dest)
	original.request(t, "PUT", "/api/v1/backup-destination", s3Config, nil, 200)
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	kit := sh(t, source, "pantalan installation-backup-keys set-recipient "+shellQuote(key.Recipient().String()))
	sh(t, source, "printf '%s\\n' "+shellQuote("PANTALAN_PUBLIC_IP="+source.Addr())+" >>/etc/pantalan/pantalan.env")
	var receipt domain.InstallationBackup
	mustJSON(t, sh(t, source, "pantalan installation-backup create --s3"), &receipt)
	if receipt.CompletedAt == nil || receipt.Bucket != recoveryBucket || !strings.HasPrefix(receipt.ObjectKey, "installation-backups/") {
		t.Fatal("Pantalan did not confirm an off-Node upload")
	}
	if redis("SET revision after-capture") != "OK" || redis("SAVE") != "OK" {
		t.Fatal("could not advance and persist data after capture")
	}
	// Stop the whole original Node, not just its Dashboard. Do not copy any
	// files from it after this point. Retrieve only from the provider and kit.
	if _, err := docker(t.Context(), nil, "stop", "--time", "10", source.Node.(*container).name); err != nil {
		t.Fatal(err)
	}
	probe, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+original.addr+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := original.client.Do(probe); err == nil {
		response.Body.Close()
		t.Fatal("the fenced Node still answers at its old address")
	}
	artifact := retrieveRecoveryArtifact(t, reader, receipt.ObjectKey)
	t.Logf("retrieved off-Node encrypted object after fencing original: %d bytes, SHA-256 %x", len(artifact), sha256.Sum256(artifact))
	putRecoveryInput(t, dest, "/tmp/drill.backup.b64", base64.StdEncoding.EncodeToString(artifact))
	putRecoveryInput(t, dest, "/tmp/drill.kit", kit)
	putRecoveryInput(t, dest, "/tmp/drill.key", key.String()+"\n")
	sh(t, dest, "umask 077; base64 -d /tmp/drill.backup.b64 >/tmp/drill.backup; rm /tmp/drill.backup.b64")
	base := release.baseURL(goodOrigin)
	sh(t, dest, "curl -fsS -o /tmp/pantalan-verify "+shellQuote(base+"/"+tag+"/pantalan_"+tag+"_linux_"+nodeArch)+
		" && chmod 700 /tmp/pantalan-verify && /tmp/pantalan-verify installation-backup verify /tmp/drill.backup /tmp/drill.kit /tmp/drill.key >/dev/null")
	afterRead := s3Requests.Load()
	if r := (installer{}).run(t, dest, "--restore", "/tmp/drill.backup", "--recovery-kit", "/tmp/drill.kit", "--recovery-key", "/tmp/drill.key"); r.Code != 0 {
		t.Fatalf("restore exited %d", r.Code)
	}
	sh(t, dest, `rm /tmp/drill.backup /tmp/drill.kit /tmp/drill.key /tmp/pantalan-verify
		! grep -q '^PANTALAN_PUBLIC_IP=' /etc/pantalan/pantalan.env`)
	if sh(t, dest, "pantalan tls fingerprint") != tlsFP {
		t.Fatal("restore changed the Dashboard certificate fingerprint")
	}
	replacement.request(t, "GET", "/api/v1/sessions/current", nil, oldSession, 401)
	newSession := replacement.signIn(t, source.adminPassword)
	replacement.request(t, "GET", "/api/v1/sessions/current", nil, newSession, 200)
	for _, id := range []string{localProject, survivingProject} {
		replacement.request(t, "GET", "/api/v1/projects/"+id, nil, nil, 200)
	}
	var savedDestination struct{ Destination domain.BackupDestination }
	mustJSON(t, replacement.request(t, "GET", "/api/v1/backup-destination", nil, nil, 200), &savedDestination)
	if savedDestination.Destination.Endpoint != s3Config["endpoint"] || savedDestination.Destination.Bucket != recoveryBucket {
		t.Fatal("S3 connection metadata was not preserved")
	}
	check := replacement.checklist(t).Inventory
	if !slices.ContainsFunc(check.Databases, func(db service.RecoveryDatabaseInspection) bool {
		return db.DatabaseID == ledger && db.NodeID == nodeID && db.Status == service.RecoveryUnreachable
	}) || !slices.ContainsFunc(check.Databases, func(db service.RecoveryDatabaseInspection) bool {
		return db.DatabaseID == cache && db.Status == service.RecoveryMissing
	}) {
		t.Fatalf("expected the disconnected Database and missing cache: %+v", check.Databases)
	}
	if status := sh(t, dest, "curl -sS -o /dev/null -w '%{http_code}' -H 'Host: "+drillDomain+"' http://127.0.0.1/"); status != "404" {
		t.Fatalf("the replacement published the saved App route before activation: HTTP %s", status)
	}
	replacement.request(t, "POST", appPath+"/deployments", nil, nil, 409)
	replacement.request(t, "POST", "/api/v1/databases/"+cache+"/start", nil, nil, 409)

	// Confirm the locally chosen replacement IP, not a restored override.
	sh(t, dest, "printf '%s\\n' "+shellQuote("PANTALAN_PUBLIC_IP="+dest.Addr())+" >>/etc/pantalan/pantalan.env; systemctl restart pantalan.service")
	const agentConfig = "/etc/pantalan/agent.conf"
	agentTrust := sh(t, survivor, "sed '/^server=/d' "+agentConfig+" | sha256sum")
	sh(t, survivor, "sed -i "+shellQuote("s/^server=.*/server="+replacement.addr+"/")+" "+agentConfig+" && systemctl restart pantalan-agent.service")
	awaitRecovery(t, "surviving agent and Database reconnect without re-enrollment", func() bool {
		return slices.ContainsFunc(replacement.checklist(t).Inventory.Databases, func(db service.RecoveryDatabaseInspection) bool {
			return db.DatabaseID == ledger && db.NodeID == nodeID && db.Status == service.RecoveryUnverified && db.VolumePresent
		})
	})
	if sh(t, survivor, "sed '/^server=/d' "+agentConfig+" | sha256sum") != agentTrust {
		t.Fatal("reconnection changed agent trust material")
	}
	var connection httpapi.DatabaseConnection
	mustJSON(t, replacement.request(t, "GET", "/api/v1/databases/"+ledger+"/connection", nil, nil, 200), &connection)
	if connection.Password != dbPassword || redis("GET revision") != "after-capture" || dockerState() != before {
		t.Fatal("restored credentials, newer data, or the running workload changed")
	}
	t.Log("original Admin signs in, old session refused; original token, TLS and agent trust preserved; newer Redis data and container unchanged")

	// Use only the replacement's local resolver for the reserved .test name.
	sh(t, dest, "printf '%s\\n' "+shellQuote(source.Addr()+" "+drillDomain)+" >>/etc/hosts")
	browser := func(phase string) {
		t.Helper()
		browserRecovery(t, map[string]string{
			"origin": "https://" + replacement.addr, "password": source.adminPassword,
			"phase": phase, "publicIP": dest.Addr(), "cache": cache, "domain": drillDomain,
		})
	}
	browser("activate")
	makeDrillRepo(t, dest) // redeployment acquires source separately, never from the artifact
	newDeployment := replacement.deploy(t, appPath)
	assertRecoveryHTTP(t, dest, "drill response from a new Deployment")
	browser("dns-mismatch")
	sh(t, dest, `set -e
		awk '$2 != "`+drillDomain+`"' /etc/hosts >/tmp/drill.hosts
		printf '%s\n' `+shellQuote(dest.Addr()+" "+drillDomain)+` >>/tmp/drill.hosts
		cat /tmp/drill.hosts >/etc/hosts
		rm /tmp/drill.hosts
		systemctl restart pantalan.service`)
	var review service.RecoveryDomainReview
	mustJSON(t, replacement.request(t, "GET", "/api/v1/recovery/domains/"+drillDomain, nil, nil, 200), &review)
	if !review.DNS.Reconciled {
		t.Fatalf("local DNS correction did not match: target %q, confirmed %q, observed %v (%s)",
			review.DNS.PublicIP, review.DNS.ReplacementIP, review.DNS.Addresses, review.DNS.Conflict)
	}
	browser("partial")
	sh(t, dest, "systemctl restart pantalan.service")
	if s := replacement.checklist(t).State; !s.Activated || !s.PartiallyComplete || s.Complete || s.Resolution(domain.RecoveryDatabasePrefix, cache) != service.RecoveryAcknowledged {
		t.Fatalf("partial activation did not persist across restart: %+v", s)
	}
	replacement.request(t, "POST", "/api/v1/databases/"+cache+"/start", nil, nil, 409)
	assertRecoveryHTTP(t, dest, "drill response from a new Deployment")
	// Prove the separate repair path too, after verifying normal reconnection
	// with the original identity. Get the host pin from the survivor's console.
	sh(t, survivor, `systemctl stop pantalan-agent.service
		sed -i 's/^secret=.*/secret=lost/' /etc/pantalan/agent.conf`)
	awaitRecovery(t, "survivor disconnected for trust repair", func() bool {
		return slices.ContainsFunc(replacement.checklist(t).Inventory.Nodes, func(n service.RecoveryNodeInspection) bool {
			return n.NodeID == nodeID && n.Status == service.RecoveryUnreachable
		})
	})
	pins := sh(t, survivor, `for key in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$key" | cut -d' ' -f2; done`)
	var hostKey string
	for _, pin := range strings.Fields(pins) {
		if strings.Contains(setupLog, "fingerprint is "+pin+".") {
			hostKey = pin
			break
		}
	}
	if hostKey == "" {
		t.Fatal("survivor SSH identity no longer matches setup")
	}
	repair := replacement
	repair.client = pinned(tlsFP)
	repair.client.Timeout = 2 * time.Minute
	repair.request(t, "POST", "/api/v1/recovery/nodes/"+nodeID+"/reenroll", httpapi.ReenrollNodeRequest{
		AgentAddress: replacement.addr, HostKey: hostKey,
	}, nil, http.StatusNoContent)
	if dockerState() != before || redis("GET revision") != "after-capture" || sh(t, survivor, "sed '/^server=/d' "+agentConfig+" | sha256sum") == agentTrust {
		t.Fatal("re-enrollment did not rotate trust while preserving the newer workload")
	}
	t.Log("re-enrolled disconnected survivor with verified SSH host key; running Redis and newer data unchanged")
	browser("complete")
	if !replacement.checklist(t).State.Complete {
		t.Fatal("Dashboard did not save full recovery completion")
	}
	sh(t, dest, "systemctl restart pantalan.service")
	if replacement.recovery(t).RecoveryMode {
		t.Fatal("completed recovery did not exit Recovery Mode on restart")
	}
	assertRecoveryHTTP(t, dest, "drill response from a new Deployment")
	var latest deployment
	mustJSON(t, replacement.request(t, "GET", appPath+"/deployments/"+newDeployment, nil, nil, 200), &latest)
	if latest.Status != "live" || dockerState() != before || redis("GET revision") != "after-capture" {
		t.Fatal("normal restart lost the recovered Deployment or changed the surviving workload")
	}
	const normalResponse = "drill response after Recovery Mode"
	sh(t, dest, `runuser -u pantalan -- sh -ec '
		cd /var/lib/pantalan/drill-app
		sed -i "s/drill response from a new Deployment/`+normalResponse+`/" Dockerfile
		git -c user.name=drill -c user.email=drill@example.test commit -qm post-recovery -- Dockerfile'`)
	normalDeployment := replacement.deploy(t, appPath)
	if normalDeployment == newDeployment {
		t.Fatal("normal deployment reused the recovery Deployment ID")
	}
	assertRecoveryHTTP(t, dest, normalResponse)
	sh(t, dest, "systemctl restart pantalan.service")
	var persisted deployment
	mustJSON(t, replacement.request(t, "GET", appPath+"/deployments/"+normalDeployment, nil, nil, 200), &persisted)
	if replacement.recovery(t).RecoveryMode || persisted.Status != "live" {
		t.Fatal("restart did not preserve normal mode and the post-recovery Deployment")
	}
	assertRecoveryHTTP(t, dest, normalResponse)
	t.Log("a new revision deployed after exit from Recovery Mode and served its distinct HTTP response before and after restart")
	if s3Requests.Load() != afterRead {
		t.Fatal("recovery unexpectedly contacted the S3 provider")
	}
	var fresh domain.InstallationBackup
	mustJSON(t, sh(t, dest, "pantalan installation-backup create --s3"), &fresh)
	if fresh.CompletedAt == nil || fresh.Bucket != recoveryBucket || fresh.ObjectKey == receipt.ObjectKey {
		t.Fatal("a fresh off-Node copy using the restored provider connection was not confirmed")
	}
	_ = retrieveRecoveryArtifact(t, reader, fresh.ObjectKey)
	t.Log("explicit post-recovery upload and independent retrieval succeeded with the restored S3 connection")
	t.Log("Dashboard activated, rejected mismatched manual DNS, saved partial holds across restart, then completed; Deployment and HTTP persisted in normal mode")
}

func recoveryDrillDistro(t *testing.T) Distro {
	t.Helper()
	if _, ok := substrate.(*containers); !ok {
		t.Fatal("this drill requires the privileged systemd container substrate")
	}
	if !slices.Contains(selectedDistros(t), "debian-12") {
		t.Fatal("the recovery drill requires INSTALLTEST_DISTROS to include debian-12")
	}
	return distros[0]
}

func putRecoveryInput(t *testing.T, n Node, path, data string) {
	t.Helper()
	if r := n.Run(t, Cmd{Script: "umask 077; cat >" + shellQuote(path), Stdin: data}); r.Code != 0 {
		t.Fatalf("could not write fixture input %s: %d", path, r.Code)
	}
}

func awaitRecovery(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		if ready() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func makeDrillRepo(t *testing.T, n Node) {
	t.Helper()
	sh(t, n, `runuser -u pantalan -- sh -ec '
		git init -q -b main /var/lib/pantalan/drill-app
		cd /var/lib/pantalan/drill-app
		cat >Dockerfile <<"EOF"
FROM busybox@sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4
RUN mkdir /www && echo "drill response from a new Deployment" >/www/index.html
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
EOF
		git add Dockerfile && git -c user.name=drill -c user.email=drill@example.test commit -qm app'`)
}

func assertRecoveryHTTP(t *testing.T, n Node, want string) {
	t.Helper()
	awaitRecovery(t, "routed HTTP response", func() bool {
		r := n.Run(t, Cmd{Script: "curl -fsS --max-time 5 -H 'Host: " + drillDomain + "' http://127.0.0.1/"})
		return r.Code == 0 && strings.TrimSpace(r.Stdout) == want
	})
}

type drillAPI struct {
	addr, token   string
	client        *http.Client
	omitErrorBody bool
}

func (a drillAPI) request(t *testing.T, method, path string, body any, cookie *http.Cookie, want int) string {
	t.Helper()
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "https://"+a.addr+path, payload)
	if err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil && method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", "https://"+a.addr)
	}
	if cookie == nil {
		req.Header.Set("Authorization", "Bearer "+a.token)
	} else {
		req.AddCookie(cookie)
	}
	res, err := a.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		if a.omitErrorBody {
			data = nil
		}
		t.Fatalf("%s %s: HTTP %d, want %d: %s %v", method, path, res.StatusCode, want, data, err)
	}
	return string(data)
}

func (a drillAPI) signIn(t *testing.T, password string) *http.Cookie {
	t.Helper()
	res, err := postSignIn(a.client, a.addr, "alice", password)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == 204 {
		for _, cookie := range res.Cookies() {
			if cookie.Secure && cookie.HttpOnly && strings.HasPrefix(cookie.Name, "__Host-") {
				return cookie
			}
		}
	}
	t.Fatalf("Admin sign-in = %d without a usable session", res.StatusCode)
	return nil
}

func (a drillAPI) recovery(t *testing.T) httpapi.RecoveryChecklistResponse {
	t.Helper()
	var state httpapi.RecoveryChecklistResponse
	mustJSON(t, a.request(t, "GET", "/api/v1/recovery", nil, nil, 200), &state)
	return state
}

func (a drillAPI) checklist(t *testing.T) service.RecoveryChecklist {
	t.Helper()
	state := a.recovery(t)
	if !state.RecoveryMode || state.Checklist == nil {
		t.Fatal("expected persistent Recovery Mode and checklist")
	}
	return *state.Checklist
}

func (a drillAPI) deploy(t *testing.T, path string) string {
	t.Helper()
	var dep struct{ ID string }
	mustJSON(t, a.request(t, "POST", path+"/deployments", nil, nil, 202), &dep)
	path += "/deployments/" + dep.ID
	awaitRecovery(t, "Deployment live", func() bool {
		var status deployment
		mustJSON(t, a.request(t, "GET", path, nil, nil, 200), &status)
		if status.Status == "failed" {
			if a.omitErrorBody {
				t.Fatalf("Deployment failed: %s", path)
			}
			t.Fatalf("Deployment failed: %s\n%s", status.Error, a.request(t, "GET", path+"/log", nil, nil, 200))
		}
		return status.Status == "live"
	})
	return dep.ID
}

func browserRecovery(t *testing.T, opts map[string]string) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "e2e/recovery-drill.mjs")
	cmd.Dir = filepath.Join(root, "web/app")
	body, err := json.Marshal(opts)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(body)
	if log, err := cmd.CombinedOutput(); err != nil {
		for _, field := range []string{"password", "key", "readKey", "readSecret"} {
			if opts[field] != "" {
				log = bytes.ReplaceAll(log, []byte(opts[field]), []byte("[redacted]"))
			}
		}
		t.Fatalf("Dashboard %s: %v\n%s", opts["phase"], err, log)
	}
}
