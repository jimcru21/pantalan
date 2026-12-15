package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// stateLifetime is how long a manifest's state stays usable; GitHub gives
// the whole manifest flow the same hour.
const stateLifetime = time.Hour

// GitHubService connects GitHub accounts through GitHub's manifest flow
// and keeps their GitHub Connections.
type GitHubService struct {
	conns    GitHubConnections
	github   GitHub
	hostname string
	trusted  func(host string) bool
	now      func() time.Time

	mu     sync.Mutex
	states map[string]pendingState // single-use, in memory only
}

// pendingState is a manifest handed out and not used yet.
type pendingState struct {
	caller    string
	dashboard string
	expires   time.Time
}

type GitHubDeps struct {
	Connections GitHubConnections
	GitHub      GitHub
	Hostname    string // the Node's, for the App's name
	// Trusted reports whether the Dashboard is served at host (with its
	// port, if any) with a Certificate a TLS client trusts: GitHub
	// verifies TLS for a webhook there. nil trusts none.
	Trusted func(host string) bool
	Now     func() time.Time
}

func NewGitHubService(d GitHubDeps) *GitHubService {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Trusted == nil {
		d.Trusted = func(string) bool { return false }
	}
	return &GitHubService{conns: d.Connections, github: d.GitHub, hostname: d.Hostname, trusted: d.Trusted, now: d.Now, states: map[string]pendingState{}}
}

// A GitHub login: letters, digits and single dashes, at most 39.
var githubLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// Manifest returns the manifest of a new GitHub App for organization (""
// for the signed-in GitHub user's own account), the GitHub address to post
// it to, and its state. The state is good once, for an hour, and only for
// caller, the session or credential that asked. dashboardURL is the
// Dashboard's own https address, which GitHub sends the browser back to.
func (s *GitHubService) Manifest(caller, organization, dashboardURL string) (postURL string, m domain.GitHubManifest, state string, err error) {
	base, err := dashboardBase(dashboardURL)
	if err != nil {
		return "", m, "", err
	}
	postURL = "https://github.com/settings/apps/new"
	if organization != "" {
		if !githubLogin.MatchString(organization) {
			return "", m, "", domain.InvalidField("organization", "organization must be a GitHub organization's name")
		}
		postURL = "https://github.com/organizations/" + organization + "/settings/apps/new"
	}
	state = rand.Text()
	now := s.now()
	s.mu.Lock()
	for k, p := range s.states {
		if !now.Before(p.expires) {
			delete(s.states, k)
		}
	}
	s.states[state] = pendingState{caller: caller, dashboard: base, expires: now.Add(stateLifetime)}
	s.mu.Unlock()

	m = domain.GitHubManifest{
		Name:               s.appName(),
		URL:                base,
		HookAttributes:     domain.GitHubHook{URL: base + "/webhooks/github", Active: true},
		RedirectURL:        base + "/github-connections/created",
		SetupURL:           base + "/github-connections",
		Public:             false,
		DefaultPermissions: map[string]string{"contents": "read", "metadata": "read"},
		DefaultEvents:      []string{"push"},
	}
	return postURL + "?state=" + url.QueryEscape(state), m, state, nil
}

// appName is pantalan-<hostname>-<4 random characters>. GitHub refuses an
// App name over 34 characters, so a long hostname is cut.
func (s *GitHubService) appName() string {
	host := s.hostname
	if len(host) > 20 {
		host = host[:20]
	}
	return "pantalan-" + host + "-" + strings.ToLower(rand.Text()[:4])
}

// dashboardBase is the Dashboard's https address, scheme and host only.
func dashboardBase(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return "", domain.InvalidField("dashboard_url", "dashboard_url must be the Dashboard's https:// address, with no path")
	}
	return "https://" + u.Host, nil
}

// hostOf is base's host, with its port if it has one; base is what
// dashboardBase returns.
func hostOf(base string) string { return strings.TrimPrefix(base, "https://") }

// Connect saves the GitHub Connection of the App GitHub created from the
// manifest state was handed out with, given the code GitHub returned. It
// replaces any Connection of the same account.
func (s *GitHubService) Connect(ctx context.Context, caller, code, state string) (domain.GitHubConnection, error) {
	s.mu.Lock()
	p, ok := s.states[state]
	delete(s.states, state)
	s.mu.Unlock()
	if !ok || p.caller != caller || !s.now().Before(p.expires) {
		return domain.GitHubConnection{}, domain.InvalidField("state", "this GitHub connect link has expired or was started elsewhere: connect again")
	}
	if code == "" {
		return domain.GitHubConnection{}, domain.InvalidField("code", "code is required")
	}
	app, err := s.github.ConvertManifest(ctx, code)
	if err != nil {
		return domain.GitHubConnection{}, err
	}
	c := domain.GitHubConnection{
		ID:            domain.NewID(),
		AccountName:   app.AccountName,
		AccountType:   app.AccountType,
		AppID:         app.ID,
		AppURL:        app.URL,
		WebhookURL:    p.dashboard + "/webhooks/github",
		PrivateKey:    app.PrivateKey,
		WebhookSecret: app.WebhookSecret,
		CreatedAt:     s.now().UTC(),
	}
	// Best effort: the App exists on GitHub now, so the Connection is
	// saved either way; "Send pushes to this address" sets it again.
	_ = s.github.SetWebhook(ctx, c.AppID, c.PrivateKey, c.WebhookURL, s.trusted(hostOf(p.dashboard)))
	if inst, err := s.github.FindInstallation(ctx, c.AppID, c.PrivateKey); err == nil {
		c.InstallationID, c.InstallationURL = inst.ID, inst.URL
	} // not installed yet is the usual case here; the list asks again
	if err := s.conns.SaveGitHubConnection(ctx, c); err != nil {
		return domain.GitHubConnection{}, err
	}
	return c, nil
}

// List returns every GitHub Connection with its installation as GitHub
// has it now: the installation is always asked from GitHub, so one made
// since, or one removed on GitHub (a stale ID), shows as it is. While
// GitHub can't be asked, a Connection shows as last seen.
func (s *GitHubService) List(ctx context.Context) ([]domain.GitHubConnection, error) {
	conns, err := s.conns.ListGitHubConnections(ctx)
	if err != nil {
		return nil, err
	}
	for i, c := range conns {
		inst, err := s.github.FindInstallation(ctx, c.AppID, c.PrivateKey)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			inst = GitHubInstallation{}
		case err != nil:
			continue
		}
		if inst.ID == c.InstallationID && inst.URL == c.InstallationURL {
			continue
		}
		if err := s.conns.SetGitHubInstallation(ctx, c.ID, inst); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("github connection %s: %w", c.ID, err)
		}
		conns[i].InstallationID, conns[i].InstallationURL = inst.ID, inst.URL
	}
	return conns, nil
}

// SetWebhookURL points the webhook of the Connection id's App at the
// Dashboard at dashboardURL (its https address, as for Manifest), for
// when the Dashboard has moved. Nothing is saved when GitHub refuses.
func (s *GitHubService) SetWebhookURL(ctx context.Context, id, dashboardURL string) (domain.GitHubConnection, error) {
	base, err := dashboardBase(dashboardURL)
	if err != nil {
		return domain.GitHubConnection{}, err
	}
	c, err := s.conns.GetGitHubConnection(ctx, id)
	if err != nil {
		return domain.GitHubConnection{}, err
	}
	c.WebhookURL = base + "/webhooks/github"
	if err := s.github.SetWebhook(ctx, c.AppID, c.PrivateKey, c.WebhookURL, s.trusted(hostOf(base))); err != nil {
		return domain.GitHubConnection{}, err
	}
	return c, s.conns.SetGitHubWebhookURL(ctx, id, c.WebhookURL)
}

// WebhookSecret is the webhook secret of the Connection whose GitHub App
// is appID, or "" when no Connection has that App.
func (s *GitHubService) WebhookSecret(ctx context.Context, appID int64) (string, error) {
	c, err := s.conns.GitHubConnectionOfApp(ctx, appID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return c.WebhookSecret, err
}

// Repositories returns, as GitHub has them now, the repos the Connection
// with ID id can read: none while it isn't installed.
func (s *GitHubService) Repositories(ctx context.Context, id string) ([]domain.GitHubRepository, error) {
	token, err := s.token(ctx, id)
	if err != nil || token == "" {
		return []domain.GitHubRepository{}, err
	}
	return s.github.ListRepositories(ctx, token)
}

// Branches returns, as GitHub has them now, the branches of owner/repo,
// read through the Connection with ID id: none while it isn't installed.
func (s *GitHubService) Branches(ctx context.Context, id, owner, repo string) ([]domain.GitHubBranch, error) {
	token, err := s.token(ctx, id)
	if err != nil || token == "" {
		return []domain.GitHubBranch{}, err
	}
	return s.github.ListBranches(ctx, token, owner, repo)
}

// token is a new token of the Connection with ID id, or "" while it isn't
// installed. It returns domain.ErrNotFound when there is no such Connection.
func (s *GitHubService) token(ctx context.Context, id string) (string, error) {
	c, err := s.conns.GetGitHubConnection(ctx, id)
	if err != nil {
		return "", err
	}
	return s.mint(ctx, c)
}

// OwnerToken is a new token of the GitHub Connection of the account
// owner (case aside), or "" when it has none or it isn't installed.
func (s *GitHubService) OwnerToken(ctx context.Context, owner string) (string, error) {
	conns, err := s.conns.ListGitHubConnections(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range conns {
		if strings.EqualFold(c.AccountName, owner) {
			return s.mint(ctx, c)
		}
	}
	return "", nil
}

// mint is a new token of c, or "" while it isn't installed. When c has
// no installation yet (installed since, unseen), or GitHub no longer
// knows it (removed, or the App installed again), the installation is
// asked again, saved, and minted once more.
func (s *GitHubService) mint(ctx context.Context, c domain.GitHubConnection) (string, error) {
	if c.InstallationID != 0 {
		token, err := s.github.InstallationToken(ctx, c.AppID, c.PrivateKey, c.InstallationID)
		if !errors.Is(err, domain.ErrNotFound) {
			return token, err
		}
	}
	inst, err := s.github.FindInstallation(ctx, c.AppID, c.PrivateKey)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		inst = GitHubInstallation{}
	case err != nil:
		return "", err
	}
	if err := s.conns.SetGitHubInstallation(ctx, c.ID, inst); err != nil {
		return "", err
	}
	if inst.ID == 0 {
		return "", nil
	}
	return s.github.InstallationToken(ctx, c.AppID, c.PrivateKey, inst.ID)
}

// Delete forgets the Connection. The App stays on GitHub: only its owner
// can delete it there.
func (s *GitHubService) Delete(ctx context.Context, id string) error {
	return s.conns.DeleteGitHubConnection(ctx, id)
}
