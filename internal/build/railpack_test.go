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

// fakeTools puts fake railpack and docker commands first on PATH. Each
// writes its arguments, one per line, to <tool>.args in the returned
// directory, and the API_KEY, PANTALAN_BUILD_SECRET_0,
// PANTALAN_BUILD_SECRET_1 and PATH it was given, one per line, to
// <tool>.env; each call is a line of <tool>.calls, its
// BUILDX_BUILDER and arguments; railpack also
// writes a build plan and an info file saying it is version. docker
// container inspect answers that the container runs
// $FAKE_CONTAINER_IMAGE ($FAKE_REGISTRY_IMAGE for the registry's), or,
// when that is empty, that there is none; container cp copies its file
// to registry.config. A build fails, writing $FAKE_BUILD_ERROR, when set.
func fakeTools(t *testing.T, version string) string {
	dir := t.TempDir()
	record := `printf '%s\n' "$@" >"$FAKE_DIR/$(basename "$0").args"
printf '%s\n%s\n%s\n%s\n' "$API_KEY" "$PANTALAN_BUILD_SECRET_0" "$PANTALAN_BUILD_SECRET_1" "$PATH" >"$FAKE_DIR/$(basename "$0").env"
printf 'BUILDX_BUILDER=%s %s\n' "$BUILDX_BUILDER" "$*" >>"$FAKE_DIR/$(basename "$0").calls"
`
	railpack := "#!/bin/sh\n" + record + `while [ $# -gt 0 ]; do
	case $1 in
	--plan-out) echo '{}' >"$2" ;;
	--info-out) echo '{"railpackVersion":"` + version + `","success":true}' >"$2" ;;
	esac
	shift
done
`
	for name, script := range map[string]string{"railpack": railpack, "docker": "#!/bin/sh\n" + record + fakeInspect} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DIR", dir)
	return dir
}

const fakeInspect = `case "$*" in
*"build --file"*)
	[ -z "$FAKE_BUILD_ERROR" ] || { echo "$FAKE_BUILD_ERROR" >&2; exit 1; } ;;
*"container inspect"*pantalan-registry)
	[ -n "$FAKE_REGISTRY_IMAGE" ] || { echo "Error response from daemon: No such container" >&2; exit 1; }
	echo "$FAKE_REGISTRY_IMAGE" ;;
*"container cp "*)
	cp "$5" "$FAKE_DIR/registry.config" ;;
*"container inspect"*)
	[ -n "$FAKE_CONTAINER_IMAGE" ] || { echo "Error response from daemon: No such container" >&2; exit 1; }
	echo "$FAKE_CONTAINER_IMAGE" ;;
esac
`

func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func railpackBuild(t *testing.T, env map[string]string) {
	t.Helper()
	var logs bytes.Buffer
	if err := (Railpack{}).Build(t.Context(), service.BuildRequest{AppID: "app-id-1", Dir: "/src", Image: "app:1", Logs: &logs, Env: env}); err != nil {
		t.Fatalf("Build: %v\n%s", err, logs.String())
	}
}

func TestARailpackBuildPreparesAPlanThenBuildsItWithTheFrontendOfTheSameVersion(t *testing.T) {
	dir := fakeTools(t, "0.46.0")
	railpackBuild(t, map[string]string{"API_KEY": "s3cret", "RAILPACK_NODE_VERSION": "22"})

	prepare := lines(t, filepath.Join(dir, "railpack.args"))
	plan := prepare[slices.Index(prepare, "--plan-out")+1]
	if !slices.Contains(prepare, "--info-out") {
		t.Fatalf("railpack %q has no --info-out", prepare)
	}
	if want := []string{"--env", "API_KEY", "--env", "RAILPACK_NODE_VERSION", "/src"}; prepare[0] != "prepare" || !slices.Equal(prepare[len(prepare)-5:], want) {
		t.Errorf("railpack %q, want prepare ... %q", prepare, want)
	}

	build := lines(t, filepath.Join(dir, "docker.args"))
	hash, ok := strings.CutPrefix(build[7], "secrets-hash=")
	if !ok || len(hash) != 64 {
		t.Fatalf("docker %q: want a sha256 secrets-hash build arg at 7", build)
	}
	want := []string{"buildx", "build", "--file", plan,
		"--build-arg", "BUILDKIT_SYNTAX=ghcr.io/railwayapp/railpack-frontend:v0.46.0",
		"--build-arg", "secrets-hash=" + hash,
		"--build-arg", "cache-key=app-id-1",
		"--secret", "id=API_KEY,env=PANTALAN_BUILD_SECRET_0",
		"--secret", "id=RAILPACK_NODE_VERSION,env=PANTALAN_BUILD_SECRET_1",
		"--tag", "app:1", "--load", "/src"}
	if !slices.Equal(build, want) {
		t.Errorf("docker %q\nwant   %q", build, want)
	}

	for _, tool := range []string{"railpack", "docker"} {
		if args := strings.Join(lines(t, filepath.Join(dir, tool+".args")), " "); strings.Contains(args, "s3cret") {
			t.Errorf("a value is on %s's command line: %s", tool, args)
		}
	}
	if got := lines(t, filepath.Join(dir, "railpack.env")); got[0] != "s3cret" {
		t.Errorf("railpack's environment has API_KEY=%q, want s3cret", got[0])
	}
	if got := lines(t, filepath.Join(dir, "docker.env")); got[1] != "s3cret" {
		t.Errorf("docker's environment has PANTALAN_BUILD_SECRET_0=%q, want s3cret", got[1])
	}

	railpackBuild(t, map[string]string{"API_KEY": "changed", "RAILPACK_NODE_VERSION": "22"})
	if again := lines(t, filepath.Join(dir, "docker.args"))[7]; again == "secrets-hash="+hash {
		t.Errorf("a changed value kept the secrets hash %s, so the build would reuse its cache", hash)
	}
}

func TestADevelopmentRailpackUsesTheLatestFrontend(t *testing.T) {
	dir := fakeTools(t, "dev")
	railpackBuild(t, nil)
	if build := lines(t, filepath.Join(dir, "docker.args")); !slices.Contains(build, "BUILDKIT_SYNTAX=ghcr.io/railwayapp/railpack-frontend") {
		t.Errorf("docker %q, want the untagged frontend", build)
	}
}

func TestPantalansOwnEnvironmentWinsForTheToolsButTheBuildSecretIsTheApps(t *testing.T) {
	dir := fakeTools(t, "dev")
	t.Setenv("API_KEY", "pantalan's")

	railpackBuild(t, map[string]string{"API_KEY": "the App's"})

	for _, tool := range []string{"railpack", "docker"} {
		if got := lines(t, filepath.Join(dir, tool+".env")); got[0] != "pantalan's" {
			t.Errorf("%s's environment has API_KEY=%q, want Pantalan's own", tool, got[0])
		}
	}
	if got := lines(t, filepath.Join(dir, "docker.env")); got[1] != "the App's" {
		t.Errorf("the API_KEY build secret is %q, want the App's", got[1])
	}
}
