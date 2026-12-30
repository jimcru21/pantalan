//go:build installtest

package installtest

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVMReleaseQualification(t *testing.T) {
	baseline := os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE")
	if baseline == "" {
		t.Skip("qualification requires the maintainer-selected published baseline and exact candidate")
	}
	if _, ok := substrate.(*vms); !ok || os.Getenv("INSTALLTEST_VM_REQUIRED") != "1" || tag != "v1.0.0" || os.Getenv("INSTALLTEST_RELEASE_DIR") == "" {
		t.Fatal("qualification requires usable KVM and exact v1.0.0 assets")
	}
	if len(selectedDistros(t)) != 1 {
		t.Fatal("run qualification on exactly one distribution per runner")
	}
	forEachDistro(t, func(t *testing.T, d Distro) {
		if !t.Run("populated", func(t *testing.T) { qualifyPopulated(t, d, baseline) }) {
			return
		}
		if !t.Run("installer-faults", func(t *testing.T) { qualifyInstallerFaults(t, d, baseline) }) {
			return
		}
		if !t.Run("ssh-recovery", func(t *testing.T) { runOfflineRecoveryDrill(t, d, Bare, baseline, tag) }) {
			return
		}
		t.Run("unsupported-jump", func(t *testing.T) { qualifyUnsupportedJump(t, d, baseline) })
		t.Run("ipv6-firewall", func(t *testing.T) {
			checkVMIPv6StagesFirewall(t, d)
			t.Log("qualification-pass: ipv6-firewall")
		})
		if d.Name == "ubuntu-24.04" {
			t.Run("snap-docker", func(t *testing.T) {
				checkVMSnapDockerRefusal(t, d)
				t.Log("qualification-pass: snap-docker")
			})
		}
	})
}

func qualifyUnsupportedJump(t *testing.T, d Distro, baseline string) {
	t.Helper()
	policy, err := os.ReadFile(filepath.Join(os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE_DIR"), "upgrade-path"))
	fields := strings.Fields(string(policy))
	if err != nil || len(fields) < 3 || fields[0] != baseline || fields[1] != baseline {
		t.Fatal("the bootstrap policy must name a supported older Release")
	}
	source := fields[2]
	n := substrate.Boot(t, d, Bare)
	r := (installer{published: source}).run(t, n, "--admin-user", "alice", "--no-firewall")
	if r.Code != 0 {
		t.Fatalf("published source %s could not install", source)
	}
	first := parseSummary(t, r.Output())
	before := localRecoverySource(t, n)
	assertFailedNaming(t, (installer{}).run(t, n), "Cannot Upgrade directly", source, tag, baseline, "Nothing was changed")
	if got := localRecoverySource(t, n); got != before {
		t.Fatal("unsupported jump changed the source")
	}
	assertServiceRunning(t, n)
	assertAdminSignsIn(t, n, net.JoinHostPort(n.Addr(), "8443"), installed{
		AdminUser: "alice", AdminPassword: first.AdminPassword, Fingerprint: first.Fingerprint,
	})
	t.Log("qualification-pass: unsupported-jump")
}

func installQualificationBaseline(t *testing.T, d Distro, baseline string) (*vm, drillAPI, summary) {
	t.Helper()
	n := substrate.Boot(t, d, Bare).(*vm)
	machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[nodeArch]
	shEnv(t, n, `set -eu
 . /etc/os-release
 test "$ID-$VERSION_ID" = "$DISTRO"
 test "$(uname -m)" = "$MACHINE"`, "DISTRO="+d.Name, "MACHINE="+machine)
	r := (installer{release: baseline}).run(t, n, "--admin-user", "alice", "--no-firewall")
	if r.Code != 0 {
		t.Fatal("published baseline did not install")
	}
	first := parseSummary(t, r.Output())
	api := drillAPI{addr: net.JoinHostPort(n.Addr(), "8443"), client: pinned(first.Fingerprint), token: sh(t, n, `sed -n 's/^PANTALAN_ADMIN_TOKEN=//p' /etc/pantalan/pantalan.env`)}
	assertQualificationBinary(t, n, baseline, os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE_DIR"))
	return n, api, first
}

func assertQualificationBinary(t *testing.T, n Node, version, dir string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "sha256sum", filepath.Join(dir, "pantalan_"+version+"_linux_"+nodeArch)).Output()
	if err != nil {
		t.Fatalf("hash exact %s binary: %v", version, err)
	}
	if got := sh(t, n, "sha256sum /usr/local/bin/pantalan"); strings.Fields(got)[0] != strings.Fields(string(out))[0] {
		t.Fatalf("running installation does not have the exact %s binary", version)
	}
}

func qualifyPopulated(t *testing.T, d Distro, baseline string) {
	n, api, first := installQualificationBaseline(t, d, baseline)
	n.Reboot(t)
	awaitDrillDashboard(t, api)
	assertServiceRunning(t, n)
	sh(t, n, "systemctl is-active --quiet docker.service && docker info >/dev/null")
	pointUpgradesAtTheFakeRelease(t, n)
	session := api.signIn(t, n, first.AdminPassword)
	api.request(t, "GET", "/api/v1/sessions/current", nil, session, 200)
	sessionAfterUpgrade := http.StatusUnauthorized
	if _, enrolled := installerAuthenticators.Load(n); enrolled {
		sessionAfterUpgrade = http.StatusOK
	}
	t.Log("qualification-pass: reboot")

	control := appNode{Node: n, token: api.token}
	remote, remoteID := control.addQualificationNode(t, d, "app")
	build, buildID := control.addQualificationNode(t, d, "build")
	var project struct{ ID string }
	mustJSON(t, api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Release qualification"}, nil, 201), &project)
	projectPath := "/api/v1/projects/" + project.ID
	api.request(t, "PUT", projectPath, httpapi.ProjectSettings{Name: "Release qualification", UploadLimitMB: 128}, nil, 200)

	password := "Drill" + randomHex(12)
	createDB := func(spec httpapi.DatabaseSettings) httpapi.Database {
		t.Helper()
		spec.ProjectID, spec.Password = project.ID, password
		if spec.Engine != "redis" {
			spec.Username, spec.DatabaseName = "qualifier", "qualifier"
		}
		var db httpapi.Database
		mustJSON(t, api.request(t, "POST", "/api/v1/databases", spec, nil, 201), &db)
		awaitRecovery(t, spec.Name+" running", func() bool {
			mustJSON(t, api.request(t, "GET", "/api/v1/databases/"+db.ID, nil, nil, 200), &db)
			if db.State == "failed" {
				t.Fatalf("%s did not start", spec.Name)
			}
			return db.State == "running"
		})
		if db.NodeID != spec.NodeID {
			t.Fatal("Database on the wrong App Node")
		}
		return db
	}
	pg := createDB(httpapi.DatabaseSettings{NodeID: remoteID, Name: "postgres-ledger", Engine: "postgresql", Version: "17"})
	maria := createDB(httpapi.DatabaseSettings{NodeID: domain.FirstNodeID, Name: "maria-ledger", Engine: "mariadb", Version: "11.8"})
	persistence := true
	redis := createDB(httpapi.DatabaseSettings{NodeID: remoteID, Name: "redis-ledger", Engine: "redis", Version: "8.4", Persistence: &persistence})
	dbPath := func(db httpapi.Database) string { return "/api/v1/databases/" + db.ID }
	api.request(t, "PUT", dbPath(pg)+"/backup-schedule", httpapi.BackupSchedule{DailyBackups: true, KeepBackups: 5}, nil, 200)
	var pgConn httpapi.DatabaseConnection
	mustJSON(t, api.request(t, "GET", dbPath(pg)+"/connection", nil, nil, 200), &pgConn)

	// Use a musl BusyBox in the Alpine image so the Git App can serve HTTP and query PostgreSQL.
	const repo = "/var/lib/pantalan/drill-app"
	makeDrillRepo(t, n)
	sh(t, n, `runuser -u pantalan -- sh -ec '
 cd /var/lib/pantalan/drill-app
 sed -i "1cFROM postgres:17-alpine\nCOPY --from=busybox:1.37.0-musl /bin/busybox /qual/busybox\nENTRYPOINT []" Dockerfile
 sed -i "s/\"httpd\"/\"\/qual\/busybox\", \"httpd\"/" Dockerfile
 git -c user.name=drill -c user.email=drill@example.test commit -qm postgres-client -- Dockerfile'`)
	makeApp := func(req httpapi.CreateAppRequest) string {
		t.Helper()
		req.ProjectID = project.ID
		var created struct{ ID string }
		mustJSON(t, api.request(t, "POST", "/api/v1/apps", req, nil, 201), &created)
		return "/api/v1/apps/" + created.ID
	}
	appSecret := randomHex(16)
	gitApp := makeApp(httpapi.CreateAppRequest{NodeID: domain.FirstNodeID, Name: "qualification-git", RepoURL: repo, Port: 8080, Env: map[string]string{"DATABASE_URL": pgConn.URL, "QUAL_SECRET": appSecret}})
	cpu, mem := 0.5, int64(128)
	api.request(t, "PUT", gitApp, httpapi.AppSettings{ProjectID: project.ID, Name: "qualification-git", RepoURL: repo, Port: 8080, CPULimit: &cpu, MemoryLimitMB: &mem}, nil, 200)
	api.request(t, "POST", gitApp+"/volumes", httpapi.AddVolumeRequest{Path: "/persist"}, nil, 201)
	const host = "qualification.example.test"
	// A deterministic, previously issued Certificate fixture exercises persistence
	// and TLS serving, not public issuance or certificate renewal.
	sh(t, n, `set -eu
 dir=/var/lib/pantalan/certs/letsencrypt-staging
 install -d -o pantalan -g pantalan -m 0700 "$dir"
 umask 077
 openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 60 -subj /CN=qualification.example.test -addext subjectAltName=DNS:qualification.example.test -keyout /run/qual.key -out /run/qual.crt >/dev/null 2>&1
 cat /run/qual.key /run/qual.crt >"$dir/qualification.example.test"
 chown pantalan:pantalan "$dir/qualification.example.test"
 rm /run/qual.key`)
	api.request(t, "POST", gitApp+"/domains", httpapi.AddDomainRequest{Hostname: host, CertificateAuthority: domain.AuthorityLetsEncryptStaging}, nil, 201)
	t.Log("diagnostic: deploying git")
	dep := api.deploy(t, gitApp)
	if !strings.Contains(api.request(t, "GET", gitApp+"/deployments/"+dep+"/log", nil, nil, 200), "==> building on the Build Node") {
		t.Fatal("baseline Git build did not use Build Node")
	}
	gitContainer := sh(t, n, "docker ps --no-trunc -q --filter label=pantalan.deployment="+shellQuote(dep))
	if gitContainer == "" {
		t.Fatal("Git App not running on installation Node")
	}
	image := httpapi.CreateAppRequest{NodeID: remoteID, Name: "qualification-image", BuildType: "image", Image: "nginx:alpine", Port: 80}
	imageApp := makeApp(image)
	const remoteHost = "remote-qualification.example.test"
	api.request(t, "POST", imageApp+"/domains", httpapi.AddDomainRequest{Hostname: remoteHost, CertificateAuthority: domain.AuthorityNone}, nil, 201)
	t.Log("diagnostic: deploying image")
	imageDep := api.deploy(t, imageApp)
	imageContainer := sh(t, remote, "docker ps --no-trunc -q --filter label=pantalan.deployment="+shellQuote(imageDep))
	image.Name = "qualification-stopped"
	stoppedApp := makeApp(image)
	t.Log("diagnostic: deploying stopped")
	stoppedDep := api.deploy(t, stoppedApp)
	api.request(t, "POST", stoppedApp+"/stop", nil, nil, 200)
	probe := makeApp(httpapi.CreateAppRequest{NodeID: domain.FirstNodeID, Name: "qualification-rebuild", RepoURL: repo, Port: 8080})

	ctr := func(db httpapi.Database) string { return domain.DatabaseContainerPrefix + db.ID }
	pgSQL := func(sql string) string {
		return shEnv(t, n, `docker exec -e PGCONNECT_TIMEOUT=5 "$CTR" sh -ec 'exec psql -XAt -w "$DATABASE_URL" -c "$1"' sh "$SQL"`, "CTR="+gitContainer, "SQL="+sql)
	}
	mariaSQL := func(sql string) string {
		return shEnv(t, n, `docker exec -e MYSQL_PWD "$CTR" mariadb -N -u qualifier qualifier -e "$SQL"`, "MYSQL_PWD="+password, "CTR="+ctr(maria), "SQL="+sql)
	}
	redisCLI := func(cmd string) string {
		return shEnv(t, remote, "docker exec -e REDISCLI_AUTH "+shellQuote(ctr(redis))+" redis-cli --raw "+cmd, "REDISCLI_AUTH="+password)
	}
	awaitRecovery(t, "the Git App can query its Project's PostgreSQL across Nodes", func() bool {
		result := n.Run(t, Cmd{Script: `docker exec -e PGCONNECT_TIMEOUT=3 "$CTR" sh -ec 'exec psql -XAt -w "$DATABASE_URL" -c "select current_database()"'`, Env: []string{"CTR=" + gitContainer}})
		return result.Code == 0 && strings.TrimSpace(result.Stdout) == "qualifier"
	})
	pgSQL("create table drill (v text); insert into drill values ('before')")
	mariaSQL("create table drill (v text); insert into drill values ('before')")
	if redisCLI("SET drill before") != "OK" {
		t.Fatal("could not seed Redis")
	}
	shEnv(t, n, `docker exec "$CTR" sh -ec 'echo before >/persist/drill'`, "CTR="+gitContainer)

	checkWorkloads := func(want string) {
		t.Helper()
		if pgSQL("select v from drill") != want || mariaSQL("select v from drill") != want || redisCLI("GET drill") != want {
			t.Fatal("managed Database did not return written value")
		}
		if shEnv(t, n, `docker exec "$CTR" cat /persist/drill`, "CTR="+gitContainer) != want {
			t.Fatal("Volume data changed")
		}
		shEnv(t, n, `docker exec "$CTR" sh -ec 'test "$QUAL_SECRET" = "$1"' sh "$SECRET"`, "CTR="+gitContainer, "SECRET="+appSecret)
	}
	routes := func() {
		t.Helper()
		awaitRecovery(t, "both App routes and the seeded Certificate", func() bool {
			local := n.Run(t, Cmd{Script: `curl -fsS --noproxy '*' --max-time 5 --cacert /run/qual.crt --resolve qualification.example.test:443:127.0.0.1 https://qualification.example.test/`})
			remoteRoute := n.Run(t, Cmd{Script: "curl -fsS --noproxy '*' --max-time 5 -H 'Host: " + remoteHost + "' http://" + remote.Addr() + "/"})
			return local.Code == 0 && strings.Contains(local.Stdout, "drill response from a new Deployment") && remoteRoute.Code == 0 && strings.Contains(remoteRoute.Stdout, "Welcome to nginx")
		})
	}
	continuity := func() string {
		t.Helper()
		for _, name := range []string{gitContainer, imageContainer} {
			if name == "" {
				t.Fatal("missing live Deployment container")
			}
		}
		shEnv(t, remote, `test -z "$(docker ps -q --filter label=pantalan.deployment="$STOPPED")"`, "STOPPED="+stoppedDep)
		for _, id := range []string{imageDep, stoppedDep} {
			shEnv(t, n, `test -z "$(docker ps -a -q --filter label=pantalan.deployment="$DEP")"`, "DEP="+id)
		}
		if sh(t, build, "docker ps -q --filter label=pantalan.app; docker ps -q --filter label=pantalan.database") != "" {
			t.Fatal("workload placed on the Build Node")
		}
		const inspect = `docker inspect -f '{{.Id}} {{.State.Running}} {{.State.Pid}} {{.State.StartedAt}} {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}' `
		return sh(t, n, inspect+gitContainer+" "+ctr(maria)) + "\n" + sh(t, remote, inspect+imageContainer+" "+ctr(pg)+" "+ctr(redis))
	}
	checkWorkloads("before")
	routes()
	containers := continuity()
	if !strings.Contains(containers, " 500000000 134217728\n") {
		t.Fatal("Git App Limits did not reach Docker")
	}
	oldAppEnv := api.request(t, "GET", gitApp+"/env", nil, nil, 200)
	api.request(t, "POST", "/api/v1/upgrade/check", nil, nil, 200)
	api.request(t, "POST", "/api/v1/upgrade", nil, nil, 409)
	backup := makeQualificationBackup(t, n, api, baseline)
	browserRecovery(t, session, map[string]string{
		"phase": "upgrade", "origin": "https://" + api.addr, "target": tag,
	})
	t.Log("qualification-pass: dashboard-upgrade")
	awaitRecovery(t, "exact candidate serves the Dashboard without repair", func() bool {
		status, body := apiStatusOnNode(t, n)
		var u httpapi.Upgrade
		return status == 200 && json.Unmarshal([]byte(body), &u) == nil && u.Running == tag && u.LastUpgrade != nil && u.LastUpgrade.OK && u.LastUpgrade.From == baseline && u.LastUpgrade.To == tag
	})
	for _, node := range []Node{n, remote, build} {
		awaitRecovery(t, "candidate executable reaches Node", func() bool { return sh(t, node, "pantalan version") == tag })
		assertQualificationBinary(t, node, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
	}
	assertAdminSignsIn(t, n, api.addr, installed{AdminUser: "alice", AdminPassword: first.AdminPassword, Fingerprint: first.Fingerprint})
	api.request(t, "GET", "/api/v1/sessions/current", nil, session, sessionAfterUpgrade)
	for _, id := range []string{remoteID, buildID} {
		awaitRecovery(t, "registered Node reconnects without repair", func() bool {
			var node httpapi.NodeDetail
			mustJSON(t, api.request(t, "GET", "/api/v1/nodes/"+id, nil, nil, 200), &node)
			return node.Status.Level == httpapi.StatusOK || node.Status.Level == httpapi.StatusWarn
		})
	}
	var savedProject httpapi.ProjectSettings
	mustJSON(t, api.request(t, "GET", projectPath, nil, nil, 200), &savedProject)
	var scheduled httpapi.Database
	mustJSON(t, api.request(t, "GET", dbPath(pg), nil, nil, 200), &scheduled)
	if savedProject.UploadLimitMB != 128 || !scheduled.DailyBackups || scheduled.KeepBackups != 5 || api.request(t, "GET", gitApp+"/env", nil, nil, 200) != oldAppEnv {
		t.Fatal("Upgrade changed Project limit, Backup schedule or App env")
	}
	var stopped httpapi.App
	mustJSON(t, api.request(t, "GET", stoppedApp, nil, nil, 200), &stopped)
	if stopped.State != "stopped" || stopped.NodeID != remoteID {
		t.Fatal("stopped App failed to stay stopped on its App Node")
	}
	checkWorkloads("before")
	pgSQL("update drill set v='after'")
	mariaSQL("update drill set v='after'")
	if redisCLI("SET drill after") != "OK" {
		t.Fatal("post-Upgrade Redis write failed")
	}
	shEnv(t, n, `docker exec "$CTR" sh -ec 'echo after >/persist/drill'`, "CTR="+gitContainer)
	checkWorkloads("after")
	routes()
	if continuity() != containers {
		t.Fatal("Upgrade restarted, moved, replaced or changed a healthy container")
	}
	built := api.deploy(t, probe)
	if !strings.Contains(api.request(t, "GET", probe+"/deployments/"+built+"/log", nil, nil, 200), "==> building on the Build Node") {
		t.Fatal("candidate Git build did not use Build Node")
	}
	t.Log("qualification-pass: populated-upgrade")
	points := localRecoveryPoints(t, n)
	if len(points) != 1 || points[0].Release != baseline {
		t.Fatal("populated Upgrade did not leave its baseline Local recovery point")
	}
	sh(t, n, "systemctl stop pantalan.service && rm /usr/local/bin/pantalan")
	restoredRelease, assetDir := baseline, os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE_DIR")
	if restorePointOverSSH(t, n, points[0].ID) {
		restoredRelease, assetDir = tag, os.Getenv("INSTALLTEST_RELEASE_DIR")
	}
	assertQualificationBinary(t, n, restoredRelease, assetDir)
	awaitDrillDashboard(t, api)
	api.request(t, "GET", "/api/v1/sessions/current", nil, session, 401)
	if !api.recovery(t).RecoveryMode || continuity() != containers {
		t.Fatal("populated SSH recovery did not enter Recovery Mode with the same containers")
	}
	if shEnv(t, remote, `docker exec -e PGPASSWORD "$CTR" psql -XAt -w -U qualifier -d qualifier -c 'select v from drill'`, "CTR="+ctr(pg), "PGPASSWORD="+password) != "after" ||
		mariaSQL("select v from drill") != "after" || redisCLI("GET drill") != "after" ||
		shEnv(t, n, `docker exec "$CTR" cat /persist/drill`, "CTR="+gitContainer) != "after" {
		t.Fatal("populated SSH recovery rewound independent Database or Volume writes")
	}
	if dep := api.request(t, "GET", probe+"/deployments", nil, nil, 200); strings.Contains(dep, built) {
		t.Fatal("restored SQLite kept the post-point Deployment definition")
	}
	qualifyFencedFallback(t, d, n, build, buildID, api, first, restoredRelease, backup, points[0].ID, projectPath, probe, dbPath(pg))
}

func apiStatusOnNode(t *testing.T, n Node) (int, string) {
	t.Helper()
	return api(t, n, "GET", "/api/v1/upgrade")
}

type qualificationBackup struct{ artifact, kit, key string }

func makeQualificationBackup(t *testing.T, n Node, api drillAPI, baseline string) qualificationBackup {
	t.Helper()
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var current domain.InstallationBackupKeys
	mustJSON(t, sh(t, n, "pantalan installation-backup-keys status"), &current)
	kit := sh(t, n, "pantalan installation-backup-keys set-recipient"+quoteAll([]string{key.Recipient().String(), current.Revision}))
	copy := sh(t, n, `set -eu
 path=/var/lib/pantalan/qualification.backup
 trap 'rm -f "$path"' EXIT
 pantalan installation-backup create "$path" >/dev/null
 base64 -w0 "$path"`)
	artifact, err := base64.StdEncoding.DecodeString(copy)
	if err != nil {
		t.Fatal("invalid retrieved Installation Backup encoding")
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := func(kind string, b []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}) }
	dir := t.TempDir()
	put := func(name string, b []byte, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	binary, err := os.ReadFile(filepath.Join(os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE_DIR"), "pantalan_"+baseline+"_linux_"+nodeArch))
	if err != nil {
		t.Fatal(err)
	}
	verifier := put("pantalan", binary, 0700)
	cmd := exec.CommandContext(t.Context(), verifier, "installation-backup", "verify", "--verifier-key", put("verifier.pem", pemBytes("PRIVATE KEY", private), 0600), put("backup", artifact, 0600), put("kit", []byte(kit), 0600), put("recovery.key", []byte(key.String()+"\n"), 0600))
	receipt, err := cmd.Output()
	if err != nil {
		t.Fatalf("published baseline could not verify the retrieved backup off-Node: %v", err)
	}
	verification := "/api/v1/installation-backup-verification"
	api.request(t, "PUT", verification+"/verifier", map[string]any{"previous_revision": 0, "public_key": string(pemBytes("PUBLIC KEY", public))}, nil, 200)
	var status struct{ Valid bool }
	mustJSON(t, api.request(t, "POST", verification, json.RawMessage(receipt), nil, 200), &status)
	if !status.Valid {
		t.Fatal("published baseline rejected a fresh off-Node Verification receipt")
	}
	return qualificationBackup{artifact: copy, kit: kit, key: key.String() + "\n"}
}

func qualifyFencedFallback(t *testing.T, d Distro, n *vm, build Node, buildID string, original drillAPI, first summary, baseline string, backup qualificationBackup, pointID, project, probe, database string) {
	t.Helper()
	// The old installation must refuse an invalid local point and remain fenced
	// while the independently retrieved Installation Backup is restored.
	shEnv(t, n, `set -eu
 printf damaged >>"$ROOT/$ID/manifest.json"
 if printf '%s\n' "$ID" | unshare -n /usr/local/sbin/pantalan-recover restore "$ID" >/run/qual-refusal 2>&1; then exit 1; fi
 grep -q 'clean Node' /run/qual-refusal`, "ROOT="+pointsDir, "ID="+pointID)
	if len(localRecoveryPoints(t, n)) != 0 {
		t.Fatal("corrupt Local recovery point is still usable")
	}
	// Reconcile the mixed Build Node in Local recovery. The existing
	// clean-Node recovery path only needs to reconnect that same Release.
	buildState := func(api drillAPI) service.RecoveryNodeInspection {
		t.Helper()
		for _, inspection := range api.checklist(t).Inventory.Nodes {
			if inspection.NodeID == buildID {
				return inspection
			}
		}
		t.Fatal("restore lost the Build Node registration")
		return service.RecoveryNodeInspection{}
	}
	original.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: service.RecoveryReviewAccess}, nil, 204)
	original.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: service.RecoveryActivate}, nil, 204)
	awaitRecovery(t, "Build Node reconnects to the restored controller", func() bool {
		state := buildState(original)
		return state.AgentRelease == tag && state.Status != service.RecoveryUnreachable
	})
	original.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{
		Action: service.RecoveryReconcileNodeAgent, ID: buildID, Token: tag,
	}, nil, 204)
	awaitRecovery(t, "Build Node serves the restored Release", func() bool { return buildState(original).AgentRelease == baseline })
	fenceVM(t, n)
	dest := substrate.Boot(t, d, Bare)
	if dest.Addr() == n.Addr() {
		t.Fatal("replacement VM must have a distinct IP")
	}
	putRecoveryInput(t, dest, "/tmp/qual.b64", backup.artifact)
	putRecoveryInput(t, dest, "/tmp/qual.kit", backup.kit)
	putRecoveryInput(t, dest, "/tmp/qual.key", backup.key)
	sh(t, dest, `umask 077; base64 -d /tmp/qual.b64 >/tmp/qual.backup; rm /tmp/qual.b64`)
	if r := (installer{release: tag}).run(t, dest, "--restore", "/tmp/qual.backup", "--recovery-kit", "/tmp/qual.kit", "--recovery-key", "/tmp/qual.key"); r.Code != 0 {
		t.Fatal("fenced clean-Node restore failed")
	}
	sh(t, dest, "rm /tmp/qual.backup /tmp/qual.kit /tmp/qual.key")
	assertQualificationBinary(t, dest, tag, os.Getenv("INSTALLTEST_RELEASE_DIR"))
	api := drillAPI{addr: net.JoinHostPort(dest.Addr(), "8443"), token: original.token, client: pinned(first.Fingerprint)}
	api.signIn(t, dest, first.AdminPassword)
	api.request(t, "GET", project, nil, nil, 200)
	api.request(t, "GET", database+"/connection", nil, nil, 200)
	api.request(t, "POST", probe+"/deployments", nil, nil, 409)
	act := func(action, id string, want int) {
		t.Helper()
		api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{Action: action, ID: id}, nil, want)
	}
	act(service.RecoveryReviewAccess, "", 204)
	act(service.RecoveryActivate, "", 409)
	act(service.RecoveryFenceOriginal, "", 204)
	act(service.RecoveryActivate, "", 204)
	// Re-point the recorded Build Node's existing enrollment only after fencing.
	shEnv(t, build, `sed -i "s/^server=.*/server=$SERVER/" /etc/pantalan/agent.conf && systemctl restart pantalan-agent.service`, "SERVER="+api.addr)
	awaitRecovery(t, "Build Node reconnects to the clean Node", func() bool {
		state := buildState(api)
		return state.AgentRelease == baseline && state.Status != service.RecoveryUnreachable
	})
	if baseline != tag {
		api.request(t, "POST", "/api/v1/recovery/actions", service.RecoveryDecision{
			Action: service.RecoveryReconcileNodeAgent, ID: buildID, Token: baseline,
		}, nil, 204)
		awaitRecovery(t, "Build Node reaches the clean Node's Release", func() bool { return buildState(api).AgentRelease == tag })
	}
	makeDrillRepo(t, dest)
	act(service.RecoveryDeployStateless, strings.TrimPrefix(probe, "/api/v1/apps/"), 204)
	deployment := api.deploy(t, probe)
	if !strings.Contains(api.request(t, "GET", probe+"/deployments/"+deployment+"/log", nil, nil, 200), "==> building on the Build Node") {
		t.Fatal("clean-Node Deployment did not use the recovered Build Node")
	}
	shEnv(t, dest, `set -eu
 ctr=$(docker ps -q --filter label=pantalan.deployment="$DEP")
 test -n "$ctr"
 docker exec "$ctr" wget -qO- http://127.0.0.1:8080/ | grep -Fxq 'drill response from a new Deployment'`, "DEP="+deployment)
	t.Log("qualification-pass: fenced-clean-node")
}
