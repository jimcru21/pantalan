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

// buildkitImage is the BuildKit the Build Node's builder runs, pinned by
// the digest of its multi-arch index so it moves only with Upgrades.
const buildkitImage = "moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c"

// BuildNode is where builds run once a Build Node is ready: a buildx
// builder of the docker-container driver on the Build Node's Docker,
// which Pantalan serves on the unix socket Socket. BuildKit runs there in
// a container of buildx's, on the image pinned in buildkitImage, and
// keeps its cache while the builder keeps its name; each build loads its
// image into the App Node's Docker.
type BuildNode struct {
	Socket string

	mu   sync.Mutex
	made bool
}

// pinnedContainer is a container Pantalan keeps on the Build Node on an
// image pinned in its code; replace puts it on that image.
type pinnedContainer struct {
	name, image string
	replace     func(ctx context.Context) error
}

// pinned are the Build Node's pinned containers.
func (b *BuildNode) pinned() []pinnedContainer {
	return []pinnedContainer{{name: "buildx_buildkit_" + buildNodeBuilder + "0", image: buildkitImage, replace: b.replaceBuilder}}
}

// Stale says whether one of the Build Node's pinned containers runs an
// image other than its pin. One that doesn't exist yet isn't: it is
// created on its pin.
func (b *BuildNode) Stale(ctx context.Context) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.make(ctx); err != nil {
		return false, err
	}
	for _, c := range b.pinned() {
		if stale, err := c.stale(ctx); err != nil || stale {
			return stale, err
		}
	}
	return false, nil
}

// Replace puts each of the Build Node's pinned containers that runs
// another image than its pin on its pin, keeping its state. Nothing may
// build on the Build Node meanwhile.
func (b *BuildNode) Replace(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.make(ctx); err != nil {
		return err
	}
	for _, c := range b.pinned() {
		stale, err := c.stale(ctx)
		if err == nil && stale {
			err = c.replace(ctx)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c pinnedContainer) stale(ctx context.Context) (bool, error) {
	out, err := dockerCLI(ctx, "--context", buildNodeContext, "container", "inspect", "--format", "{{.Config.Image}}", c.name)
	if err != nil {
		if strings.Contains(err.Error(), "No such container") {
			return false, nil
		}
		return false, err
	}
	return out != c.image, nil
}

// replaceBuilder removes the builder, keeping BuildKit's state volume,
// and creates it again: its next build starts BuildKit on the pinned
// image, with the cache it had.
func (b *BuildNode) replaceBuilder(ctx context.Context) error {
	if _, err := dockerCLI(ctx, "buildx", "rm", "--keep-state", buildNodeBuilder); err != nil {
		return err
	}
	return createBuilder(ctx)
}

// env is the environment a build on the Build Node runs docker with.
func (b *BuildNode) env(ctx context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.make(ctx); err != nil {
		return nil, err
	}
	return append(os.Environ(), "BUILDX_BUILDER="+buildNodeBuilder), nil
}

// make points the builder at Socket, the first time in a run of
// Pantalan; b.mu is held.
func (b *BuildNode) make(ctx context.Context) error {
	if b.made {
		return nil
	}
	host := "host=unix://" + b.Socket
	if _, err := dockerCLI(ctx, "context", "update", buildNodeContext, "--docker", host); err != nil {
		if _, err := dockerCLI(ctx, "context", "create", buildNodeContext, "--docker", host); err != nil {
			return err
		}
	}
	if err := createBuilder(ctx); err != nil {
		return err
	}
	b.made = true
	return nil
}

// createBuilder creates the builder on the pinned BuildKit. With --node,
// a builder that exists is updated, not refused.
func createBuilder(ctx context.Context) error {
	_, err := dockerCLI(ctx, "buildx", "create", "--name", buildNodeBuilder, "--node", buildNodeBuilder+"0", "--driver", "docker-container", "--driver-opt", "image="+buildkitImage, buildNodeContext)
	return err
}

// dockerCLI runs docker with args and returns its output, trimmed.
func dockerCLI(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
