package docker

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestARuntimeOnASocketSendsEveryCommandToTheDockerThere(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$*\" >>\"" + dir + "/calls\"\ncat >/dev/null\necho archive\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := On("/run/node-b.sock")
	r.bin = bin

	if _, err := r.Running(t.Context(), "ctr"); err != nil {
		t.Fatal(err)
	}
	var saved bytes.Buffer
	if err := r.SaveImage(t.Context(), "pantalan/app:dep", &saved); err != nil || saved.String() != "archive\n" {
		t.Fatalf("SaveImage wrote %q: %v", saved.String(), err)
	}
	if err := r.LoadImage(t.Context(), strings.NewReader("archive")); err != nil {
		t.Fatal(err)
	}

	calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
	want := []string{"container inspect", "image save pantalan/app:dep", "image load"}
	if len(calls) != len(want) {
		t.Fatalf("docker calls = %q, want %d", calls, len(want))
	}
	for i, c := range calls {
		if !strings.HasPrefix(c, "--host unix:///run/node-b.sock "+want[i]) {
			t.Errorf("docker %s, want --host unix:///run/node-b.sock %s", c, want[i])
		}
	}
}
