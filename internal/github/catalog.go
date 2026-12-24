package github

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/snappy"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/theupdateframework/go-tuf/v2/metadata"
	"golang.org/x/mod/semver"
)

const (
	catalogRepository = "jimcru21/pantalan-templates"
	catalogAPI        = "https://api.github.com/repos/" + catalogRepository
	catalogAsset      = "catalog.json"
	releaseIdentity   = "https://dotcom.releases.github.com"
	githubTUFMirror   = "https://tuf-repo.github.com"
	maxGitHubResponse = 2 << 20
)

// GitHub's TUF bootstrap root from github.com/cli/cli v2.106.1, not the public-good Sigstore root.
//
//go:embed catalog-tuf-root.json
var githubTUFRoot []byte

var stableCatalogTag = regexp.MustCompile(`^catalog-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// CatalogReleases reads the official public repository without GitHub Connection credentials.
type CatalogReleases struct {
	http            *http.Client
	trustedMaterial func(context.Context) (root.TrustedMaterial, error)
}

func NewCatalogReleases(tufCache string) *CatalogReleases {
	c := &CatalogReleases{http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !catalogHTTPS(req.URL) {
			return http.ErrUseLastResponse
		}
		switch req.URL.Host {
		case "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com", "tmaproduction.blob.core.windows.net", "tuf-repo.github.com":
			return nil
		default:
			return http.ErrUseLastResponse
		}
	}}}
	c.trustedMaterial = func(ctx context.Context) (root.TrustedMaterial, error) {
		opts := tuf.DefaultOptions().WithRoot(githubTUFRoot).WithRepositoryBaseURL(githubTUFMirror).WithCachePath(tufCache).WithCacheValidity(1).WithContext(ctx)
		// Use the same context and response bounds for trust metadata as for releases.
		opts.WithFetcher(catalogTUFFetcher{ctx, c})
		client, err := tuf.New(opts)
		if err != nil {
			return nil, err
		}
		return root.GetTrustedRoot(client)
	}
	return c
}

type catalogTUFFetcher struct {
	ctx    context.Context
	client *CatalogReleases
}

func (f catalogTUFFetcher) DownloadFile(target string, maxLength int64, _ time.Duration) ([]byte, error) {
	data, _, err := f.client.get(f.ctx, target, "application/octet-stream", min(maxLength, maxGitHubResponse))
	return data, err
}

type catalogRelease struct {
	Tag         string     `json:"tag_name"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	Immutable   bool       `json:"immutable"`
	PublishedAt *time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

func (r catalogRelease) stable() bool {
	return !r.Draft && !r.Prerelease && r.PublishedAt != nil && stableCatalogTag.MatchString(r.Tag)
}

func (c *CatalogReleases) FetchCatalog(ctx context.Context, cachedTag string) (domain.CatalogSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tag, err := c.latestCatalogTag(ctx)
	if err != nil {
		return domain.CatalogSnapshot{}, err
	}
	var release catalogRelease
	if _, err := c.getJSON(ctx, catalogAPI+"/releases/tags/"+tag, &release); err != nil {
		return domain.CatalogSnapshot{}, fmt.Errorf("%w: %w", domain.ErrCatalogUnverified, err)
	}
	if release.Tag != tag || !release.stable() || !release.Immutable {
		return domain.CatalogSnapshot{}, domain.ErrCatalogUnverified
	}
	snapshot := domain.CatalogSnapshot{Repository: catalogRepository, Tag: tag}
	if tag == cachedTag {
		return snapshot, nil
	}
	var size int64
	for _, asset := range release.Assets {
		if asset.Name != catalogAsset {
			continue
		}
		if size != 0 || asset.Size <= 0 || asset.Size > domain.MaxCatalogBytes {
			return domain.CatalogSnapshot{}, domain.ErrCatalogDownload
		}
		size = asset.Size
	}
	if size == 0 {
		return domain.CatalogSnapshot{}, domain.ErrCatalogDownload
	}
	data, _, err := c.get(ctx, "https://github.com/"+catalogRepository+"/releases/download/"+tag+"/"+catalogAsset, "application/octet-stream", size)
	if err != nil {
		return domain.CatalogSnapshot{}, fmt.Errorf("%w: %w", domain.ErrCatalogDownload, err)
	}
	digest := sha256.Sum256(data)
	snapshot.SHA256 = hex.EncodeToString(digest[:])
	if err := c.verifyCatalog(ctx, tag, snapshot.SHA256); err != nil {
		return domain.CatalogSnapshot{}, fmt.Errorf("%w: %w", domain.ErrCatalogUnverified, err)
	}
	snapshot.Bytes = data
	return snapshot, nil
}

func (c *CatalogReleases) latestCatalogTag(ctx context.Context) (string, error) {
	const releases = catalogAPI + "/releases"
	var tag string
	err := forCatalogPages(releases+"?per_page=100", func(page string) (http.Header, error) {
		var candidates []catalogRelease
		header, err := c.getJSON(ctx, page, &candidates)
		if err != nil {
			return nil, err
		}
		for _, release := range candidates {
			if release.stable() && semver.Compare(strings.TrimPrefix(release.Tag, "catalog-"), strings.TrimPrefix(tag, "catalog-")) > 0 {
				tag = release.Tag
			}
		}
		return header, nil
	})
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrCatalogDiscovery, err)
	}
	if tag == "" {
		return "", domain.ErrCatalogMissing
	}
	return tag, nil
}

func (c *CatalogReleases) verifyCatalog(ctx context.Context, tag, digest string) error {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if _, err := c.getJSON(ctx, catalogAPI+"/git/ref/tags/"+tag, &ref); err != nil {
		return err
	}
	refDigest, err := hex.DecodeString(ref.Object.SHA)
	if err != nil {
		return err
	}
	var algorithm string
	switch len(refDigest) {
	case 20:
		algorithm = "sha1"
	case 32:
		algorithm = "sha256"
	default:
		return fmt.Errorf("invalid GitHub tag object ID")
	}
	endpoint := catalogAPI + "/attestations/" + algorithm + ":" + ref.Object.SHA + "?predicate_type=release&per_page=100"
	var verifier *verify.Verifier
	return forCatalogPages(endpoint, func(page string) (http.Header, error) {
		var evidence struct {
			Attestations []struct {
				Bundle    json.RawMessage `json:"bundle"`
				BundleURL string          `json:"bundle_url"`
				Initiator string          `json:"initiator"`
			} `json:"attestations"`
		}
		header, err := c.getJSON(ctx, page, &evidence)
		if err != nil {
			return nil, err
		}
		for _, attestation := range evidence.Attestations {
			if attestation.Initiator != "github" {
				continue
			}
			b, err := c.catalogBundle(ctx, attestation.Bundle, attestation.BundleURL)
			if err != nil {
				continue
			}
			if verifier == nil {
				trusted, err := c.trustedMaterial(ctx)
				if err != nil {
					return nil, err
				}
				verifier, err = verify.NewVerifier(trusted, verify.WithSignedTimestamps(1))
				if err != nil {
					return nil, err
				}
			}
			if verifyCatalogBundle(verifier, b, algorithm, refDigest, tag, digest) {
				return nil, nil
			}
		}
		if nextCatalogPage(header) == "" {
			return nil, fmt.Errorf("no matching signed GitHub release evidence")
		}
		return header, nil
	})
}

func verifyCatalogBundle(verifier *verify.Verifier, b *bundle.Bundle, algorithm string, ref []byte, tag, digest string) bool {
	identity, err := verify.NewShortCertificateIdentity("", ".*", releaseIdentity, "")
	if err != nil {
		return false
	}
	result, err := verifier.Verify(b, verify.NewPolicy(verify.WithArtifactDigest(algorithm, ref), verify.WithCertificateIdentity(identity)))
	if err != nil {
		return false
	}
	statement := result.Statement
	switch statement.GetPredicateType() {
	case "https://in-toto.io/attestation/release/v0.1", "https://in-toto.io/attestation/release/v0.2":
	default:
		return false
	}
	if statement.GetPredicate().GetFields()["repository"].GetStringValue() != catalogRepository || statement.GetPredicate().GetFields()["tag"].GetStringValue() != tag {
		return false
	}
	for _, subject := range statement.GetSubject() {
		if subject.GetName() == catalogAsset && subject.GetDigest()["sha256"] == digest {
			return true
		}
	}
	return false
}

func (c *CatalogReleases) catalogBundle(ctx context.Context, data []byte, bundleURL string) (*bundle.Bundle, error) {
	if bundleURL != "" {
		u, err := url.Parse(bundleURL)
		if err != nil || !catalogHTTPS(u) || u.Host != "tmaproduction.blob.core.windows.net" {
			return nil, fmt.Errorf("unexpected GitHub bundle URL")
		}
		compressed, _, err := c.get(ctx, bundleURL, "application/octet-stream", maxGitHubResponse)
		if err != nil {
			return nil, err
		}
		size, err := snappy.DecodedLen(compressed)
		if err != nil || size > maxGitHubResponse {
			return nil, fmt.Errorf("invalid GitHub bundle size")
		}
		data, err = snappy.Decode(nil, compressed)
		if err != nil {
			return nil, err
		}
	}
	var decoded bundle.Bundle
	if err := json.Unmarshal(data, &decoded); err != nil || !decoded.MinVersion("0.2") || decoded.GetDsseEnvelope().GetPayloadType() != "application/vnd.in-toto+json" {
		return nil, fmt.Errorf("invalid GitHub release bundle")
	}
	return &decoded, nil
}

func catalogHTTPS(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && u.Fragment == ""
}

func (c *CatalogReleases) getJSON(ctx context.Context, target string, out any) (http.Header, error) {
	data, header, err := c.get(ctx, target, "application/vnd.github+json", maxGitHubResponse)
	if err != nil {
		return nil, err
	}
	return header, json.Unmarshal(data, out)
}

func (c *CatalogReleases) get(ctx context.Context, target, accept string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", accept)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &metadata.ErrDownloadHTTP{StatusCode: resp.StatusCode, URL: target}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("GitHub response exceeded size limit")
	}
	return data, resp.Header, err
}

func forCatalogPages(first string, read func(string) (http.Header, error)) error {
	base, err := url.Parse(first)
	if err != nil {
		return err
	}
	for range 10 {
		header, err := read(base.String())
		if err != nil {
			return err
		}
		next := nextCatalogPage(header)
		if next == "" {
			return nil
		}
		u, err := url.Parse(next)
		if err != nil || !catalogHTTPS(u) || u.Host != base.Host || u.RawQuery == "" {
			return fmt.Errorf("invalid GitHub pagination")
		}
		// GitHub can emit a numeric repository path. Use only its cursor,
		// keeping subsequent requests on the original repository endpoint.
		base.RawQuery = u.RawQuery
	}
	return fmt.Errorf("GitHub pagination limit exceeded")
}

var nextCatalogLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextCatalogPage(header http.Header) string {
	for _, link := range header.Values("Link") {
		if match := nextCatalogLink.FindStringSubmatch(link); match != nil {
			return match[1]
		}
	}
	return ""
}
