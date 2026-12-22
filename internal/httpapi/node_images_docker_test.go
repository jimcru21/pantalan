package httpapi_test

import (
	"archive/tar"
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// PANTALAN_TEST_IMAGE_SOCKET must point to a disposable Docker engine.
func TestDeleteLocalImageOnRealDocker(t *testing.T) {
	socket := os.Getenv("PANTALAN_TEST_IMAGE_SOCKET")
	if socket == "" {
		t.Skip("set PANTALAN_TEST_IMAGE_SOCKET to an isolated Docker engine")
	}
	docker := func(input io.Reader, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "docker", append([]string{"--host", "unix://" + socket}, args...)...)
		cmd.Stdin = input
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Docker fixture %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if existing := docker(nil, "image", "ls", "-aq"); existing != "" {
		t.Fatal("the isolated fixture engine must start with no images")
	}
	fixture := func(tag string) string {
		t.Helper()
		var payload bytes.Buffer
		w := tar.NewWriter(&payload)
		if err := w.WriteHeader(&tar.Header{Name: "fixture", Mode: 0o644, Size: int64(len(tag))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, tag); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return docker(&payload, "import", "--change", `CMD ["/fixture"]`, "-", tag)
	}
	stale := fixture("foreign/stale:old")
	used := fixture("foreign/stopped:latest")
	multi := fixture("foreign/multi:one")
	unused := fixture("foreign/unused:latest")
	other := fixture("foreign/unrelated:latest")
	docker(nil, "image", "tag", multi, "foreign/multi:two")
	s := newSeam(t)
	node, secret := s.addBuildNode()
	s.connectImageEngine(node, secret, "isolated-docker", socket)
	cred := withToken(adminToken)
	rows := imagesOf(t, s.get(imagesPath(node), cred), "isolated-docker")
	confirm := func(id string) []string {
		t.Helper()
		i := slices.IndexFunc(rows, func(row imageRow) bool { return row.ID == id })
		if i < 0 || rows[i].BlockedBy != "" {
			t.Fatalf("expected eligible fixture image %s, got %+v", id, rows)
		}
		return rows[i].Tags
	}

	// Both changes happen after the original inventory was shown.
	docker(nil, "image", "tag", stale, "foreign/stale:new")
	docker(nil, "image", "tag", other, "foreign/stale:old")
	docker(nil, "container", "create", used)
	for _, tc := range []struct {
		name, id string
		status   int
		text     string
	}{
		{"stale tag moved to a different image", stale, http.StatusConflict, "confirm again"},
		{"stopped container appeared", used, http.StatusConflict, "referenced by a container"},
		{"Docker refuses full-ID removal of a multi-tag image", multi, http.StatusConflict, "referenced in multiple repositories"},
		{"unused unmanaged image", unused, http.StatusNoContent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := deleteImage(t, s, node, tc.id, confirm(tc.id), cred)
			if got.status != tc.status || !strings.Contains(got.body, tc.text) {
				t.Fatalf("delete = %d %s, want %d containing %q", got.status, got.body, tc.status, tc.text)
			}
		})
	}
	for tag, want := range map[string]string{
		"foreign/stale:new": stale, "foreign/stale:old": other,
		"foreign/stopped:latest": used,
		"foreign/multi:one":      multi, "foreign/multi:two": multi,
		"foreign/unrelated:latest": other,
	} {
		if got := docker(nil, "image", "inspect", "--format", "{{.Id}}", tag); got != want {
			t.Errorf("%s now points to %s, want %s", tag, got, want)
		}
	}
	remaining := docker(nil, "image", "ls", "-a", "--no-trunc", "--format", "{{.ID}}")
	if slices.Contains(strings.Fields(remaining), unused) {
		t.Errorf("removed ID %s is still on the isolated engine", unused)
	}

	t.Run("a stopped container's image mounts protect the original image", func(t *testing.T) {
		mounted := fixture("foreign/mounted:latest")
		create := func(source string) string {
			return docker(nil, "container", "create", "--mount", "type=image,src="+source+",dst=/fixture", other)
		}
		assertBlocked := func(want, text string) {
			t.Helper()
			rows := imagesOf(t, s.get(imagesPath(node), cred), "isolated-docker")
			i := slices.IndexFunc(rows, func(row imageRow) bool { return row.ID == mounted })
			if i < 0 || rows[i].BlockedBy != want {
				t.Fatalf("mounted image %s not protected as %q: %+v", mounted, want, rows)
			}
			got := deleteImage(t, s, node, mounted, rows[i].Tags, cred)
			if got.status != http.StatusConflict || !strings.Contains(got.body, text) {
				t.Fatalf("delete mounted image = %d %q, want 409 containing %q", got.status, got.body, text)
			}
		}
		immutable := create(mounted)
		assertBlocked("container", "referenced by a container")
		docker(nil, "container", "rm", immutable)

		create("foreign/mounted:latest")
		docker(nil, "image", "tag", other, "foreign/mounted:latest")
		assertBlocked("unresolved-image-mount", "cannot identify which image")
	})
}
