package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	aliceShop = domain.GitHubRepository{FullName: "alice/shop", URL: "https://github.com/alice/shop", DefaultBranch: "main", Private: true}
	aliceBlog = domain.GitHubRepository{FullName: "alice/blog", URL: "https://github.com/alice/blog", DefaultBranch: "trunk"}
)

// connectInstalled connects aliceApp, installed as installation 7.
func (s *seam) connectInstalled() connection {
	s.t.Helper()
	s.github.install(aliceApp.ID, 7, "https://github.com/settings/installations/7")
	return s.connect(withToken(adminToken), aliceApp)
}

// list GETs path as the Admin and decodes a 200 answer.
func list[T any](s *seam, path string) []T {
	s.t.Helper()
	got := s.get(path, withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET %s: %d %s", path, got.status, got.body)
	}
	return decode[[]T](s.t, got)
}

func TestAConnectionsRepositoriesAreAskedFromGitHubEachTimeWithAFreshToken(t *testing.T) {
	s := newSeam(t)
	c := s.connectInstalled()
	path := "/api/v1/github-connections/" + c.ID + "/repositories"
	s.github.setRepos(7, aliceShop)

	got := s.get(path, withToken(adminToken))

	if want := `[{"full_name":"alice/shop","url":"https://github.com/alice/shop","default_branch":"main","private":true}]`; got.status != http.StatusOK || got.body != want+"\n" {
		t.Errorf("%d %s, want 200 %s", got.status, got.body, want)
	}
	s.github.setRepos(7, aliceShop, aliceBlog)
	if repos := list[domain.GitHubRepository](s, path); len(repos) != 2 || repos[1] != aliceBlog {
		t.Errorf("after GitHub's list changed: %+v, want shop and blog", repos)
	}
	if tokens := s.github.usedTokens(); len(tokens) != 2 || tokens[0] == tokens[1] {
		t.Errorf("tokens used = %q, want a new one each time", tokens)
	}
}

func TestARepositorysBranchesAreAskedFromGitHubEachTimeWithAFreshToken(t *testing.T) {
	s := newSeam(t)
	c := s.connectInstalled()
	path := "/api/v1/github-connections/" + c.ID + "/repositories/alice/shop/branches"
	s.github.setRepos(7, aliceShop)
	s.github.setBranches("alice/shop", "main", "dev")

	got := s.get(path, withToken(adminToken))

	if want := `[{"name":"main"},{"name":"dev"}]`; got.status != http.StatusOK || got.body != want+"\n" {
		t.Errorf("%d %s, want 200 %s", got.status, got.body, want)
	}
	s.github.setBranches("alice/shop", "main", "dev", "release")
	if branches := list[domain.GitHubBranch](s, path); len(branches) != 3 {
		t.Errorf("after GitHub's branches changed: %+v, want 3", branches)
	}
	if tokens := s.github.usedTokens(); len(tokens) != 2 || tokens[0] == tokens[1] {
		t.Errorf("tokens used = %q, want a new one each time", tokens)
	}
}

func TestAConnectionNotInstalledYetListsNoRepositories(t *testing.T) {
	s := newSeam(t)
	c := s.connect(withToken(adminToken), aliceApp)

	if repos := list[domain.GitHubRepository](s, "/api/v1/github-connections/"+c.ID+"/repositories"); len(repos) != 0 {
		t.Errorf("repos = %+v, want none", repos)
	}
}

func TestListingThroughAnUnknownConnectionIsNotFound(t *testing.T) {
	s := newSeam(t)
	for _, path := range []string{
		"/api/v1/github-connections/nosuch/repositories",
		"/api/v1/github-connections/nosuch/repositories/alice/shop/branches",
	} {
		if got := s.get(path, withToken(adminToken)); got.status != http.StatusNotFound {
			t.Errorf("GET %s: %d %s, want 404", path, got.status, got.body)
		}
	}
}

func TestListingWhenGitHubFailsAnswers502WithGitHubsMessage(t *testing.T) {
	s := newSeam(t)
	c := s.connectInstalled()
	s.github.setRepos(7, aliceShop)

	got := s.get("/api/v1/github-connections/"+c.ID+"/repositories/alice/secret/branches", withToken(adminToken))
	if got.status != http.StatusBadGateway || !strings.Contains(got.body, "404 Not Found") {
		t.Errorf("branches of a repo it can't read: %d %s, want 502 with GitHub's 404", got.status, got.body)
	}

	s.github.fail("GET /installation/repositories: 503 Service Unavailable")
	got = s.get("/api/v1/github-connections/"+c.ID+"/repositories", withToken(adminToken))
	if got.status != http.StatusBadGateway || !strings.Contains(got.body, "503 Service Unavailable") {
		t.Errorf("GitHub down: %d %s, want 502 with GitHub's message", got.status, got.body)
	}
}
