package firewall

import (
	"context"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// dockerTimeout is how long the Node's Docker may take to list its
// containers: a hung one mustn't keep the rules from showing.
const dockerTimeout = 10 * time.Second

// Docker reports the running daemon's backend and non-loopback bindings.
type Docker interface {
	FirewallInfo(ctx context.Context) (backend string, containers []domain.PublishedContainer, err error)
}

func (f *Firewall) ChangeDockerProtection(ctx context.Context, req domain.DockerProtectionChange) error {
	if f.PublishedProtection == nil {
		return fmt.Errorf("%w: Docker published port protection is unavailable on this Node", domain.ErrConflict)
	}
	return f.PublishedProtection.Change(ctx, req)
}

func (f *Firewall) docker(ctx context.Context) (string, []domain.PublishedContainer, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerTimeout)
	defer cancel()
	return f.Docker.FirewallInfo(ctx)
}
