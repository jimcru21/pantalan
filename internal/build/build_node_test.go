package build

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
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
	"BUILDX_BUILDER= buildx create --name pantalan-build-node --node pantalan-build-node0 --driver docker-container pantalan-build-node-docker",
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

	if err := b.Build(t.Context(), service.BuildRequest{Dir: "/src", Image: "app:1", Logs: &logs, Env: map[string]string{"API_KEY": "s3cret"}}); err != nil {
		t.Fatalf("Build: %v\n%s", err, logs.String())
	}

	if got := lines(t, filepath.Join(dir, "railpack.calls")); len(got) != 1 || got[0][:len("BUILDX_BUILDER= prepare")] != "BUILDX_BUILDER= prepare" {
		t.Errorf("railpack calls = %q, want one prepare, on the App Node", got)
	}
	calls := lines(t, filepath.Join(dir, "docker.calls"))
	if !slices.Equal(calls[:2], pointsAtTheBuildNode) || len(calls) != 3 || !bytes.HasPrefix([]byte(calls[2]), []byte("BUILDX_BUILDER=pantalan-build-node buildx build ")) {
		t.Errorf("docker calls = %q, want the builder made, then the build through it", calls)
	}
	if env := lines(t, filepath.Join(dir, "docker.env")); env[1] != "s3cret" {
		t.Errorf("the build's secret source = %q, want the App's value", env[1])
	}
}
