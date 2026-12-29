//go:build installtest

package installtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A fake release is laid out like a GitHub release download URL:
// <origin>/<tag>/<asset>, with the assets release.yml publishes
// (both binaries, the baked install.sh, upgrade-path and SHA256SUMS).
// The installer is pointed at an origin with
// PANTALAN_RELEASE_BASE_URL and runs its real download and checksum path.
//
// Origins served by the release server, one directory each under its root:
const (
	goodOrigin    = "good"    // the release as built
	corruptOrigin = "corrupt" // the Node's binary altered after SHA256SUMS was written
	stalledOrigin = "stalled"
)

// publishedReleases is where the real releases are downloaded from, the
// installer's default base URL.
const publishedReleases = "https://github.com/jimcru21/pantalan/releases/download"

var arches = []string{"amd64", "arm64"}

// nodeArch is the architecture of the Nodes: containers run natively.
var nodeArch = runtime.GOARCH

// releaseServer serves the fake release origins over plain HTTP.
type releaseServer struct {
	addr string // host:port, as Nodes reach it
	srv  *http.Server
}

// apiURL points upgrade discovery at the fixture catalog.
func (s *releaseServer) apiURL() string {
	return "http://" + s.addr + "/api"
}

// baseURL is what PANTALAN_RELEASE_BASE_URL is set to for origin.
func (s *releaseServer) baseURL(origin string) string {
	return "http://" + s.addr + "/" + origin
}

// startReleaseServer prepares every origin under root and serves it on
// listenIP, the address Nodes reach the test machine on. It returns the
// tags the good origin serves, oldest first.
//
// Shared fixtures are served as downloaded. Otherwise build the working
// tree locally, or serve only the exact candidate from the Release gate.
func startReleaseServer(root, listenIP, fixtureOrigin string, tags []string, previous string, publishedTags []string) (*releaseServer, []string, error) {
	goodDir := fixtureOrigin
	if goodDir == "" {
		goodDir = filepath.Join(root, goodOrigin)
		if dir := os.Getenv("INSTALLTEST_RELEASE_DIR"); dir != "" {
			tags = []string{os.Getenv("INSTALLTEST_RELEASE_TAG")}
			if tags[0] == "" {
				return nil, nil, errors.New("INSTALLTEST_RELEASE_DIR needs INSTALLTEST_RELEASE_TAG")
			}
			if err := copyDir(dir, filepath.Join(goodDir, tags[0])); err != nil {
				return nil, nil, err
			}
			if baseline := os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE"); baseline != "" {
				sourceDir := os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE_DIR")
				repo, err := repoRoot()
				if err != nil {
					return nil, nil, err
				}
				for _, asset := range [][2]string{{baseline, sourceDir}, {tags[0], dir}} {
					if !filepath.IsAbs(asset[1]) {
						return nil, nil, errors.New("qualification asset directories must be absolute")
					}
					if _, err := run(context.Background(), repo, nil, "sh", "deploy/qualification.sh", "assets", asset[0], asset[1]); err != nil {
						return nil, nil, err
					}
				}
				srcPolicy, err := os.ReadFile(filepath.Join(sourceDir, "upgrade-path"))
				fields := strings.Fields(string(srcPolicy))
				if err != nil || len(fields) < 2 || fields[0] != baseline || fields[1] != baseline ||
					tags[0] != "v1.0.0" || !strings.HasPrefix(baseline, "v0.") {
					return nil, nil, errors.New("qualification needs the designated published v0.x bootstrap and exact v1.0.0 candidate")
				}
				dstPolicy, err := os.ReadFile(filepath.Join(dir, "upgrade-path"))
				if err != nil || string(dstPolicy) != tags[0]+" "+baseline+" "+baseline+"\n" {
					return nil, nil, errors.New("candidate policy does not name the baseline as its sole starting Release")
				}
				if err := copyDir(sourceDir, filepath.Join(goodDir, baseline)); err != nil {
					return nil, nil, err
				}
			}
		} else if err := buildReleases(filepath.Join(root, "src"), goodDir, tags, previous); err != nil {
			return nil, nil, err
		}
	}
	corruptTags := tags[:min(len(tags), 2)] // fresh install and first fixture Upgrade
	for _, tag := range corruptTags {
		if err := corruptRelease(filepath.Join(goodDir, tag), filepath.Join(root, corruptOrigin, tag), tag); err != nil {
			return nil, nil, err
		}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(listenIP, "0"))
	if err != nil {
		return nil, nil, fmt.Errorf("release server: %w", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir(root)))
	if os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE") != "" {
		mux.HandleFunc("GET /"+stalledOrigin+"/"+tags[0]+"/pantalan_"+tags[0]+"_linux_"+nodeArch, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		})
	}
	for _, published := range publishedTags {
		if _, ok := releaseVersion(published); ok && !slices.Contains(tags, published) && published != os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE") {
			asset := "/" + published + "/SHA256SUMS"
			mux.Handle("/"+goodOrigin+asset, http.RedirectHandler(publishedReleases+asset, http.StatusTemporaryRedirect))
		}
	}
	mux.HandleFunc("GET /api/repos/jimcru21/pantalan/releases", func(w http.ResponseWriter, r *http.Request) {
		type asset struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}
		type published struct {
			Tag    string  `json:"tag_name"`
			Assets []asset `json:"assets"`
		}
		out := make([]published, 0, len(tags))
		for _, tag := range tags {
			out = append(out, published{Tag: tag, Assets: []asset{
				{Name: "upgrade-path", URL: "http://" + r.Host + "/" + goodOrigin + "/" + tag + "/upgrade-path"},
			}})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	if fixtureOrigin != "" {
		prefix := "/" + goodOrigin + "/"
		mux.Handle(prefix, http.StripPrefix(prefix, http.FileServer(http.Dir(goodDir))))
	}
	s := &releaseServer{
		addr: ln.Addr().String(),
		srv:  &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second},
	}
	go s.srv.Serve(ln)
	return s, tags, nil
}

func (s *releaseServer) Close() { s.srv.Close() }

func prepareFixtures(dir string, tags []string, previous string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "pantalan-fixture-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := buildReleases(filepath.Join(scratch, "src"), filepath.Join(dir, goodOrigin), tags, previous); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "versions"), []byte(strings.Join(tags, "\n")+"\n"), 0o644)
}

func validateFixtures(dir string, tags []string) error {
	if dir == "" {
		return errors.New("INSTALLTEST_FIXTURES_DIR is empty")
	}
	versions, err := os.ReadFile(filepath.Join(dir, "versions"))
	if err != nil {
		return err
	}
	if string(versions) != strings.Join(tags, "\n")+"\n" {
		return fmt.Errorf("fixture versions %q, want %s in order", versions, strings.Join(tags, ", "))
	}
	for _, tag := range tags {
		releaseDir := filepath.Join(dir, goodOrigin, tag)
		names := []string{"install.sh", "upgrade-path"}
		for _, arch := range arches {
			names = append(names, "pantalan_"+tag+"_linux_"+arch)
		}
		manifest, err := os.ReadFile(filepath.Join(releaseDir, "SHA256SUMS"))
		if err != nil {
			return err
		}
		for _, name := range names {
			info, err := os.Lstat(filepath.Join(releaseDir, name))
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() == 0 {
				return fmt.Errorf("fixture %s/%s is not a nonempty regular file", tag, name)
			}
		}
		// release.sh writes exactly these entries in order. Checking the
		// complete manifest also rejects checksums that omit an asset.
		sums, err := run(context.Background(), releaseDir, nil, "sha256sum", names...)
		if err != nil {
			return err
		}
		if sums != string(manifest) {
			return fmt.Errorf("fixture %s: SHA256SUMS does not match the installer and both binaries", tag)
		}
	}
	return nil
}

func fixtureBootstrap(first string) string {
	if strings.HasPrefix(first, "v0.") {
		return first
	}
	return "v0.0.0"
}

// buildReleases builds the release assets for each of tags into dir/<tag>
// from a copy of the working tree committed in a scratch repo under src,
// with deploy/release.sh. Each tag declares its fixture predecessor.
func buildReleases(src, dir string, tags []string, previous string) error {
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	if err := copyWorkingTree(repo, src); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var buildEnv []string
	if os.Getenv("INSTALLTEST_RECOVERY_DRILL") != "1" && os.Getenv("INSTALLTEST_ADMIN_BROWSER") != "1" {
		npm, err := fakeNPM(filepath.Join(filepath.Dir(src), "fake-npm"))
		if err != nil {
			return err
		}
		buildEnv = []string{"PATH=" + npm + string(os.PathListSeparator) + os.Getenv("PATH")}
	}
	git := func(args ...string) error {
		_, err := run(ctx, src, nil, "git", append([]string{
			"-c", "user.name=installtest", "-c", "user.email=installtest@invalid",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
		}, args...)...)
		return err
	}
	if err := git("init", "--quiet"); err != nil {
		return err
	}
	for _, tag := range tags {
		args := []string{"deploy/release.sh", "prepare-policy", tag, fixtureBootstrap(tags[0])}
		if previous != "" {
			args = append(args, previous)
		}
		policy, err := run(ctx, src, nil, "sh", args...)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(src, "deploy", "upgrade-path"), []byte(policy), 0o644); err != nil {
			return err
		}
		for _, args := range [][]string{
			{"add", "--all"}, {"commit", "--quiet", "--message", "release " + tag}, {"tag", tag},
		} {
			if err := git(args...); err != nil {
				return err
			}
		}
		// The script release.yml builds the real release with.
		if _, err := run(ctx, src, buildEnv, "sh", "deploy/release.sh", "build", tag, filepath.Join(dir, tag)); err != nil {
			return err
		}
		previous = tag
	}
	return nil
}

// fakeNPM writes, into dir, an npm that stands in for the frontend build
// release.sh runs: the installer never looks at the Dashboard, so the
// harness needs neither Node nor the network. It returns dir.
func fakeNPM(dir string) (string, error) {
	const script = `#!/bin/sh
case "$*" in
"ci --ignore-scripts") ;;
"run build") mkdir -p ../dist && echo '<!doctype html><title>installtest</title>' >../dist/index.html ;;
*) echo "fake npm: unexpected npm $*" >&2; exit 1 ;;
esac
`
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "npm"), []byte(script), 0o755)
}

// corruptRelease copies the release at good to dir, then alters the Node's
// binary without updating SHA256SUMS, as a truncated or tampered download
// would look.
func corruptRelease(good, dir, tag string) error {
	if err := copyDir(good, dir); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "pantalan_"+tag+"_linux_"+nodeArch), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString("tampered"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// repoRoot is the root of the repository the harness lives in.
func repoRoot() (string, error) {
	return filepath.Abs(filepath.Join("..", ".."))
}

// copyWorkingTree copies the files git would see (tracked plus untracked,
// minus ignored, as they are on disk) from repo to dst.
func copyWorkingTree(repo, dst string) error {
	out, err := run(context.Background(), repo, nil, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	for _, name := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		from := filepath.Join(repo, name)
		info, err := os.Lstat(from)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted in the working tree
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := copyFile(from, filepath.Join(dst, name), info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func copyDir(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(from, e.Name()), filepath.Join(to, e.Name()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// run runs a command in dir with extra environment and returns its stdout.
func run(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
