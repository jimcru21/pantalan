// Package github is the service.GitHub port over GitHub's REST API, with
// net/http and the standard library's RSA for the App's JWT.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Client calls GitHub's API at API.
type Client struct {
	API  string
	HTTP *http.Client
	Now  func() time.Time
}

func New() *Client {
	return &Client{API: "https://api.github.com", HTTP: &http.Client{Timeout: 30 * time.Second}, Now: time.Now}
}

func (c *Client) ConvertManifest(ctx context.Context, code string) (service.GitHubApp, error) {
	var out struct {
		ID      int64  `json:"id"`
		HTMLURL string `json:"html_url"`
		Owner   struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
		PEM           string `json:"pem"`
		WebhookSecret string `json:"webhook_secret"`
	}
	// No credential: the one-hour code is the credential. The client
	// secret in the answer is never kept.
	if err := c.call(ctx, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, &out); err != nil {
		return service.GitHubApp{}, err
	}
	return service.GitHubApp{
		ID: out.ID, URL: out.HTMLURL, AccountName: out.Owner.Login, AccountType: out.Owner.Type,
		PrivateKey: out.PEM, WebhookSecret: out.WebhookSecret,
	}, nil
}

func (c *Client) FindInstallation(ctx context.Context, appID int64, privateKey string) (service.GitHubInstallation, error) {
	jwt, err := c.appJWT(appID, privateKey)
	if err != nil {
		return service.GitHubInstallation{}, err
	}
	var out []struct {
		ID      int64  `json:"id"`
		HTMLURL string `json:"html_url"`
	}
	if err := c.call(ctx, http.MethodGet, "/app/installations", "Bearer "+jwt, nil, &out); err != nil {
		return service.GitHubInstallation{}, err
	}
	if len(out) == 0 {
		return service.GitHubInstallation{}, fmt.Errorf("installation of GitHub App %d: %w", appID, domain.ErrNotFound)
	}
	return service.GitHubInstallation{ID: out[0].ID, URL: out[0].HTMLURL}, nil
}

func (c *Client) InstallationToken(ctx context.Context, appID int64, privateKey string, installationID int64) (string, error) {
	jwt, err := c.appJWT(appID, privateKey)
	if err != nil {
		return "", err
	}
	var out struct {
		Token string `json:"token"`
	}
	path := "/app/installations/" + strconv.FormatInt(installationID, 10) + "/access_tokens"
	if err := c.call(ctx, http.MethodPost, path, "Bearer "+jwt, nil, &out); errors.Is(err, statusError(http.StatusNotFound)) {
		return "", fmt.Errorf("%w: %w", err, domain.ErrNotFound) // the installation is gone, or was made again
	} else if err != nil {
		return "", err
	}
	return out.Token, nil
}

// PublishedReleases asks without a credential for Pantalan's stable Releases.
func (c *Client) PublishedReleases(ctx context.Context, running string) ([]service.Release, error) {
	const path = "/repos/jimcru21/pantalan/releases"
	var releases []service.Release
	type policy struct {
		index int
		url   string
	}
	var policies []policy
	for page := 1; ; page++ {
		var out []struct {
			Tag        string `json:"tag_name"`
			Draft      bool   `json:"draft"`
			Prerelease bool   `json:"prerelease"`
			Assets     []struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
			} `json:"assets"`
		}
		if err := c.call(ctx, http.MethodGet, pagePath(path, page), "", nil, &out); err != nil {
			return nil, err
		}
		for _, r := range out {
			if r.Draft || r.Prerelease || !domain.IsRelease(r.Tag) {
				continue
			}
			release := service.Release{Tag: r.Tag}
			if domain.NewerRelease(r.Tag, running) {
				release.PolicyUnavailable = true
				for _, asset := range r.Assets {
					if asset.Name == "upgrade-path" {
						policies = append(policies, policy{len(releases), asset.URL})
						break
					}
				}
			}
			releases = append(releases, release)
		}
		if len(out) < perPage {
			break
		}
	}
	// Verify lower hops first so a slow later policy cannot hide the entry hop.
	slices.SortFunc(policies, func(a, b policy) int {
		if domain.NewerRelease(releases[a.index].Tag, releases[b.index].Tag) {
			return 1
		}
		if domain.NewerRelease(releases[b.index].Tag, releases[a.index].Tag) {
			return -1
		}
		return 0
	})
	for _, p := range policies {
		if ctx.Err() != nil {
			break
		}
		release := &releases[p.index]
		query, cancel := context.WithTimeout(ctx, 3*time.Second)
		from, bootstrap, err := c.releaseSources(query, release.Tag, p.url)
		cancel()
		if err == nil {
			release.From, release.Bootstrap, release.PolicyUnavailable = from, bootstrap, false
		}
	}
	return releases, nil
}

// A policy is one line: target, designated bootstrap, then accepted sources.
func (c *Client) releaseSources(ctx context.Context, tag, assetURL string) ([]string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return nil, false, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("download upgrade-path: %s", res.Status)
	}
	const limit = 16 << 10
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, false, err
	}
	line, _ := strings.CutSuffix(string(b), "\n")
	fields := strings.Split(line, " ")
	if len(b) > limit || len(fields) < 2 || fields[0] != tag ||
		!strings.HasPrefix(fields[1], "v0.") || !domain.IsRelease(fields[1]) {
		return nil, false, errors.New("invalid upgrade-path")
	}
	from := fields[2:]
	if tag == "v1.0.0" && !slices.Equal(from, fields[1:2]) {
		return nil, false, errors.New("v1.0.0 must accept only the designated v0.x baseline")
	}
	for i, source := range from {
		if !domain.NewerRelease(tag, source) || slices.Contains(from[:i], source) {
			return nil, false, errors.New("invalid source in upgrade-path")
		}
	}
	return from, tag == fields[1], nil
}

// perPage is the most GitHub answers per page.
const perPage = 100

func (c *Client) ListRepositories(ctx context.Context, token string) ([]domain.GitHubRepository, error) {
	repos := []domain.GitHubRepository{}
	for page := 1; ; page++ {
		var out struct {
			Repositories []struct {
				FullName      string `json:"full_name"`
				HTMLURL       string `json:"html_url"`
				DefaultBranch string `json:"default_branch"`
				Private       bool   `json:"private"`
			} `json:"repositories"`
		}
		if err := c.call(ctx, http.MethodGet, pagePath("/installation/repositories", page), "Bearer "+token, nil, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Repositories {
			repos = append(repos, domain.GitHubRepository{FullName: r.FullName, URL: r.HTMLURL, DefaultBranch: r.DefaultBranch, Private: r.Private})
		}
		if len(out.Repositories) < perPage {
			return repos, nil
		}
	}
}

func (c *Client) ListBranches(ctx context.Context, token, owner, repo string) ([]domain.GitHubBranch, error) {
	branches := []domain.GitHubBranch{}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/branches"
	for page := 1; ; page++ {
		var out []domain.GitHubBranch
		if err := c.call(ctx, http.MethodGet, pagePath(path, page), "Bearer "+token, nil, &out); err != nil {
			return nil, err
		}
		branches = append(branches, out...)
		if len(out) < perPage {
			return branches, nil
		}
	}
}

// pagePath is page of path's list, perPage at a time.
func pagePath(path string, page int) string {
	return path + "?per_page=" + strconv.Itoa(perPage) + "&page=" + strconv.Itoa(page)
}

// SetWebhook points the App's webhook at url, verifying TLS only when
// verifyTLS: the Dashboard certificate is self-signed, and only the
// Dashboard Domain is served a trusted Certificate.
func (c *Client) SetWebhook(ctx context.Context, appID int64, privateKey, url string, verifyTLS bool) error {
	jwt, err := c.appJWT(appID, privateKey)
	if err != nil {
		return err
	}
	insecure := "1"
	if verifyTLS {
		insecure = "0"
	}
	config := map[string]string{"url": url, "content_type": "json", "insecure_ssl": insecure}
	var out struct{}
	return c.call(ctx, http.MethodPatch, "/app/hook/config", "Bearer "+jwt, config, &out)
}

// call sends method path with auth as its Authorization (none when
// empty) and in as its JSON body (none when nil), and decodes the JSON
// answer into out. Its errors wrap
// service.ErrGitHub and say only the method, path, status and GitHub's
// message: never a header or the rest of the body.
func (c *Client) call(ctx context.Context, method, path, auth string, in, out any) error {
	var reqBody io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.API+path, reqBody)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "pantalan")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // the URL is the path again, with the host
		}
		return fmt.Errorf("%w: %s %s: %w", service.ErrGitHub, method, path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 10<<20))
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", service.ErrGitHub, method, path, err)
	}
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &e)
		if e.Message == "" {
			e.Message = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("%w: %s %s: %w %s", service.ErrGitHub, method, path, statusError(res.StatusCode), e.Message)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: %s %s: %w", service.ErrGitHub, method, path, err)
	}
	return nil
}

// statusError is the HTTP status GitHub answered an error with.
type statusError int

func (e statusError) Error() string { return strconv.Itoa(int(e)) }

// appJWT is the JWT that authenticates as the App: RS256, issued by the
// App ID, back-dated a minute against clock drift and good for nine,
// under GitHub's ten-minute limit.
func (c *Client) appJWT(appID int64, privateKey string) (string, error) {
	key, err := parseKey(privateKey)
	if err != nil {
		return "", fmt.Errorf("GitHub App %d's private key: %w", appID, err)
	}
	now := c.Now().Unix()
	claims, err := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 9*60, "iss": strconv.FormatInt(appID, 10)})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signed := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

// parseKey reads GitHub's PEM private key: PKCS #1, or PKCS #8.
func parseKey(s string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		return nil, errors.New("not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rsaKey, nil
}
