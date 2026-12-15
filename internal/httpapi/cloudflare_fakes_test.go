package httpapi_test

import (
	"context"
	"fmt"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// fakeCloudflare is Cloudflare's API: the tokens it knows, each with what
// it sees and lacks.
type fakeCloudflare struct {
	mu      sync.Mutex
	tokens  map[string]domain.CloudflareConnection
	failure string // non-empty: every call fails with it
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
