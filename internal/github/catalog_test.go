package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/klauspost/compress/snappy"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
)

const (
	fixtureCatalog    = `{"schemaVersion":1,"templates":[]}`
	fixtureCatalogTag = "catalog-v1.10.0"
	fixtureCatalogRef = "c5e17a62e06a1d201570249c61fae531e9244e1b"
	fixtureBundleURL  = "https://tmaproduction.blob.core.windows.net/test/catalog.sigstore.json"
)

func TestCatalogReleaseVerification(t *testing.T) {
	trust, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	alien, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fixtureCatalog)))
	for _, tc := range []struct {
		name  string
		alter string
		want  error
	}{
		{name: "matching release and signed asset"},
		{name: "matching release with v0.2 evidence", alter: "v0.2"},
		{name: "altered bytes", alter: "bytes", want: domain.ErrCatalogUnverified},
		{name: "wrong repository claim", alter: "repo", want: domain.ErrCatalogUnverified},
		{name: "wrong tag claim", alter: "tag", want: domain.ErrCatalogUnverified},
		{name: "wrong asset claim", alter: "asset", want: domain.ErrCatalogUnverified},
		{name: "wrong predicate type", alter: "predicate", want: domain.ErrCatalogUnverified},
		{name: "wrong tag object ID", alter: "ref", want: domain.ErrCatalogUnverified},
		{name: "wrong release signer", alter: "identity", want: domain.ErrCatalogUnverified},
		{name: "untrusted signing root", alter: "trust", want: domain.ErrCatalogUnverified},
		{name: "invalid signature", alter: "signature", want: domain.ErrCatalogUnverified},
		{name: "missing timestamp", alter: "timestamp", want: domain.ErrCatalogUnverified},
		{name: "missing evidence", alter: "evidence", want: domain.ErrCatalogUnverified},
		{name: "mutable newest release", alter: "mutable", want: domain.ErrCatalogUnverified},
		{name: "exact lookup returns another tag", alter: "release tag", want: domain.ErrCatalogUnverified},
		{name: "newest asset is missing", alter: "missing asset", want: domain.ErrCatalogDownload},
		{name: "asset exceeds claimed size", alter: "size", want: domain.ErrCatalogDownload},
		{name: "no stable release", alter: "no release", want: domain.ErrCatalogMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, tag, asset := "jimcru21/pantalan-templates", fixtureCatalogTag, "catalog.json"
			ref, identity, predicate := fixtureCatalogRef, "https://dotcom.releases.github.com", "https://in-toto.io/attestation/release/v0.1"
			body, signer := fixtureCatalog, trust
			switch tc.alter {
			case "v0.2":
				predicate = "https://in-toto.io/attestation/release/v0.2"
			case "repo":
				repo = "other/pantalan-templates"
			case "tag":
				tag = "catalog-v1.9.0"
			case "asset":
				asset = "other.json"
			case "predicate":
				predicate = "https://in-toto.io/attestation/release/v0.3"
			case "ref":
				ref = strings.Repeat("a", 40)
			case "identity":
				identity = "https://other.releases.github.com"
			case "trust":
				signer = alien
			case "bytes":
				body = strings.ReplaceAll(body, `"schemaVersion":1`, `"schemaVersion":2`)
			case "size":
				body += " "
			}
			statement := fmt.Appendf(nil, `{"_type":"https://in-toto.io/Statement/v1","predicateType":%q,"predicate":{"repository":%q,"tag":%q},"subject":[{"uri":"pkg:github/jimcru21/pantalan-templates@%s","digest":{"sha1":%q}},{"name":%q,"digest":{"sha256":%q}}]}`,
				predicate, repo, tag, fixtureCatalogTag, ref, asset, digest)
			signed := signedCatalogBundle(t, signer, identity, statement, tc.alter)
			c := CatalogReleases{
				trustedMaterial: func(context.Context) (root.TrustedMaterial, error) { return trust, nil },
				http: &http.Client{Transport: catalogFixtureTransport(func(r *http.Request) (string, string, int) {
					const repoPath = "/repos/jimcru21/pantalan-templates"
					const published = `"published_at":"2026-01-10T00:00:00Z"`
					switch r.URL.Path {
					case repoPath + "/releases":
						if tc.alter == "no release" {
							return `[]`, "", 200
						}
						if r.URL.Query().Get("page") == "2" {
							return `[{"tag_name":"catalog-v1.10.0",` + published + `}]`, "", 200
						}
						return `[{"tag_name":"catalog-v1.9.0",` + published + `},{"tag_name":"catalog-v2.0.0","draft":true,` + published + `},{"tag_name":"catalog-v3.0.0","prerelease":true,` + published + `},{"tag_name":"catalog-v4.0.0"},{"tag_name":"v5.0.0",` + published + `}]`,
							`<https://api.github.com/repositories/123/releases?per_page=100&page=2>; rel="next"`, 200
					case repoPath + "/releases/tags/" + fixtureCatalogTag:
						exact, asset := fixtureCatalogTag, "catalog.json"
						if tc.alter == "release tag" {
							exact = "catalog-v1.9.0"
						}
						if tc.alter == "missing asset" {
							asset = "not-catalog.json"
						}
						return fmt.Sprintf(`{"tag_name":%q,"immutable":%t,"assets":[{"name":%q,"size":%d}],`+published+`}`, exact, tc.alter != "mutable", asset, len(fixtureCatalog)), "", 200
					case "/jimcru21/pantalan-templates/releases/download/" + fixtureCatalogTag + "/catalog.json":
						if r.URL.Host != "github.com" {
							t.Fatalf("asset host = %q", r.URL.Host)
						}
						return body, "", 200
					case repoPath + "/git/ref/tags/" + fixtureCatalogTag:
						return fmt.Sprintf(`{"object":{"sha":%q}}`, fixtureCatalogRef), "", 200
					case repoPath + "/attestations/sha1:" + fixtureCatalogRef:
						if r.URL.Query().Get("predicate_type") != "release" {
							t.Fatalf("attestation query = %s", r.URL.RawQuery)
						}
						if tc.alter == "evidence" {
							return `{"attestations":[]}`, "", 200
						}
						return fmt.Sprintf(`{"attestations":[{"initiator":"github","bundle":null,"bundle_url":%q}]}`, fixtureBundleURL), "", 200
					case "/test/catalog.sigstore.json":
						return string(snappy.Encode(nil, signed)), "", 200
					default:
						t.Fatalf("unexpected upstream request (no fallback): %s", r.URL)
						return "", "", 404
					}
				})},
			}
			snapshot, err := c.FetchCatalog(t.Context(), "")
			if !errors.Is(err, tc.want) {
				t.Fatalf("FetchCatalog error = %v, want %v", err, tc.want)
			}
			if tc.want == nil {
				if snapshot.Tag != fixtureCatalogTag || snapshot.Repository != "jimcru21/pantalan-templates" || snapshot.SHA256 != digest || !bytes.Equal(snapshot.Bytes, []byte(fixtureCatalog)) {
					t.Fatalf("verified snapshot = %+v", snapshot)
				}
			} else if snapshot.Bytes != nil {
				t.Fatalf("returned unaccepted bytes: %q", snapshot.Bytes)
			}
		})
	}
}

func signedCatalogBundle(t *testing.T, signer *ca.VirtualSigstore, identity string, statement []byte, alteration string) []byte {
	t.Helper()
	entity, err := signer.Attest(identity, "https://issuer.example.test", statement)
	if err != nil {
		t.Fatal(err)
	}
	verification, err := entity.VerificationContent()
	if err != nil {
		t.Fatal(err)
	}
	signature, err := entity.SignatureContent()
	if err != nil {
		t.Fatal(err)
	}
	timestamps, err := entity.Timestamps()
	if err != nil {
		t.Fatal(err)
	}
	if alteration == "timestamp" {
		timestamps = nil
	}
	sig := signature.Signature()
	if alteration == "signature" {
		sig[0] ^= 1
	}
	var signedTimestamps []map[string][]byte
	for _, ts := range timestamps {
		signedTimestamps = append(signedTimestamps, map[string][]byte{"signedTimestamp": ts})
	}
	data, err := json.Marshal(map[string]any{
		"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json",
		"verificationMaterial": map[string]any{
			"certificate":               map[string][]byte{"rawBytes": verification.Certificate().Raw},
			"timestampVerificationData": map[string]any{"rfc3161Timestamps": signedTimestamps},
		},
		"dsseEnvelope": map[string]any{
			"payloadType": "application/vnd.in-toto+json",
			"payload":     statement,
			"signatures":  []map[string][]byte{{"sig": sig}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type catalogFixtureTransport func(*http.Request) (body string, link string, status int)

func (f catalogFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, link, status := f(req)
	h := make(http.Header)
	if link != "" {
		h.Set("Link", link)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}
