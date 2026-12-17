package httpapi_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// BuildKit and the registry on the Build Node are pinned in Pantalan's
// code. Before a build there, Pantalan replaces one that runs another
// image, or creates the registry when it is missing, once the builds
// running there have ended, holding new ones until it has.

const replacingBuildKit = "==> bringing BuildKit and the registry on the Build Node build-1 to Pantalan's versions, once the builds running there end"

func TestBuildKitOnAnotherImageIsReplacedOnceTheRunningBuildEndsAndABuildArrivingMeanwhileWaits(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	build := s.nodeBuilder.hold()
	shop := s.createApp("shop")
	shopDep := s.deploy(shop, "")
	shopDone := s.runQueuedInBackground()
	build.started(t)

	s.pinned.differ()
	replace := s.pinned.hold()
	blog := s.createApp("blog")
	blogDep := s.deploy(blog, "")
	blogDone := s.runQueuedInBackground()
	s.waitForDeploymentLog(blog, blogDep, replacingBuildKit)
	select {
	case <-replace.began:
		t.Fatal("BuildKit was replaced while a build was running on the Build Node")
	case <-time.After(100 * time.Millisecond):
	}

	build.finish()
	<-shopDone
	select {
	case <-replace.began:
	case <-time.After(5 * time.Second):
		t.Fatal("BuildKit was never replaced once the build had ended")
	}
	docs := s.createApp("docs")
	docsDep := s.deploy(docs, "")
	docsDone := s.runQueuedInBackground()
	s.waitForDeploymentLog(docs, docsDep, "==> waiting for the Build Node to be brought up to date")
	if n := len(s.nodeBuilder.requests()); n != 1 {
		t.Errorf("%d builds ran on the Build Node by the end of BuildKit's replacement, want only the first", n)
	}

	close(replace.release)
	<-blogDone
	<-docsDone
	for app, dep := range map[string]string{shop: shopDep, blog: blogDep, docs: docsDep} {
		if got := s.deploymentStatus(app, dep); got != "live" {
			t.Errorf("a Deployment is %s, want live", got)
		}
	}
	if n := s.pinned.replaced(); n != 1 {
		t.Errorf("BuildKit was replaced %d times, want once", n)
	}
	inOrder(t, s.plainLog(blog, blogDep), replacingBuildKit, "==> building on the Build Node build-1")
}

func TestBuildKitOnItsPinIsLeftAlone(t *testing.T) {
	s := newSeam(t)
	s.readyBuildNode("build-1")
	app := s.createApp("shop")

	dep, status, failure := s.deployed(app)

	if status != "live" {
		t.Fatalf("the Deployment = %s %q, want live", status, failure)
	}
	if n := s.pinned.replaced(); n != 0 || strings.Contains(s.plainLog(app, dep), "bringing BuildKit") {
		t.Errorf("BuildKit was replaced %d times, want never: it runs its pin", n)
	}
}

// fakePinned stands in for the Build Node's pinned containers: on their
// pins until differ, and back on them as a replacement begins, as buildx
// rm takes BuildKit's container away.
type fakePinned struct {
	mu    sync.Mutex
	stale bool
	held  *heldReplacement
	count int
}

type heldReplacement struct {
	began, release chan struct{}
}

func (p *fakePinned) Stale(context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stale, nil
}

func (p *fakePinned) Replace(ctx context.Context) error {
	p.mu.Lock()
	stale, held := p.stale, p.held
	p.stale = false
	p.mu.Unlock()
	if !stale {
		return nil
	}
	if held != nil {
		close(held.began)
		select {
		case <-held.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count++
	return nil
}

// differ puts a pinned container on another image than its pin.
func (p *fakePinned) differ() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stale = true
}

// hold makes the next replacement wait until the test closes release.
func (p *fakePinned) hold() *heldReplacement {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = &heldReplacement{began: make(chan struct{}), release: make(chan struct{})}
	return p.held
}

// replaced is how many replacements have ended.
func (p *fakePinned) replaced() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count
}
