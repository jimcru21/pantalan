//go:build installtest

package installtest

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVMNodeLossDrill(t *testing.T) {
	if os.Getenv("INSTALLTEST_NODE_LOSS") != "1" {
		t.Skip("opt-in: see docs/development.md for the required KVM host")
	}
	if _, ok := substrate.(*vms); !ok {
		t.Fatal("Node loss requires separate KVM guests")
	}
	active, err := virsh(t.Context(), "net-list", "--name")
	if err != nil || !slices.Contains(strings.Fields(active), "default") {
		t.Fatal("Node loss requires the active libvirt default network")
	}
	selected := selectedDistros(t)
	if len(selected) != 1 || selected[0] != "debian-12" {
		t.Fatal("Node loss requires Debian 12 only")
	}
	distro := distros[slices.IndexFunc(distros, func(d Distro) bool { return d.Name == selected[0] })]
	t.Logf("Node loss fixture: release=%s architecture=%s distro=%s", tag, nodeArch, distro.Name)
	d, source := prepareNodeLoss(t, distro)
	files := d.seedFiles(t, source)
	db := d.createDB(t, source.id, "store")
	dbURL := d.connection(t, db)
	near := d.probe(t, source, source.id, "near", dbURL)
	far := d.probe(t, d.control, domain.FirstNodeID, "far", dbURL)
	awaitRecovery(t, "near connects to PostgreSQL by Internal name", func() bool {
		r := near.sql(t, "SELECT current_database();")
		return r.Code == 0 && strings.TrimSpace(r.Stdout) == "fixture"
	})
	if r := near.sql(t, "CREATE TABLE kept(v text); INSERT INTO kept VALUES ('before-loss');"); r.Code != 0 {
		t.Fatal("could not seed one row from the near App")
	}
	for _, probe := range []lossProbe{near, far} {
		probe.awaitRow(t, "before-loss")
		probe.awaitHTTP(t, "files:8080/cgi-bin/data", volumeRevision)
	}
	d.managementOutage(t, source, files, db, near, far)
	replacement, files, far := d.recoverWorkloads(t, source, files, db, near, far)
	d.replaceBuilder(t, replacement, files, far)
	assertVMFenced(t, source.vm)
	t.Log("node-loss-pass: management reconnect, fenced App Node recovery and Build Node replacement")
}

type nodeLossDrill struct {
	control appNode
	distro  Distro
	api     drillAPI
	project string
	repo    string
	cfg     map[string]string
	reader  *s3.Client
	creds   httpapi.BackupReadCredentials
	key     *age.X25519Identity
	kit     service.RecoveryKit
	cert    lossCertificate
}

type lossNode struct {
	*vm
	id string
}

func (d nodeLossDrill) add(t *testing.T, role string) lossNode {
	t.Helper()
	n, id := d.control.addQualificationNode(t, d.distro, role)
	return lossNode{vm: n.(*vm), id: id}
}

func (n lossNode) assertDistinct(t *testing.T, old lossNode) {
	t.Helper()
	if n.spec.Name == old.spec.Name || n.Addr() == old.Addr() || n.id == old.id {
		t.Fatal("replacement reused a fenced VM identity, address or registration")
	}
}

func prepareNodeLoss(t *testing.T, distro Distro) (nodeLossDrill, lossNode) {
	t.Helper()
	control := installAppNode(t, distro)
	source, sourceID := control.addQualificationNode(t, distro, "app")
	api := drillAPI{
		addr: net.JoinHostPort(control.Addr(), "8443"), token: control.token,
		client: pinned(sh(t, control, "pantalan tls fingerprint")), omitErrorBody: true,
	}
	// The Node endpoint can spend ten seconds waiting for the cut agent.
	api.client.Timeout = 15 * time.Second
	cfg, reader, _ := recoveryStorage(t, control)
	sh(t, control, "systemctl restart pantalan.service")
	awaitDrillDashboard(t, api)
	storageStatus := sh(t, control, "curl --noproxy '*' -sS --max-time 5 -o /dev/null -w '%{http_code}' "+shellQuote(cfg["endpoint"]))
	if len(storageStatus) != 3 || !strings.Contains("234", storageStatus[:1]) {
		t.Fatal("the controller could not reach the TLS storage fixture from libvirt")
	}
	api.request(t, "PUT", "/api/v1/backup-destination", cfg, nil, 200)
	creds, err := reader.Options().Credentials.Retrieve(t.Context())
	if err != nil {
		t.Fatal("could not retrieve the independent read-only fixture credentials")
	}
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var kit service.RecoveryKit
	lossDecode(t, sh(t, control, "pantalan installation-backup-keys set-recipient "+shellQuote(key.Recipient().String())), &kit)
	sh(t, control, "pantalan installation-backup-keys confirm "+shellQuote(kit.Revision))
	var project struct{ ID string }
	lossDecode(t, api.request(t, "POST", "/api/v1/projects", map[string]string{"name": "Node loss"}, nil, 201), &project)
	makeVolumeDrillRepo(t, control)
	return nodeLossDrill{
		control: control, distro: distro, api: api, project: project.ID,
		repo: makePrivateProbeRepo(t, control), cfg: cfg, reader: reader,
		creds: httpapi.BackupReadCredentials{AccessKey: creds.AccessKeyID, SecretKey: creds.SecretAccessKey},
		key:   key, kit: kit, cert: makeLossCertificate(t),
	}, lossNode{vm: source.(*vm), id: sourceID}
}

// Connection responses and restore previews can contain secrets or confirmations.
func lossDecode(t *testing.T, body string, out any) {
	t.Helper()
	if json.Unmarshal([]byte(body), out) != nil {
		t.Fatalf("could not decode drill API response into %T", out)
	}
}

func (d nodeLossDrill) createApp(t *testing.T, nodeID, name, repo string, env map[string]string) string {
	t.Helper()
	var app struct{ ID string }
	lossDecode(t, d.api.request(t, "POST", "/api/v1/apps", httpapi.CreateAppRequest{
		ProjectID: d.project, NodeID: nodeID, Name: name, RepoURL: repo, Port: 8080, Env: env,
	}, nil, 201), &app)
	if app.ID == "" {
		t.Fatalf("missing ID for App %s", name)
	}
	return app.ID
}

func (d nodeLossDrill) seedFiles(t *testing.T, source lossNode) volumeDrillApp {
	t.Helper()
	files := volumeDrillApp{
		id:   d.createApp(t, source.id, "files", "/var/lib/pantalan/volume-drill-app", nil),
		name: "files", host: addedVolumeDomain, node: source,
	}
	for _, mount := range []string{"/data", "/extra"} {
		d.api.request(t, "POST", files.path()+"/volumes", httpapi.AddVolumeRequest{Path: mount}, nil, 201)
	}
	d.cert.install(t, source)
	d.api.request(t, "POST", files.path()+"/domains", httpapi.AddDomainRequest{
		Hostname: files.host, CertificateAuthority: domain.AuthorityLetsEncryptStaging,
	}, nil, 201)
	dep := d.api.deploy(t, files.path())
	lossContainer(t, source, dep)
	files.exec(t, `umask 027; printf captured >/data/value; ln -s value /data/sym; printf companion >/extra/value`)
	d.cert.route(source).await(t, volumeRevision)
	return files
}

func (d nodeLossDrill) createDB(t *testing.T, nodeID, name string) httpapi.Database {
	t.Helper()
	var db httpapi.Database
	lossDecode(t, d.api.request(t, "POST", "/api/v1/databases", httpapi.DatabaseSettings{
		ProjectID: d.project, NodeID: nodeID, Name: name, Engine: "postgresql", Version: "17",
		Username: "fixture", DatabaseName: "fixture", Password: "Drill" + randomHex(16),
	}, nil, 201), &db)
	if db.ID == "" {
		t.Fatal("missing ID for new Database")
	}
	path := "/api/v1/databases/" + db.ID
	awaitRecovery(t, name+" running", func() bool {
		lossDecode(t, d.api.request(t, "GET", path, nil, nil, 200), &db)
		if db.State == domain.DatabaseFailed || db.NodeID != nodeID {
			t.Fatalf("Database %s failed or is on the wrong Node", name)
		}
		return db.State == domain.DatabaseRunning
	})
	return db
}

func (d nodeLossDrill) connection(t *testing.T, db httpapi.Database) string {
	t.Helper()
	var conn httpapi.DatabaseConnection
	lossDecode(t, d.api.request(t, "GET", "/api/v1/databases/"+db.ID+"/connection", nil, nil, 200), &conn)
	u, err := url.Parse(conn.URL)
	if err != nil || db.InternalName != db.Name || u.Hostname() != db.InternalName || u.Port() != "5432" {
		t.Fatal("Database Connection URL does not use its expected Internal name and port")
	}
	return conn.URL
}

func (d nodeLossDrill) probe(t *testing.T, n Node, nodeID, name, dbURL string) lossProbe {
	t.Helper()
	id := d.createApp(t, nodeID, name, d.repo, map[string]string{"MARK": name, "DATABASE_URL": dbURL})
	p := lossProbe{node: n, path: "/api/v1/apps/" + id, name: name}
	p.ctr = lossContainer(t, n, d.api.deploy(t, p.path))
	return p
}

type lossProbe struct {
	node            Node
	path, name, ctr string
}

func lossContainer(t *testing.T, n Node, deployment string) string {
	t.Helper()
	id := sh(t, n, "docker ps --no-trunc -q --filter "+shellQuote("label=pantalan.deployment="+deployment))
	if id == "" || strings.Contains(id, "\n") {
		t.Fatal("expected exactly one running container for the Deployment on its App Node")
	}
	return id
}

func (p lossProbe) sql(t *testing.T, sql string) Result {
	t.Helper()
	return p.node.Run(t, Cmd{Timeout: 10 * time.Second, Script: "docker exec -e PGCONNECT_TIMEOUT=2 " + shellQuote(p.ctr) +
		` sh -ec 'exec /busybox timeout 4 psql -XAtqw -v ON_ERROR_STOP=1 "$DATABASE_URL" -c "$1"' sh ` + shellQuote(sql) + " 2>/dev/null"})
}

func (p lossProbe) awaitRow(t *testing.T, want string) {
	t.Helper()
	awaitRecovery(t, p.name+" reads the expected single PostgreSQL row by Internal name", func() bool {
		r := p.sql(t, "SELECT v FROM kept;")
		if r.Code == 0 && strings.TrimSpace(r.Stdout) != want {
			t.Fatalf("%s queried successfully but got the wrong rows", p.name)
		}
		return r.Code == 0
	})
}

func (p lossProbe) awaitHTTP(t *testing.T, target, want string) {
	t.Helper()
	awaitRecovery(t, p.name+" reaches "+target+" by Internal name", func() bool {
		r := p.node.Run(t, Cmd{Timeout: 10 * time.Second, Script: "docker exec " + shellQuote(p.ctr) +
			" /busybox timeout 4 /busybox wget -T 2 -qO- " + shellQuote("http://"+target)})
		return r.Code == 0 && r.Stdout == want+"\n"
	})
}

func (d nodeLossDrill) replaceBuilder(t *testing.T, appNode lossNode, files volumeDrillApp, far lossProbe) {
	t.Helper()
	build := d.add(t, "build")
	makeDrillRepo(t, d.control)
	path := "/api/v1/apps/" + d.createApp(t, appNode.id, "build-proof", "/var/lib/pantalan/drill-app", nil)
	deploy := func(builder lossNode, want string) (string, string) {
		t.Helper()
		name := d.nodeStatus(t, builder.id).Name
		dep := d.api.deploy(t, path)
		log := d.api.request(t, "GET", path+"/deployments/"+dep+"/log", nil, nil, 200)
		if name == "" || !strings.Contains(log, "==> building on the Build Node "+name+" ") ||
			!strings.Contains(log, "==> pulling the image from the Build Node "+name+"'s registry") {
			t.Fatal("proof Deployment lacks the selected Build Node's build and registry pull attribution")
		}
		ctr := lossContainer(t, appNode, dep)
		image := sh(t, appNode, "docker inspect -f '{{.Image}}' "+shellQuote(ctr))
		if !strings.HasPrefix(image, "sha256:") {
			t.Fatal("proof Deployment has no Docker image ID on its App Node")
		}
		far.awaitHTTP(t, "build-proof:8080/", want)
		t.Logf("build-proof: live revision %q verified by Internal name; build and registry pull attributed to %s", want, name)
		return dep, image
	}
	beforeDep, beforeImage := deploy(build, "drill response from a new Deployment")
	identity := lossIdentity(t, appNode, files.container(t))
	monitor := watchLossHTTPS(t, d.cert.route(appNode))
	monitor.awaitSamples(t, "before Build Node loss", 0)
	lost := time.Now()
	fenceVM(t, build.vm)
	awaitRecovery(t, "fenced Build Node reports unreachable", func() bool {
		return d.nodeStatus(t, build.id).Status.Level == httpapi.StatusUnreachable
	})
	unreachable := time.Now()
	d.api.request(t, "DELETE", "/api/v1/nodes/"+build.id, nil, nil, 204)
	d.api.request(t, "GET", "/api/v1/nodes/"+build.id, nil, nil, 404)
	removed := time.Now()
	replacement := d.add(t, "build")
	replacement.assertDistinct(t, build)
	ready := time.Now()
	sh(t, d.control, `runuser -u pantalan -- sh -ec '
		cd /var/lib/pantalan/drill-app
		sed -i "s/drill response from a new Deployment/built-after-loss/" Dockerfile
		git -c user.name=drill -c user.email=drill@example.test commit -qm built-after-loss -- Dockerfile'`)
	afterDep, afterImage := deploy(replacement, "built-after-loss")
	if beforeDep == afterDep || beforeImage == afterImage {
		t.Fatal("replacement builder did not produce a new live Deployment and Docker image")
	}
	assertVMFenced(t, build.vm)
	monitor.awaitSamples(t, "after the replacement build", monitor.snapshot().good)
	if lossIdentity(t, appNode, files.container(t)) != identity {
		t.Fatal("Build Node replacement changed the recovered App's container or start time")
	}
	monitor.assertContinuous(t, "Build Node fencing, removal, replacement and rebuild")
	t.Logf("Build Node loss requested=%s unreachable=%s removed=%s replacement ready=%s (loss to final verification %s)",
		lossStamp(lost), lossStamp(unreachable), lossStamp(removed), lossStamp(ready), time.Since(lost).Round(time.Millisecond))
}

type lossCertificate struct {
	pem  string
	root *x509.CertPool
	leaf [sha256.Size]byte
}

func makeLossCertificate(t *testing.T) lossCertificate {
	t.Helper()
	dir := t.TempDir()
	key, crt := filepath.Join(dir, "domain.key"), filepath.Join(dir, "domain.pem")
	if err := exec.CommandContext(t.Context(), "openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
		"-nodes", "-days", "60", "-subj", "/CN="+addedVolumeDomain, "-addext", "subjectAltName=DNS:"+addedVolumeDomain,
		"-keyout", key, "-out", crt).Run(); err != nil {
		t.Fatalf("generate held Certificate fixture: %v", err)
	}
	cert, err := tls.LoadX509KeyPair(crt, key)
	if err != nil {
		t.Fatal("could not load held Certificate fixture")
	}
	public, err := os.ReadFile(crt)
	if err != nil {
		t.Fatal(err)
	}
	private, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(public) {
		t.Fatal("could not trust the held Certificate fixture")
	}
	return lossCertificate{pem: string(private) + string(public), root: roots, leaf: sha256.Sum256(cert.Certificate[0])}
}

func (c lossCertificate) install(t *testing.T, n Node) {
	t.Helper()
	dir := nodelink.DataDir + "/certs/letsencrypt-staging"
	sh(t, n, "install -d -m 0700 "+dir)
	putRecoveryInput(t, n, dir+"/"+addedVolumeDomain, c.pem)
}

type lossRoute struct {
	client *http.Client
	leaf   [sha256.Size]byte
}

func (c lossCertificate) route(n Node) lossRoute {
	addr := net.JoinHostPort(n.Addr(), "443")
	transport := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: c.root},
		DialContext: func(ctx context.Context, network, requested string) (net.Conn, error) {
			if requested != addedVolumeDomain+":443" {
				return nil, fmt.Errorf("unexpected HTTPS destination %s", requested)
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	return lossRoute{client: &http.Client{
		Transport: transport, Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, leaf: c.leaf}
}

func (r lossRoute) request(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+addedVolumeDomain+"/cgi-bin/data", nil)
	if err != nil {
		return nil, err
	}
	return r.client.Do(req)
}

func (r lossRoute) check(ctx context.Context, want string) error {
	res, err := r.request(ctx)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("HTTPS returned %d", res.StatusCode)
	}
	if sha256.Sum256(res.TLS.PeerCertificates[0].Raw) != r.leaf {
		return fmt.Errorf("HTTPS leaf differs from the original Certificate")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != want {
		return fmt.Errorf("HTTPS returned the wrong Volume contents")
	}
	return nil
}

func (r lossRoute) await(t *testing.T, want string) {
	t.Helper()
	var last error
	t.Cleanup(func() {
		if last != nil {
			t.Logf("last HTTPS probe: %v", last)
		}
	})
	awaitRecovery(t, "trusted HTTPS with original leaf and expected Volume contents", func() bool {
		last = r.check(t.Context(), want)
		return last == nil
	})
}
