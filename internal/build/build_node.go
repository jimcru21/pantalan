package build

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// The Docker context on the Build Node's socket, and the buildx builder
// on it. They are named apart: buildx lists every Docker context as a
// builder of the same name, which builds in the Build Node's own Docker
// and leaves the image there (#282).
const (
	buildNodeContext = "pantalan-build-node-docker"
	buildNodeBuilder = "pantalan-build-node"
)

// BuildNode is where builds run once a Build Node is ready: a buildx
// builder of the docker-container driver on the Build Node's Docker,
// which Pantalan serves on the unix socket Socket. BuildKit runs there in
// a container of buildx's, and keeps its cache while the builder keeps
// its name; each build loads its image into the App Node's Docker.
type BuildNode struct {
	Socket string

	mu   sync.Mutex
	made bool
}

// env is the environment a build on the Build Node runs docker with.
// The first one of a run of Pantalan points the builder at Socket.
func (b *BuildNode) env(ctx context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.made {
		host := "host=unix://" + b.Socket
		if dockerCLI(ctx, "context", "update", buildNodeContext, "--docker", host) != nil {
			if err := dockerCLI(ctx, "context", "create", buildNodeContext, "--docker", host); err != nil {
				return nil, err
			}
		}
		// With --node, a builder that exists is updated, not refused.
		if err := dockerCLI(ctx, "buildx", "create", "--name", buildNodeBuilder, "--node", buildNodeBuilder+"0", "--driver", "docker-container", buildNodeContext); err != nil {
			return nil, err
		}
		b.made = true
	}
	return append(os.Environ(), "BUILDX_BUILDER="+buildNodeBuilder), nil
}

func dockerCLI(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
