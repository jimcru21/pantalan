package firewall

import (
	"context"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// dockerTimeout is how long the Node's Docker may take to list its
// containers: a hung one mustn't keep the rules from showing.
const dockerTimeout = 10 * time.Second

// Docker reports the running daemon's backend and wildcard bindings; it
// can know the backend even if listing containers fails.
type Docker interface {
	FirewallInfo(ctx context.Context) (backend string, containers []domain.PublishedContainer, err error)
}

func (f *Firewall) docker(ctx context.Context) (string, []domain.PublishedContainer, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerTimeout)
	defer cancel()
	return f.Docker.FirewallInfo(ctx)
}
