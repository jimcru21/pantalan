package docker

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const busyboxDigest = "sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4"

// fakeDocker is a docker command that writes each call's arguments, one
// call per line, to calls in the returned directory, and the entries of
// the --config directory it was given, if any, to config. A pull prints
// what docker pull does and fails, as the registry would, when
// FAKE_PULL_ERROR is set; image inspect answers busybox's RepoDigests.
func fakeDocker(t *testing.T) (r *Runtime, dir string) {
	dir = t.TempDir()
	script := `#!/bin/sh
echo "$*" >>"$FAKE_DIR/calls"
[ "$1" = --config ] && ls -A "$2" >>"$FAKE_DIR/config"
case "$3 $4" in
"pull "*)
	echo "latest: Pulling from library/busybox"
	[ -n "$FAKE_PULL_ERROR" ] && { echo "$FAKE_PULL_ERROR" >&2; exit 1; }
	echo "Digest: ` + busyboxDigest + `"
	echo "Status: Downloaded newer image for busybox:latest" ;;
"image inspect") echo "busybox@` + busyboxDigest + `" ;;
esac
`
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("FAKE_PULL_ERROR", "")
	return &Runtime{bin: bin}, dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// configOf is the --config directory of every call, failing unless all
// of them name one.
func configOf(t *testing.T, calls []string) string {
	t.Helper()
	var dirs []string
	for _, c := range calls {
		args := strings.Fields(c)
		if len(args) < 2 || args[0] != "--config" {
			t.Fatalf("docker %s: want --config first, so the Node's own Docker config is never read", c)
		}
		dirs = append(dirs, args[1])
	}
	if len(slices.Compact(slices.Clone(dirs))) != 1 {
		t.Fatalf("docker calls used configs %v, want one", dirs)
	}
	return dirs[0]
}

func TestAPullIsAnonymousWithAThrowawayConfigThenTaggedAndTheSourceUntagged(t *testing.T) {
	r, dir := fakeDocker(t)
	var logs bytes.Buffer

	digest, err := r.Pull(t.Context(), "busybox", "pantalan/app1:dep1", &logs)

	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if digest != busyboxDigest {
		t.Errorf("digest = %q, want %q", digest, busyboxDigest)
	}
	calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
	config := configOf(t, calls)
	want := []string{
		"--config " + config + " pull busybox",
		"--config " + config + " image inspect --format {{index .RepoDigests 0}} busybox",
		"--config " + config + " tag busybox pantalan/app1:dep1",
		"--config " + config + " image rm busybox",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("docker calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if got := read(t, filepath.Join(dir, "config")); got != "" {
		t.Errorf("the config directory held %q, want it empty: the pull is anonymous", got)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Errorf("the config directory %s is still there (%v), want it removed", config, err)
	}
	if !strings.Contains(logs.String(), "Digest: "+busyboxDigest) {
		t.Errorf("logs = %q, want the pull's output", logs.String())
	}
}

func TestAFailedPullReturnsTheRegistrysMessageAndTagsNothing(t *testing.T) {
	r, dir := fakeDocker(t)
	registry := "Error response from daemon: pull access denied for acme/private, repository does not exist or may require 'docker login'"
	t.Setenv("FAKE_PULL_ERROR", registry)
	var logs bytes.Buffer

	_, err := r.Pull(t.Context(), "acme/private", "pantalan/app1:dep1", &logs)

	if err == nil || !strings.Contains(err.Error(), registry) {
		t.Fatalf("Pull = %v, want the registry's message", err)
	}
	if !strings.Contains(logs.String(), registry) {
		t.Errorf("logs = %q, want the registry's message", logs.String())
	}
	calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
	if len(calls) != 1 {
		t.Errorf("docker calls = %q, want only the pull", calls)
	}
	if _, err := os.Stat(configOf(t, calls)); !os.IsNotExist(err) {
		t.Errorf("the config directory is still there (%v), want it removed", err)
	}
}
