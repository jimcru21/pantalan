package build

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/service"
)

// A build on the Build Node runs the same commands through a buildx
// builder on the Build Node's Docker, which Pantalan serves on a unix
// socket, and loads its image back into the App Node's Docker (#282).

const buildNodeSocket = "/var/lib/pantalan/build-node/docker.sock"

// pointsAtTheBuildNode is how the first build on the Build Node makes
// its builder: a Docker context on the socket, and a docker-container
// builder named apart from it, whose builds land on the App Node.
var pointsAtTheBuildNode = []string{
	"BUILDX_BUILDER= context update pantalan-build-node-docker --docker host=unix://" + buildNodeSocket,
	createsTheBuilder,
}

// createsTheBuilder makes the Build Node's builder on the BuildKit image
// pinned in Pantalan's code, so it moves only with Upgrades.
const createsTheBuilder = "BUILDX_BUILDER= buildx create --name pantalan-build-node --node pantalan-build-node0 --driver docker-container --driver-opt image=" + buildkitImage + " pantalan-build-node-docker"

// readsTheBuildersImage asks the Build Node's Docker which image
// BuildKit's container runs.
const readsTheBuildersImage = "BUILDX_BUILDER= --context pantalan-build-node-docker container inspect --format {{.Config.Image}} buildx_buildkit_pantalan-build-node0"

func TestBuildKitIsPinnedByDigest(t *testing.T) {
	if !strings.HasPrefix(buildkitImage, "moby/buildkit:v") || !strings.Contains(buildkitImage, "@sha256:") {
		t.Errorf("buildkitImage = %q, want moby/buildkit at a version, pinned by digest", buildkitImage)
	}
}

func TestABuilderOnAnotherBuildKitImageIsReplacedKeepingItsState(t *testing.T) {
	dir := fakeTools(t, "dev")
	t.Setenv("FAKE_CONTAINER_IMAGE", "moby/buildkit:buildx-stable-1")
	b := &BuildNode{Socket: buildNodeSocket}

	stale, err := b.Stale(t.Context())
	if err != nil || !stale {
		t.Fatalf("Stale = %v, %v; want true: BuildKit runs another image than its pin", stale, err)
	}
	if err := b.Replace(t.Context()); err != nil {
		t.Fatalf("Replace: %v", err)
	}

	want := append(slices.Clone(pointsAtTheBuildNode), readsTheBuildersImage, readsTheBuildersImage,
		"BUILDX_BUILDER= buildx rm --keep-state pantalan-build-node", createsTheBuilder)
	if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
		t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
	}
}

func TestABuilderOnThePinnedImageOrNotYetRunningIsLeftAlone(t *testing.T) {
	for desc, image := range map[string]string{"on the pinned image": buildkitImage, "not yet running": ""} {
		t.Run(desc, func(t *testing.T) {
			dir := fakeTools(t, "dev")
			t.Setenv("FAKE_CONTAINER_IMAGE", image)
			b := &BuildNode{Socket: buildNodeSocket}

			stale, err := b.Stale(t.Context())
			if err != nil || stale {
				t.Fatalf("Stale = %v, %v; want false", stale, err)
			}
			if err := b.Replace(t.Context()); err != nil {
				t.Fatalf("Replace: %v", err)
			}

			want := append(slices.Clone(pointsAtTheBuildNode), readsTheBuildersImage, readsTheBuildersImage)
			if got := lines(t, filepath.Join(dir, "docker.calls")); !slices.Equal(got, want) {
				t.Errorf("docker calls =\n%q\nwant\n%q", got, want)
			}
		})
	}
}

func TestDockerfileBuildsOnTheBuildNodeLoadTheirImageThroughItsBuilder(t *testing.T) {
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

	if err := b.Build(t.Context(), service.BuildRequest{AppID: "app-id-1", Dir: "/src", Image: "app:1", Logs: &logs, Env: map[string]string{"API_KEY": "s3cret"}}); err != nil {
		t.Fatalf("Build: %v\n%s", err, logs.String())
	}

	if got := lines(t, filepath.Join(dir, "railpack.calls")); len(got) != 1 || got[0][:len("BUILDX_BUILDER= prepare")] != "BUILDX_BUILDER= prepare" {
		t.Errorf("railpack calls = %q, want one prepare, on the App Node", got)
	}
	calls := lines(t, filepath.Join(dir, "docker.calls"))
	if !slices.Equal(calls[:2], pointsAtTheBuildNode) || len(calls) != 3 || !bytes.HasPrefix([]byte(calls[2]), []byte("BUILDX_BUILDER=pantalan-build-node buildx build ")) {
		t.Errorf("docker calls = %q, want the builder made, then the build through it", calls)
	}
	if !strings.Contains(calls[len(calls)-1], " --build-arg cache-key=app-id-1 ") {
		t.Errorf("build %q, want the App's own cache (cache-key=app-id-1)", calls[len(calls)-1])
	}
	if env := lines(t, filepath.Join(dir, "docker.env")); env[1] != "s3cret" {
		t.Errorf("the build's secret source = %q, want the App's value", env[1])
	}
}
