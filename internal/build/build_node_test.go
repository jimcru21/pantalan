package build

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/service"
)

// A build on the Build Node runs the same commands through a buildx
// builder on the Build Node's Docker, which Pantalan serves on a unix
// socket, and pushes its image to the Build Node's registry, which
// Pantalan's Node pulls it from (ADR 0019).

const buildNodeSocket = "/var/lib/pantalan/build-node/docker.sock"

// pointsAtTheBuildNode is how the first build on the Build Node makes
// its builder: a Docker context on the socket, and a docker-container
// builder named apart from it, whose builds land on the App Node.
var pointsAtTheBuildNode = []string{
	"BUILDX_BUILDER= context update pantalan-build-node-docker --docker host=unix://" + buildNodeSocket,
	createsTheBuilder,
}

// createsTheBuilder makes the Build Node's builder on the BuildKit image
// pinned in Pantalan's code, so it moves only with Upgrades, on the
// Build Node's network, where its registry listens on the loopback.
const createsTheBuilder = "BUILDX_BUILDER= buildx create --name pantalan-build-node --node pantalan-build-node0 --driver docker-container --driver-opt image=" + buildkitImage + " --driver-opt network=host pantalan-build-node-docker"

// readsTheBuildersImage asks the Build Node's Docker which image
// BuildKit's container runs.
const readsTheBuildersImage = "BUILDX_BUILDER= --context pantalan-build-node-docker container inspect --format {{.Config.Image}} buildx_buildkit_pantalan-build-node0"

// readsTheRegistrysImage asks the Build Node's Docker which image the
// registry's container runs.
const readsTheRegistrysImage = "BUILDX_BUILDER= --context pantalan-build-node-docker container inspect --format {{.Config.Image}} pantalan-registry"

// createsTheRegistry runs zot on its pin with its config, on the Build
// Node's loopback only, its storage in a named volume (ADR 0019).
var createsTheRegistry = []string{
	"BUILDX_BUILDER= --context pantalan-build-node-docker container rm --force pantalan-registry",
	"BUILDX_BUILDER= --context pantalan-build-node-docker container create --name pantalan-registry --restart unless-stopped --network host --volume pantalan-registry:/var/lib/registry " + zotImage,
	"BUILDX_BUILDER= --context pantalan-build-node-docker container cp <config> pantalan-registry:/etc/zot/config.json",
	"BUILDX_BUILDER= --context pantalan-build-node-docker container start pantalan-registry",
}

func TestTheRegistryIsPinnedByDigest(t *testing.T) {
	if !strings.HasPrefix(zotImage, "ghcr.io/project-zot/zot:v") || !strings.Contains(zotImage, "@sha256:") {
		t.Errorf("zotImage = %q, want zot at a version, pinned by digest", zotImage)
	}
}

func TestARegistryMissingOrOnAnotherImageIsCreatedOnItsPinWithItsConfig(t *testing.T) {
	for desc, image := range map[string]string{"missing": "", "on another image": "ghcr.io/project-zot/zot:v2.1.0"} {
		t.Run(desc, func(t *testing.T) {
			dir := fakeTools(t, "dev")
			t.Setenv("FAKE_CONTAINER_IMAGE", buildkitImage)
			t.Setenv("FAKE_REGISTRY_IMAGE", image)
			b := &BuildNode{Socket: buildNodeSocket}

			stale, err := b.Stale(t.Context())
			if err != nil || !stale {
				t.Fatalf("Stale = %v, %v; want true: the registry isn't on its pin", stale, err)
			}
			if err := b.Replace(t.Context()); err != nil {
				t.Fatalf("Replace: %v", err)
			}

			want := append(slices.Clone(pointsAtTheBuildNode), readsTheBuildersImage, readsTheRegistrysImage, readsTheBuildersImage, readsTheRegistrysImage)
			want = append(want, createsTheRegistry...)
			got := lines(t, filepath.Join(dir, "docker.calls"))
			for i, c := range got {
				got[i] = regexp.MustCompile(` cp \S+ `).ReplaceAllString(c, " cp <config> ")
			}
			if !slices.Equal(got, want) {
				t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
			}
			var config struct {
				Storage struct {
					RootDirectory string
					GC            bool
					Retention     struct {
						Policies []struct {
							Repositories []string
							KeepTags     []struct{ PushedWithin string }
						}
					}
				}
				HTTP struct{ Address, Port string }
			}
			b2, err := os.ReadFile(filepath.Join(dir, "registry.config"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b2, &config); err != nil {
				t.Fatalf("the registry's config %s: %v", b2, err)
			}
			p := config.Storage.Retention.Policies
			if config.Storage.RootDirectory != "/var/lib/registry" || !config.Storage.GC || len(p) != 1 || !slices.Equal(p[0].Repositories, []string{"**"}) ||
				len(p[0].KeepTags) != 1 || p[0].KeepTags[0].PushedWithin != "24h" || config.HTTP.Address != "127.0.0.1" || config.HTTP.Port != "5000" {
				t.Errorf("the registry's config = %s, want its volume, GC on, every tag kept 24h after its push, on 127.0.0.1:5000", b2)
			}
		})
	}
}

func TestBuildKitIsPinnedByDigest(t *testing.T) {
	if !strings.HasPrefix(buildkitImage, "moby/buildkit:v") || !strings.Contains(buildkitImage, "@sha256:") {
		t.Errorf("buildkitImage = %q, want moby/buildkit at a version, pinned by digest", buildkitImage)
	}
}

func TestABuilderOnAnotherBuildKitImageIsReplacedKeepingItsState(t *testing.T) {
	dir := fakeTools(t, "dev")
	t.Setenv("FAKE_CONTAINER_IMAGE", "moby/buildkit:buildx-stable-1")
	t.Setenv("FAKE_REGISTRY_IMAGE", zotImage)
	b := &BuildNode{Socket: buildNodeSocket}

	stale, err := b.Stale(t.Context())
	if err != nil || !stale {
		t.Fatalf("Stale = %v, %v; want true: BuildKit runs another image than its pin", stale, err)
	}
	if err := b.Replace(t.Context()); err != nil {
		t.Fatalf("Replace: %v", err)
	}

	want := append(slices.Clone(pointsAtTheBuildNode), readsTheBuildersImage, readsTheBuildersImage,
		"BUILDX_BUILDER= buildx rm --keep-state pantalan-build-node", createsTheBuilder, readsTheRegistrysImage)
	if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
		t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
	}
}

func TestABuilderOnThePinnedImageOrNotYetRunningIsLeftAlone(t *testing.T) {
	for desc, image := range map[string]string{
		"on the pinned image":                      buildkitImage,
		"on the pinned image, named in full":       "docker.io/" + buildkitImage,
		"on the pinned image, named by its digest": "moby/buildkit@" + strings.SplitN(buildkitImage, "@", 2)[1],
		"not yet running":                          "",
	} {
		t.Run(desc, func(t *testing.T) {
			dir := fakeTools(t, "dev")
			t.Setenv("FAKE_CONTAINER_IMAGE", image)
			t.Setenv("FAKE_REGISTRY_IMAGE", zotImage)
			b := &BuildNode{Socket: buildNodeSocket}

			stale, err := b.Stale(t.Context())
			if err != nil || stale {
				t.Fatalf("Stale = %v, %v; want false", stale, err)
			}
			if err := b.Replace(t.Context()); err != nil {
				t.Fatalf("Replace: %v", err)
			}

			want := append(slices.Clone(pointsAtTheBuildNode), readsTheBuildersImage, readsTheRegistrysImage, readsTheBuildersImage, readsTheRegistrysImage)
			if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
				t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// pushes is how a build on the Build Node hands its image over: pushed
// to the registry its name is in, over plain HTTP, never loaded.
const pushes = "--output type=registry,registry.insecure=true"

func TestBuildCacheBypassFlagsOnAppAndBuildNodes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		builder service.Builder
		command string
		onNode  bool
	}{
		{"Dockerfile on App Node", Dockerfile{}, "build ", false},
		{"Dockerfile on Build Node", Dockerfile{On: &BuildNode{Socket: buildNodeSocket}}, "build ", true},
		{"Railpack on App Node", Railpack{}, "buildx build ", false},
		{"Railpack on Build Node", Railpack{On: &BuildNode{Socket: buildNodeSocket}}, "buildx build ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeTools(t, "0.46.0")
			src := t.TempDir()
			if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			image := "pantalan/app:1"
			prefix := "BUILDX_BUILDER= "
			var wantSetup []string
			if tc.onNode {
				image = Registry + "/" + image
				prefix = "BUILDX_BUILDER=pantalan-build-node "
				wantSetup = pointsAtTheBuildNode
			}
			if err := tc.builder.Build(t.Context(), service.BuildRequest{
				AppID: "app", Dir: src, Image: image, Logs: &bytes.Buffer{}, NoCache: true,
			}); err != nil {
				t.Fatalf("Build: %v", err)
			}
			calls := lines(t, filepath.Join(dir, "docker.calls"))
			if len(calls) != len(wantSetup)+1 || !slices.Equal(calls[:len(wantSetup)], wantSetup) {
				t.Fatalf("docker calls = %q, want only expected setup and one build", calls)
			}
			args := lines(t, filepath.Join(dir, "docker.args"))
			if !strings.HasPrefix(calls[len(wantSetup)], prefix+tc.command) ||
				!slices.Contains(args, "--no-cache") || slices.Contains(args, "--pull") {
				t.Errorf("docker calls = %q, want --no-cache and no --pull on the build command", calls)
			}
		})
	}
}

func TestDockerfileBuildsOnTheBuildNodePushTheirImageToItsRegistryThroughItsBuilder(t *testing.T) {
	dir := fakeTools(t, "dev")
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := Dockerfile{On: &BuildNode{Socket: buildNodeSocket}}

	for _, image := range []string{Registry + "/pantalan/app:1", Registry + "/pantalan/app:2"} {
		if err := b.Build(t.Context(), service.BuildRequest{Dir: src, Image: image, Logs: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Build %s: %v", image, err)
		}
	}

	want := append(slices.Clone(pointsAtTheBuildNode),
		"BUILDX_BUILDER=pantalan-build-node build --file "+src+"/Dockerfile --build-arg PANTALAN_ENV_HASH="+sha256Empty+" --tag "+Registry+"/pantalan/app:1 "+pushes+" "+src,
		"BUILDX_BUILDER=pantalan-build-node build --file "+src+"/Dockerfile --build-arg PANTALAN_ENV_HASH="+sha256Empty+" --tag "+Registry+"/pantalan/app:2 "+pushes+" "+src)
	if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
		t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
	}
}

// The setup's test build names no registry: its image is loaded into the
// App Node's Docker, as before the registry.
func TestTheSetupsTestBuildOnTheBuildNodeLoadsItsImageThroughItsBuilder(t *testing.T) {
	dir := fakeTools(t, "dev")
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := Dockerfile{On: &BuildNode{Socket: buildNodeSocket}}

	for _, image := range []string{"app:1", "app:2"} {
		if err := b.Build(t.Context(), service.BuildRequest{Dir: src, Image: image, Logs: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Build %s: %v", image, err)
		}
	}

	want := append(slices.Clone(pointsAtTheBuildNode),
		"BUILDX_BUILDER=pantalan-build-node build --file "+src+"/Dockerfile --build-arg PANTALAN_ENV_HASH="+sha256Empty+" --tag app:1 --load "+src,
		"BUILDX_BUILDER=pantalan-build-node build --file "+src+"/Dockerfile --build-arg PANTALAN_ENV_HASH="+sha256Empty+" --tag app:2 --load "+src)
	if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
		t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
	}
}

func TestARailpackBuildOnTheBuildNodeKeepsItsSecretsAndPreparesOnTheAppNode(t *testing.T) {
	dir := fakeTools(t, "0.46.0")
	var logs bytes.Buffer
	b := Railpack{On: &BuildNode{Socket: buildNodeSocket}}

	if err := b.Build(t.Context(), service.BuildRequest{AppID: "app-id-1", Dir: "/src", Image: Registry + "/pantalan/app:1", Logs: &logs, Env: map[string]string{"API_KEY": "s3cret"}}); err != nil {
		t.Fatalf("Build: %v\n%s", err, logs.String())
	}

	if got := lines(t, filepath.Join(dir, "railpack.calls")); len(got) != 1 || got[0][:len("BUILDX_BUILDER= prepare")] != "BUILDX_BUILDER= prepare" {
		t.Errorf("railpack calls = %q, want one prepare, on the App Node", got)
	}
	calls := lines(t, filepath.Join(dir, "docker.calls"))
	if !slices.Equal(calls[:2], pointsAtTheBuildNode) || len(calls) != 3 || !bytes.HasPrefix([]byte(calls[2]), []byte("BUILDX_BUILDER=pantalan-build-node buildx build ")) {
		t.Errorf("docker calls = %q, want the builder made, then the build through it", calls)
	}
	if !strings.HasSuffix(calls[2], " --tag "+Registry+"/pantalan/app:1 "+pushes+" /src") || strings.Contains(calls[2], "--load") {
		t.Errorf("the build = %q, want it pushed to the Build Node's registry, never loaded", calls[2])
	}
	if !strings.Contains(calls[len(calls)-1], " --build-arg cache-key=app-id-1 ") {
		t.Errorf("build %q, want the App's own cache (cache-key=app-id-1)", calls[len(calls)-1])
	}
	if env := lines(t, filepath.Join(dir, "docker.env")); env[1] != "s3cret" {
		t.Errorf("the build's secret source = %q, want the App's value", env[1])
	}
}

func TestAFailedPushToTheBuildNodesRegistrySaysItWasThePush(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const push = "push the image to the Build Node's registry: "
	for name, b := range map[string]service.Builder{
		"dockerfile": Dockerfile{On: &BuildNode{Socket: buildNodeSocket}},
		"railpack":   Railpack{On: &BuildNode{Socket: buildNodeSocket}},
	} {
		for output, wantPush := range map[string]bool{
			"ERROR: failed to build: failed to solve: failed to push " + Registry + "/pantalan/app:1: connection refused": true,
			"ERROR: failed to build: failed to solve: process \"/bin/sh -c make\" did not complete successfully":          false,
		} {
			t.Run(name, func(t *testing.T) {
				fakeTools(t, "0.46.0")
				t.Setenv("FAKE_BUILD_ERROR", output)

				err := b.Build(t.Context(), service.BuildRequest{Dir: src, Image: Registry + "/pantalan/app:1", Logs: &bytes.Buffer{}})

				if err == nil || strings.HasPrefix(err.Error(), push) != wantPush {
					t.Errorf("Build after %q = %v, want an error that starts %q: %v", output, err, push, wantPush)
				}
			})
		}
	}
}
