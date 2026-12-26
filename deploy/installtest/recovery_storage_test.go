//go:build installtest

package installtest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const recoveryBucket = "installation-drill"

// Garage stores the artifact outside both installations. The bridge-only TLS
// listener is also a witness for any S3 requests made by the restored service.
func recoveryStorage(t *testing.T, nodes ...Node) (config map[string]string, reader *s3.Client, requests *atomic.Int64) {
	t.Helper()
	return recoveryStorageWithFault(t, nil, nodes...)
}

func recoveryStorageWithFault(t *testing.T, fault func(http.ResponseWriter, *http.Request) bool, nodes ...Node) (config map[string]string, reader *s3.Client, requests *atomic.Int64) {
	t.Helper()
	const image = "dxflrs/garage:v2.6.0@sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013"
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	conf := filepath.Join(dir, "garage.toml")
	if err := os.WriteFile(conf, []byte(fmt.Sprintf(`metadata_dir = "/tmp/meta"
data_dir = "/tmp/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "127.0.0.1:3901"
rpc_public_addr = "127.0.0.1:3901"
rpc_secret = "%s"
[s3_api]
s3_region = "garage"
api_bind_addr = "0.0.0.0:3900"
`, randomHex(32))), 0600); err != nil {
		t.Fatal(err)
	}
	name := "pantalan-recovery-s3-" + randomHex(4)
	key, secret := "GK"+randomHex(16), randomHex(32)
	if _, err := docker(ctx, nil, "run", "--detach", "--name", name,
		"--mount", "type=bind,src="+conf+",dst=/etc/garage.toml,readonly",
		"--env", "GARAGE_DEFAULT_ACCESS_KEY="+key, "--env", "GARAGE_DEFAULT_SECRET_KEY="+secret,
		"--env", "GARAGE_DEFAULT_BUCKET="+recoveryBucket, image, "/garage", "server", "--single-node", "--default-bucket"); err != nil {
		t.Fatal("could not start the disposable Garage S3 container (check Docker/image access)")
	}
	t.Cleanup(func() { _, _ = docker(context.Background(), nil, "rm", "-fv", name) })
	garage := func(args ...string) error {
		_, err := docker(ctx, nil, append([]string{"exec", name, "/garage"}, args...)...)
		return err
	}
	awaitRecovery(t, "Garage bucket initialization", func() bool { return garage("bucket", "info", recoveryBucket) == nil })
	readKey, readSecret := "GK"+randomHex(16), randomHex(32)
	if garage("key", "import", "--yes", "-n", "recovery-reader", readKey, readSecret) != nil ||
		garage("bucket", "allow", "--read", recoveryBucket, "--key", "recovery-reader") != nil {
		t.Fatal("could not provision independent read-only access to the recovery bucket")
	}
	ip, err := docker(ctx, nil, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)
	if err != nil {
		t.Fatal(err)
	}
	gateway := substrate.HostAddr()
	crt, private := filepath.Join(dir, "s3.crt"), filepath.Join(dir, "s3.key")
	if _, err := run(ctx, dir, nil, "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
		"-subj", "/CN=pantalan-recovery-fixture", "-addext", "subjectAltName=IP:"+gateway, "-keyout", private, "-out", crt); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(crt, private)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(crt)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		putRecoveryInput(t, node, "/usr/local/share/ca-certificates/pantalan-recovery-fixture.crt", string(ca))
		sh(t, node, "update-ca-certificates >/dev/null")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(gateway, "0"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: net.JoinHostPort(strings.TrimSpace(ip), "3900")})
	requests = new(atomic.Int64)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if fault != nil && fault(w, r) {
			return
		}
		proxy.ServeHTTP(w, r)
	})}
	go srv.ServeTLS(ln, "", "")
	t.Cleanup(func() { _ = srv.Close() })
	endpoint := "https://" + ln.Addr().String()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	client := s3.New(s3.Options{
		Region: "garage", BaseEndpoint: aws.String(endpoint), UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(readKey, readSecret, ""),
		HTTPClient:  &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}},
	})
	return map[string]string{"provider": "custom", "endpoint": endpoint, "region": "garage", "bucket": recoveryBucket, "access_key": key, "secret_key": secret}, client, requests
}

func retrieveRecoveryArtifact(t *testing.T, reader *s3.Client, key string) []byte {
	t.Helper()
	obj, err := reader.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(recoveryBucket), Key: aws.String(key)})
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Body.Close()
	data, err := io.ReadAll(obj.Body)
	if err != nil || len(data) == 0 {
		t.Fatalf("read off-Node object: %d bytes, %v", len(data), err)
	}
	return data
}
