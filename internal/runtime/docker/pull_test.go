package docker

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

const busyboxDigest = "sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4"

// fakeDocker is a docker command that writes each call's arguments, one
// call per line, to calls in the returned directory, and the entries of
// the --config directory it was given, if any, to config. A pull prints
// what docker pull does and fails, as the registry would, when
// FAKE_PULL_ERROR is set, once the file FAKE_PULL_HELD names, if any,
// exists; image inspect answers busybox's RepoDigests. A
// login saves its stdin to stdin and writes a config.json into the
// --config directory, or fails when FAKE_LOGIN_ERROR is set.
func fakeDocker(t *testing.T) (r *Runtime, dir string) {
	dir = t.TempDir()
	script := `#!/bin/sh
echo "$*" >>"$FAKE_DIR/calls"
[ "$1" = --config ] && ls -A "$2" >>"$FAKE_DIR/config"
if [ "$3" = login ]; then
	cat >"$FAKE_DIR/stdin"
	[ -n "$FAKE_LOGIN_ERROR" ] && { echo "$FAKE_LOGIN_ERROR" >&2; exit 1; }
	echo '{"auths":{}}' >"$2/config.json"
	echo "Login Succeeded"
	exit 0
fi
case "$3 $4" in
"pull "*)
	while [ -n "$FAKE_PULL_HELD" ] && [ ! -e "$FAKE_PULL_HELD" ]; do sleep 0.02; done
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
	t.Setenv("FAKE_PULL_HELD", "")
	t.Setenv("FAKE_LOGIN_ERROR", "")
	return &Runtime{bin: bin, pulling: make(chan struct{}, 1)}, dir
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

	digest, err := r.Pull(t.Context(), "busybox", service.RegistryLogin{}, "pantalan/app1:dep1", &logs)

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

func TestAPullWaitingForAnotherStopsWhenItsContextEnds(t *testing.T) {
	r, dir := fakeDocker(t)
	gate := filepath.Join(dir, "gate")
	t.Setenv("FAKE_PULL_HELD", gate)
	first := make(chan error, 1)
	go func() {
		_, err := r.Pull(t.Context(), "busybox", service.RegistryLogin{}, "pantalan/app1:dep1", &bytes.Buffer{})
		first <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(read(t, filepath.Join(dir, "calls")), " pull busybox"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first pull never started")
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	second := make(chan error, 1)
	go func() {
		_, err := r.Pull(ctx, "nginx", service.RegistryLogin{}, "pantalan/app2:dep2", &bytes.Buffer{})
		second <- err
	}()
	cancel()

	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the second Pull = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the second pull still waits for the first 5s after its context ended")
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Errorf("the first Pull = %v, want it done", err)
	}
}

func TestAFailedPullReturnsTheRegistrysMessageAndTagsNothing(t *testing.T) {
	r, dir := fakeDocker(t)
	registry := "Error response from daemon: pull access denied for acme/private, repository does not exist or may require 'docker login'"
	t.Setenv("FAKE_PULL_ERROR", registry)
	var logs bytes.Buffer

	_, err := r.Pull(t.Context(), "acme/private", service.RegistryLogin{}, "pantalan/app1:dep1", &logs)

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

func TestAPullWithALoginLogsInToTheImagesRegistryWithThePasswordOnStdin(t *testing.T) {
	const password = "s3cret-registry-token"
	for ref, registry := range map[string]string{
		"busybox":                             "", // Docker Hub: login names no registry
		"busybox:1.37":                        "",
		"acme/api:1":                          "",
		"ghcr.io/acme/api:1":                  "ghcr.io",
		"registry:5000/acme/api":              "registry:5000",
		"localhost/api":                       "localhost",
		"localhost:5000/api@" + busyboxDigest: "localhost:5000",
	} {
		t.Run(ref, func(t *testing.T) {
			r, dir := fakeDocker(t)
			var logs bytes.Buffer

			_, err := r.Pull(t.Context(), ref, service.RegistryLogin{Username: "acme-bot", Password: password}, "pantalan/app1:dep1", &logs)

			if err != nil {
				t.Fatalf("Pull: %v", err)
			}
			calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
			config := configOf(t, calls)
			login := strings.Join(slices.DeleteFunc([]string{"--config", config, "login", registry, "--username", "acme-bot", "--password-stdin"}, func(s string) bool { return s == "" }), " ")
			if calls[0] != login || calls[1] != "--config "+config+" pull "+ref {
				t.Errorf("docker calls:\n%s\nwant %q then the pull", strings.Join(calls, "\n"), login)
			}
			if got := read(t, filepath.Join(dir, "stdin")); got != password {
				t.Errorf("login's stdin = %q, want the password", got)
			}
			if strings.Contains(read(t, filepath.Join(dir, "calls")), password) || strings.Contains(logs.String(), password) {
				t.Errorf("the password is in docker's arguments or the logs")
			}
			if got := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "config"))), "\n"); len(got) < 2 || got[1] != "config.json" {
				t.Errorf("the config directory held %q at each call, want the login's config.json from the pull on", got)
			}
			if _, err := os.Stat(config); !os.IsNotExist(err) {
				t.Errorf("the config directory %s is still there (%v), want it removed", config, err)
			}
		})
	}
}

func TestAFailedLoginReturnsTheRegistrysMessageAndPullsNothing(t *testing.T) {
	r, dir := fakeDocker(t)
	registry := `Error response from daemon: Get "https://ghcr.io/v2/": denied: denied`
	t.Setenv("FAKE_LOGIN_ERROR", registry)
	var logs bytes.Buffer

	_, err := r.Pull(t.Context(), "ghcr.io/acme/api", service.RegistryLogin{Username: "acme-bot", Password: "wrong"}, "pantalan/app1:dep1", &logs)

	if err == nil || !strings.Contains(err.Error(), registry) {
		t.Fatalf("Pull = %v, want the registry's message", err)
	}
	if !strings.Contains(logs.String(), registry) {
		t.Errorf("logs = %q, want the registry's message", logs.String())
	}
	calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
	if len(calls) != 1 {
		t.Errorf("docker calls = %q, want only the login", calls)
	}
	if _, err := os.Stat(configOf(t, calls)); !os.IsNotExist(err) {
		t.Errorf("the config directory is still there (%v), want it removed", err)
	}
}
