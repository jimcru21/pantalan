package build

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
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

// zotImage is the registry builds on the Build Node push to (ADR 0019),
// pinned like BuildKit by the digest of its multi-arch index.
const zotImage = "ghcr.io/project-zot/zot:v2.1.24@sha256:d8e106547699efc16c0267d7ff29efd7b17d93ecfc8c3b4d76437c2a690d9030"

// Registry is where the Build Node's registry listens, on its loopback
// only, with no auth: Pantalan relays it through the Node agent's link.
const Registry = "127.0.0.1:5000"

const registryContainer = "pantalan-registry"

// zotConfig turns GC on and deletes every tag 24 hours after its push:
// an image is only kept until the App Node has pulled it. A keepTags
// rule with no patterns matches every tag, and a tag it doesn't keep is
// deleted at zot's next GC run (gcInterval, an hour by default);
// retention's delay applies only to untagged manifests and referrers,
// and the blobs they leave go gcDelay (an hour) after. Checked against
// zot v2.1.24's pkg/retention and pkg/cli/server.
const zotConfig = `{
	"distSpecVersion": "1.1.1",
	"storage": {
		"rootDirectory": "/var/lib/registry",
		"gc": true,
		"retention": {"policies": [{"repositories": ["**"], "keepTags": [{"pushedWithin": "24h"}]}]}
	},
	"http": {"address": "127.0.0.1", "port": "5000"},
	"log": {"level": "info"}
}
`

// BuildNode is where builds run once a Build Node is ready: a buildx
// builder of the docker-container driver on the Build Node's Docker,
// which Pantalan serves on the unix socket Socket. BuildKit runs there in
// a container of buildx's, on the image pinned in buildkitImage and the
// Build Node's network, and keeps its cache while the builder keeps its
// name; each build hands its image over as output says.
type BuildNode struct {
	Socket string

	mu   sync.Mutex
	made bool
}

// pinnedContainer is a container Pantalan keeps on the Build Node on an
// image pinned in its code; replace puts it on that image. A lazy one
// is created by its first use, so isn't stale while it doesn't exist.
type pinnedContainer struct {
	name, image string
	lazy        bool
	replace     func(ctx context.Context) error
}

// pinned are the Build Node's pinned containers.
func (b *BuildNode) pinned() []pinnedContainer {
	return []pinnedContainer{
		{name: "buildx_buildkit_" + buildNodeBuilder + "0", image: buildkitImage, lazy: true, replace: b.replaceBuilder},
		{name: registryContainer, image: zotImage, replace: replaceRegistry},
	}
}

// Stale says whether one of the Build Node's pinned containers runs an
// image other than its pin, or, but for BuildKit's, which buildx creates
// on its pin, doesn't exist.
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
		if noSuchContainer(err) {
			return !c.lazy, nil
		}
		return false, err
	}
	return !onPin(out, c.image), nil
}

// onPin says whether image, as Docker reports a container's, is pin: the
// same digest, however the name is written (docker.io/ before it, or no
// tag).
func onPin(image, pin string) bool {
	_, digest, _ := strings.Cut(pin, "@")
	return strings.HasSuffix(image, "@"+digest)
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

// replaceRegistry creates zot's container afresh on its pin, keeping
// its storage volume, and starts it.
func replaceRegistry(ctx context.Context) error {
	on := []string{"--context", buildNodeContext, "container"}
	if _, err := dockerCLI(ctx, append(on, "rm", "--force", registryContainer)...); err != nil && !noSuchContainer(err) {
		return err
	}
	if _, err := dockerCLI(ctx, append(on, "create", "--name", registryContainer, "--restart", "unless-stopped", "--network", "host", "--volume", registryContainer+":/var/lib/registry", zotImage)...); err != nil {
		return err
	}
	// zot's image has no shell, so its config is copied in.
	dir, err := os.MkdirTemp("", "pantalan-registry-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte(zotConfig), 0o644); err != nil {
		return err
	}
	if _, err := dockerCLI(ctx, append(on, "cp", config, registryContainer+":/etc/zot/config.json")...); err != nil {
		return err
	}
	_, err = dockerCLI(ctx, append(on, "start", registryContainer)...)
	return err
}

func noSuchContainer(err error) bool { return strings.Contains(err.Error(), "No such container") }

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

// createBuilder creates the builder on the pinned BuildKit, on the
// Build Node's network so it reaches the registry on its loopback. With
// --node, a builder that exists is updated, not refused.
func createBuilder(ctx context.Context) error {
	_, err := dockerCLI(ctx, "buildx", "create", "--name", buildNodeBuilder, "--node", buildNodeBuilder+"0", "--driver", "docker-container",
		"--driver-opt", "image="+buildkitImage, "--driver-opt", "network=host", buildNodeContext)
	return err
}

// output are the arguments that hand over the image of a build on the
// Build Node: pushed, over plain HTTP, to the registry image is named in
// (ADR 0019), or, naming none as the setup's test build does, loaded
// into the App Node's Docker (#282).
func output(image string) []string {
	if domain.ImageRegistry(image) != "" {
		return []string{"--output", "type=registry,registry.insecure=true"}
	}
	return []string{"--load"}
}

// streamBuild runs build with its output to logs. When BuildKit says the
// push to the registry failed, the error says it was the push.
// shortcut: spots the push by "failed to push" in the last 4 KiB of buildx's output, as buildx gives no sturdier signal (its exit code is 1 for any failure); switch to --metadata-file or BuildKit's progress JSON if buildx rewords it.
func streamBuild(build *exec.Cmd, logs io.Writer) error {
	var tail lastBytes
	err := execx.Stream(build, io.MultiWriter(logs, &tail))
	if err != nil && bytes.Contains(tail, []byte("failed to push")) {
		return fmt.Errorf("push the image to the Build Node's registry: %w", err)
	}
	return err
}

// lastBytes keeps the last 4 KiB written to it, where BuildKit's error is.
type lastBytes []byte

func (t *lastBytes) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if len(*t) > 4096 {
		*t = (*t)[len(*t)-4096:]
	}
	return len(p), nil
}

// dockerCLI runs docker with args and returns its output, trimmed.
func dockerCLI(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
