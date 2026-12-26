// Package letsencrypt gets Domains their Certificates from Let's Encrypt,
// with autocert: one Manager per certificate authority, each caching its
// Certificates, private keys and ACME account key in its own directory
// (ADR 0006). It also keeps the Cloudflare Origin CA Certificates
// Pantalan has signed, in a directory of their own (see origin.go). It also supplies the HTTPS listener's certificate lookup,
// which answers the tls-alpn-01 challenge. Only a hand check against
// Let's Encrypt staging covers the ACME conversation: CI has no ACME
// server.
//
// http-01 is not offered: autocert tries tls-alpn-01 first and, if it
// fails, http-01 in the same request, so one request could cost two of
// Let's Encrypt's 5 failed validations per hostname per hour, and the
// retry schedule would break that limit. A Domain whose port 443 Let's
// Encrypt can't reach is one visitors can't reach either, once its plain
// HTTP is sent to HTTPS.
package letsencrypt

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
)

const stagingDirectory = "https://acme-staging-v02.api.letsencrypt.org/directory"

// Domains says which Certificate each hostname gets.
type Domains interface {
	// Lookup is the authority whose issued Certificate the HTTPS listener
	// serves for hostname, and false when it serves none.
	Lookup(hostname string) (authority domain.CertificateAuthority, issued bool)
	// Requested is the authority hostname gets its Certificate from,
	// AuthorityNone when it is to get none.
	Requested(hostname string) domain.CertificateAuthority
}

// Authorities is Let's Encrypt, its staging environment, and the files
// of Cloudflare Origin CA.
type Authorities struct {
	dataDir  string
	managers map[domain.CertificateAuthority]*autocert.Manager
	origin   autocert.DirCache
	domains  Domains

	mu       sync.Mutex
	failedAt map[string]time.Time        // by authority and hostname
	served   map[string]*tls.Certificate // Origin CA's, by hostname, once read
}

// autocert answers a request made within a minute of a failed one with
// "missing certificate", without asking the authority again.
const failureRemembered = time.Minute + time.Second

// New keeps each authority's files under dataDir/certs/<authority>, and asks
// domains which hostnames it may request and serve a Certificate for.
func New(dataDir string, domains Domains) *Authorities {
	a := &Authorities{dataDir: dataDir, managers: map[domain.CertificateAuthority]*autocert.Manager{}, domains: domains, failedAt: map[string]time.Time{}, served: map[string]*tls.Certificate{}}
	a.origin = a.cache(domain.AuthorityCloudflareOriginCA)
	for authority, url := range map[domain.CertificateAuthority]string{
		domain.AuthorityLetsEncrypt:        autocert.DefaultACMEDirectory,
		domain.AuthorityLetsEncryptStaging: stagingDirectory,
	} {
		a.managers[authority] = &autocert.Manager{
			Prompt: autocert.AcceptTOS, // no contact email: none is sent
			Cache:  lockedCache{DirCache: a.cache(authority), dataDir: dataDir},
			HostPolicy: func(_ context.Context, host string) error {
				if domains.Requested(host) != authority {
					return fmt.Errorf("%s gets no Certificate from %s", host, authority)
				}
				return nil
			},
			Client: &acme.Client{DirectoryURL: url},
		} // never its HTTPHandler: that turns http-01 on (see the package doc)
	}
	return a
}

func (a *Authorities) cache(authority domain.CertificateAuthority) autocert.DirCache {
	return autocert.DirCache(filepath.Join(a.dataDir, "certs", string(authority)))
}

// lockedCache serializes local mutations, not ACME network activity.
type lockedCache struct {
	autocert.DirCache
	dataDir string
}

func (c lockedCache) Put(ctx context.Context, key string, data []byte) error {
	release, err := installationstate.Lock(ctx, c.dataDir)
	if err != nil {
		return err
	}
	defer release()
	// DirCache can return on cancellation while its filesystem work is still running.
	return c.DirCache.Put(context.WithoutCancel(ctx), key, data)
}

func (c lockedCache) Delete(ctx context.Context, key string) error {
	release, err := installationstate.Lock(ctx, c.dataDir)
	if err != nil {
		return err
	}
	defer release()
	return c.DirCache.Delete(context.WithoutCancel(ctx), key)
}

// Obtain requests hostname's Certificate from authority, unless it is
// held already, and returns when it expires.
func (a *Authorities) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	m, ok := a.managers[authority]
	if !ok {
		return time.Time{}, fmt.Errorf("no certificate authority %q", authority)
	}
	// A retry right after a failure would get autocert's remembered
	// failure: wait it out so the authority is asked again.
	key := string(authority) + " " + hostname
	a.mu.Lock()
	wait := time.Until(a.failedAt[key].Add(failureRemembered))
	a.mu.Unlock()
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return time.Time{}, ctx.Err()
		}
	}
	// autocert issues on a handshake only: make one up, from a client that
	// takes the ECDSA Certificate browsers get.
	cert, err := m.GetCertificate(&tls.ClientHelloInfo{
		ServerName:       hostname,
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
		CipherSuites:     []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
	})
	if err != nil {
		a.mu.Lock()
		a.failedAt[key] = time.Now()
		a.mu.Unlock()
		return time.Time{}, explain(ctx, m.Client, err)
	}
	return cert.Leaf.NotAfter, nil
}

var authorizationURL = regexp.MustCompile(`unable to satisfy "([^"]+)"`)

// explain swaps autocert's "no viable challenge type found", which it
// returns once every challenge has failed, for the authority's own reason
// (DNS, firewall, ...), read back from the failed authorization.
// shortcut: parses autocert's error text; if its wording changes, the
// Admin sees autocert's error as is.
func explain(ctx context.Context, client *acme.Client, err error) error {
	m := authorizationURL.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	z, zerr := client.GetAuthorization(ctx, m[1])
	if zerr != nil {
		return err
	}
	for _, c := range z.Challenges {
		var problem *acme.Error
		if errors.As(c.Error, &problem) && problem.Detail != "" {
			return fmt.Errorf("%s challenge failed: %s", c.Type, problem.Detail)
		}
		if c.Error != nil {
			return fmt.Errorf("%s challenge failed: %w", c.Type, c.Error)
		}
	}
	return err
}

// Held reads when the Certificate autocert keeps for hostname from
// authority expires; an error when its file can't be read.
func (a *Authorities) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool, error) {
	var cache autocert.Cache = a.origin
	if m, ok := a.managers[authority]; ok {
		cache = m.Cache
	} else if authority != domain.AuthorityCloudflareOriginCA {
		return time.Time{}, false, nil
	}
	data, err := cache.Get(ctx, hostname)
	if errors.Is(err, autocert.ErrCacheMiss) {
		return time.Time{}, false, nil
	} else if err != nil {
		return time.Time{}, false, err
	}
	leaf, ok := leafOf(data)
	if !ok {
		return time.Time{}, false, nil
	}
	return leaf.NotAfter, true, nil
}

// leafOf is the first Certificate of data, a private key then a chain,
// leaf first, in PEM.
func leafOf(data []byte) (*x509.Certificate, bool) {
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		return leaf, err == nil
	}
	return nil, false
}

// Forget deletes hostname's Certificates and private keys, ECDSA and RSA,
// from every authority's directory, Cloudflare Origin CA's too.
// shortcut: autocert keeps what it has loaded in memory until restart, so
// hostname added again before that may get it back with no request.
func (a *Authorities) Forget(ctx context.Context, hostname string) error {
	release, err := installationstate.Lock(ctx, a.dataDir)
	if err != nil {
		return err
	}
	defer release()
	ctx = context.WithoutCancel(ctx)
	for authority := range a.managers {
		cache := a.cache(authority)
		for _, key := range []string{hostname, hostname + "+rsa"} {
			if err := cache.Delete(ctx, key); err != nil {
				return err
			}
		}
	}
	return a.forgetOrigin(ctx, hostname)
}

// GetCertificate is the HTTPS listener's lookup: a Domain's Certificate
// once it is issued, and the tls-alpn-01 challenge's while it is
// requested. Any other hostname fails the handshake. autocert's own host
// policy does not cover Certificates it holds already, hence this check.
func (a *Authorities) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	host := strings.ToLower(strings.TrimSuffix(hello.ServerName, "."))
	authority, issued := a.domains.Lookup(host)
	if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto {
		authority, issued = a.domains.Requested(host), true // the challenge
	}
	if authority == domain.AuthorityCloudflareOriginCA && issued {
		return a.originCertificate(host)
	}
	m, ok := a.managers[authority] // none for AuthorityNone
	if !ok || !issued {
		return nil, fmt.Errorf("no Certificate for %q", hello.ServerName)
	}
	// shortcut: a client without ECDSA makes autocert request an RSA
	// Certificate in the handshake; refuse such clients if that ever
	// strains the rate limits.
	return m.GetCertificate(hello)
}

// NextProtos is what the HTTPS listener offers: HTTP/2, HTTP/1.1 and the
// tls-alpn-01 challenge.
var NextProtos = []string{"h2", "http/1.1", acme.ALPNProto}
