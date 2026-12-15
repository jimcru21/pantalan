package httpapi_test

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// fakeCloudflare is Cloudflare's API: the tokens it knows, each with what
// it sees and lacks, and the zones' DNS records, whatever token asks.
type fakeCloudflare struct {
	mu      sync.Mutex
	tokens  map[string]domain.CloudflareConnection
	failure string // non-empty: every call fails with it
	records []fakeRecord
	lastID  int
}

func newFakeCloudflare() *fakeCloudflare {
	return &fakeCloudflare{tokens: map[string]domain.CloudflareConnection{}}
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

func (c *fakeCloudflare) Records(_ context.Context, _, zoneID, hostname string) ([]service.CloudflareRecord, error) {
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

func (c *fakeCloudflare) DeleteRecord(_ context.Context, _, zoneID, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != "" {
		return fmt.Errorf("%w: %s", service.ErrCloudflare, c.failure)
	}
	c.records = slices.DeleteFunc(c.records, func(r fakeRecord) bool { return r.Zone == zoneID && r.ID == id })
	return nil
}
