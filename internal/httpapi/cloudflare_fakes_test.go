package httpapi_test

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// fakeCloudflare is Cloudflare's API: the tokens it knows, each with what
// it sees and lacks, the zones' DNS records, and the Origin CA
// certificates it signed and revoked, whatever token asks.
type fakeCloudflare struct {
	mu            sync.Mutex
	tokens        map[string]domain.CloudflareConnection
	failure       string // non-empty: every call fails with it
	failWriteHost string
	records       []fakeRecord
	lastID        int
	now           func() time.Time // when it signs
	// signed are the hostnames of the Origin CA certificates signed, the
	// nth with serial n+1; revoked, the serials revoked.
	signed, revoked []string
	// sslModes are the zones' SSL modes by zone ID; strict when unset.
	sslModes map[string]string
	// sslWrites are the SSL modes written, as "zone=mode", oldest first;
	// sslWriteFailure, when not empty, fails each write with it.
	sslWrites       []string
	sslWriteFailure string
	// sslWritesTried counts every SSL mode write, failed or not.
	sslWritesTried int
	// stuck, while not nil, has the calls named in stuckCalls wait until
	// it is closed (stick); asked is how many have since it was set.
	stuck      chan struct{}
	stuckCalls []string
	asked      int
}

// stick has the calls named, such as "Records", wait until release or
// until their context ends, as when Cloudflare is slow to answer.
func (c *fakeCloudflare) stick(calls ...string) (release func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stuck := make(chan struct{})
	c.stuck, c.stuckCalls, c.asked = stuck, calls, 0
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.stuck == stuck {
			close(stuck)
			c.stuck = nil
		}
	}
}

// answering waits while call is stuck, until it is released or ctx ends.
func (c *fakeCloudflare) answering(ctx context.Context, call string) error {
	c.mu.Lock()
	stuck := c.stuck
	if stuck == nil || !slices.Contains(c.stuckCalls, call) {
		c.mu.Unlock()
		return nil
	}
	c.asked++
	c.mu.Unlock()
	select {
	case <-stuck:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// timesAsked is how many stuck calls have waited since stick.
func (c *fakeCloudflare) timesAsked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

// waitAsked waits up to 5s until a stuck call waits for its release.
func (c *fakeCloudflare) waitAsked(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		asked := c.asked
		c.mu.Unlock()
		if asked > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing asked Cloudflare within 5s")
		}
	}
}

func newFakeCloudflare() *fakeCloudflare {
	return &fakeCloudflare{tokens: map[string]domain.CloudflareConnection{}, sslModes: map[string]string{}}
}

// token makes token known, seeing and lacking what conn says.
func (c *fakeCloudflare) token(token string, conn domain.CloudflareConnection) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokens[token] = conn
}

func (c *fakeCloudflare) fail(failure string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failure = failure
}

func (c *fakeCloudflare) CheckToken(_ context.Context, token string) (domain.CloudflareConnection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return domain.CloudflareConnection{}, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	conn, ok := c.tokens[token]
	if !ok {
		return domain.CloudflareConnection{}, domain.InvalidField("token", "Cloudflare refused the token: Invalid access token")
	}
	conn.Token = token
	return conn, nil
}

// fakeRecord is a DNS record in one of fakeCloudflare's zones; Managed
// is true when it carries Pantalan's marker.
type fakeRecord struct {
	Zone, ID, Type, Name, Content string
	TTL, Priority                 int
	Proxied, Managed              bool
}

// record puts r in its zone, as if the Admin made it in Cloudflare.
func (c *fakeCloudflare) record(r fakeRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r)
}

// recordsNow are every zone's records, oldest first.
func (c *fakeCloudflare) recordsNow() []fakeRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.records)
}

func (c *fakeCloudflare) Records(ctx context.Context, _, zoneID, hostname string) ([]service.CloudflareRecord, error) {
	if err := c.answering(ctx, "Records"); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return nil, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	var out []service.CloudflareRecord
	for _, r := range c.records {
		if r.Zone == zoneID && r.Name == hostname {
			out = append(out, service.CloudflareRecord{ID: r.ID, Type: r.Type, Content: r.Content, Proxied: r.Proxied, Managed: r.Managed})
		}
	}
	return out, nil
}

func (c *fakeCloudflare) WriteRecord(_ context.Context, _, zoneID, id, hostname, ip string, proxied bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failWriteHost == hostname {
		return fmt.Errorf("%w: DNS write unavailable", service.ErrCloudflare)
	}
	if c.failure != "" {
		return fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	r := fakeRecord{Zone: zoneID, ID: id, Type: "A", Name: hostname, Content: ip, Proxied: proxied, Managed: true}
	if id == "" {
		c.lastID++
		r.ID = fmt.Sprintf("rec%d", c.lastID)
		c.records = append(c.records, r)
		return nil
	}
	i := slices.IndexFunc(c.records, func(r fakeRecord) bool { return r.Zone == zoneID && r.ID == id })
	if i < 0 {
		return fmt.Errorf("%w: PUT record %s: 404 Record not found", service.ErrCloudflare, id)
	}
	c.records[i] = r
	return nil
}

func (c *fakeCloudflare) SignOriginCertificate(ctx context.Context, _, hostname string, csr []byte) ([]byte, error) {
	if err := c.answering(ctx, "SignOriginCertificate"); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return nil, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	block, _ := pem.Decode(csr)
	if block == nil {
		return nil, fmt.Errorf("%w: POST /certificates: 400 not a CSR", service.ErrCloudflare)
	}
	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	c.signed = append(c.signed, hostname)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(int64(len(c.signed))), DNSNames: []string{hostname},
		NotBefore: c.now(), NotAfter: c.now().AddDate(0, 0, 5475)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, req.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

func (c *fakeCloudflare) RevokeOriginCertificate(_ context.Context, _, serial string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	c.revoked = append(c.revoked, serial)
	return nil
}

// originCertificates are the hostnames of the Origin CA certificates
// signed, oldest first, and the serials of those revoked.
func (c *fakeCloudflare) originCertificates() (signed, revoked []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.signed), slices.Clone(c.revoked)
}

func (c *fakeCloudflare) DeleteRecord(_ context.Context, _, zoneID, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	c.records = slices.DeleteFunc(c.records, func(r fakeRecord) bool { return r.Zone == zoneID && r.ID == id })
	return nil
}

func (r fakeRecord) zoneRecord() domain.ZoneRecord {
	return domain.ZoneRecord{ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Proxied: r.Proxied, Kept: r.Managed}
}

func (c *fakeCloudflare) ZoneRecords(_ context.Context, _, zoneID string) ([]domain.ZoneRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return nil, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	out := []domain.ZoneRecord{}
	for _, r := range c.records {
		if r.Zone == zoneID {
			out = append(out, r.zoneRecord())
		}
	}
	return out, nil
}

func (c *fakeCloudflare) ZoneRecord(_ context.Context, _, zoneID, id string) (domain.ZoneRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.records, func(r fakeRecord) bool { return r.Zone == zoneID && r.ID == id })
	if i < 0 {
		return domain.ZoneRecord{}, fmt.Errorf("record %s: %w", id, domain.ErrNotFound)
	}
	return c.records[i].zoneRecord(), nil
}

func (c *fakeCloudflare) CreateZoneRecord(_ context.Context, _, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return domain.ZoneRecord{}, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	c.lastID++
	made := fakeRecord{Zone: zoneID, ID: fmt.Sprintf("rec%d", c.lastID), Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Proxied: r.Proxied}
	c.records = append(c.records, made)
	return made.zoneRecord(), nil
}

func (c *fakeCloudflare) UpdateZoneRecord(_ context.Context, _, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return domain.ZoneRecord{}, fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	i := slices.IndexFunc(c.records, func(f fakeRecord) bool { return f.Zone == zoneID && f.ID == r.ID })
	if i < 0 {
		return domain.ZoneRecord{}, fmt.Errorf("%w: PATCH record %s: 404 Record not found", service.ErrCloudflare, r.ID)
	}
	// Only a Kept record carries the marker, and the update takes it off.
	c.records[i] = fakeRecord{Zone: zoneID, ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Proxied: r.Proxied}
	return c.records[i].zoneRecord(), nil
}

// forgetRecords empties every zone, as if the Admin deleted every record
// in Cloudflare.
func (c *fakeCloudflare) forgetRecords() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = nil
}

// setSSLMode sets zone's SSL mode, as if the Admin did in Cloudflare.
func (c *fakeCloudflare) setSSLMode(zone, mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sslModes[zone] = mode
}

// sslModeNow is zone's SSL mode, strict unless set.
func (c *fakeCloudflare) sslModeNow(zone string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cmp.Or(c.sslModes[zone], "strict")
}

func (c *fakeCloudflare) SSLMode(_ context.Context, _, zoneID string) (domain.CloudflareSSLMode, error) {
	c.mu.Lock()
	failure := c.failure
	c.mu.Unlock()
	if failure != "" {
		return "", fmt.Errorf("%w: %s", service.ErrCloudflare, failure)
	}
	return domain.CloudflareSSLMode(c.sslModeNow(zoneID)), nil
}

func (c *fakeCloudflare) SetSSLMode(ctx context.Context, _, zoneID string, mode domain.CloudflareSSLMode) error {
	if err := c.answering(ctx, "SetSSLMode"); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sslWritesTried++
	if failure := cmp.Or(c.failure, c.sslWriteFailure); failure != "" {
		return fmt.Errorf("%w: %s", service.ErrCloudflare, failure)
	}
	c.sslWrites = append(c.sslWrites, zoneID+"="+string(mode))
	c.sslModes[zoneID] = string(mode)
	return nil
}

// failSSLWrites fails every SSL mode write with failure, and no other
// call.
func (c *fakeCloudflare) failSSLWrites(failure string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sslWriteFailure = failure
}

// sslModeWrites are the SSL modes written so far, as "zone=mode".
func (c *fakeCloudflare) sslModeWrites() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sslWrites)
}
