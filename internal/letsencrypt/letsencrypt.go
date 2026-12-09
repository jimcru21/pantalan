// Package letsencrypt gets Domains their Certificates from Let's Encrypt,
// with autocert: one Manager per certificate authority, each caching its
// Certificates, private keys and ACME account key in its own directory
// (ADR 0006). It also supplies the HTTPS listener's certificate lookup
// and the HTTP listener's http-01 challenge handler. Only a hand check
// against Let's Encrypt staging covers the ACME conversation: CI has no
// ACME server.
package letsencrypt

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/pantalan/pantalan/internal/domain"
)

const stagingDirectory = "https://acme-staging-v02.api.letsencrypt.org/directory"

// Domains says which Certificate each hostname gets.
type Domains interface {
	// Lookup is the authority whose issued Certificate the HTTPS listener
	// serves for hostname, and false when it serves none.
	Lookup(hostname string) (authority domain.CertificateAuthority, issued bool)
	// Requested is the authority hostname gets its Certificate from, ""
	// when it is to get none.
	Requested(hostname string) domain.CertificateAuthority
}

// Authorities is Let's Encrypt and its staging environment.
type Authorities struct {
	managers map[domain.CertificateAuthority]*autocert.Manager
	domains  Domains
}

// New keeps each authority's files under dir/<authority>, and asks domains
// which hostnames it may request and serve a Certificate for.
func New(dir string, domains Domains) *Authorities {
	a := &Authorities{managers: map[domain.CertificateAuthority]*autocert.Manager{}, domains: domains}
	for authority, url := range map[domain.CertificateAuthority]string{
		domain.AuthorityLetsEncrypt:        autocert.DefaultACMEDirectory,
		domain.AuthorityLetsEncryptStaging: stagingDirectory,
	} {
		a.managers[authority] = &autocert.Manager{
			Prompt: autocert.AcceptTOS, // no contact email: none is sent
			Cache:  autocert.DirCache(filepath.Join(dir, string(authority))),
			HostPolicy: func(_ context.Context, host string) error {
				if domains.Requested(host) != authority {
					return fmt.Errorf("%s gets no Certificate from %s", host, authority)
				}
				return nil
			},
			Client: &acme.Client{DirectoryURL: url},
		}
	}
	return a
}

// Obtain requests hostname's Certificate from authority, unless it is
// held already, and returns when it expires.
func (a *Authorities) Obtain(_ context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	m, ok := a.managers[authority]
	if !ok {
		return time.Time{}, fmt.Errorf("no certificate authority %q", authority)
	}
	// autocert issues on a handshake only: make one up, from a client that
	// takes the ECDSA Certificate browsers get.
	cert, err := m.GetCertificate(&tls.ClientHelloInfo{
		ServerName:       hostname,
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
		CipherSuites:     []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
	})
	if err != nil {
		return time.Time{}, err
	}
	return cert.Leaf.NotAfter, nil
}

// Held reads when the Certificate autocert keeps for hostname from
// authority expires.
func (a *Authorities) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool) {
	m, ok := a.managers[authority]
	if !ok {
		return time.Time{}, false
	}
	data, err := m.Cache.Get(ctx, hostname) // the private key, then the chain, leaf first
	if err != nil {
		return time.Time{}, false
	}
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return time.Time{}, false
		}
		return leaf.NotAfter, true
	}
	return time.Time{}, false
}

// Forget deletes hostname's Certificates and private keys, ECDSA and RSA,
// from every authority's directory.
// shortcut: autocert keeps what it has loaded in memory until restart, so
// hostname added again before that may get it back with no request.
func (a *Authorities) Forget(ctx context.Context, hostname string) error {
	for _, m := range a.managers {
		for _, key := range []string{hostname, hostname + "+rsa"} {
			if err := m.Cache.Delete(ctx, key); err != nil {
				return err
			}
		}
	}
	return nil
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
	if authority == "" || !issued {
		return nil, fmt.Errorf("no Certificate for %q", hello.ServerName)
	}
	// shortcut: a client without ECDSA makes autocert request an RSA
	// Certificate in the handshake; refuse such clients if that ever
	// strains the rate limits.
	return a.managers[authority].GetCertificate(hello)
}

// HTTPHandler answers the http-01 challenge for a hostname being
// requested, from its authority, and hands every other request to
// fallback.
func (a *Authorities) HTTPHandler(fallback http.Handler) http.Handler {
	challenges := map[domain.CertificateAuthority]http.Handler{}
	for authority, m := range a.managers {
		challenges[authority] = m.HTTPHandler(fallback)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Host, ":")
		if h, ok := challenges[a.domains.Requested(strings.ToLower(host))]; ok && strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") {
			h.ServeHTTP(w, r)
			return
		}
		fallback.ServeHTTP(w, r)
	})
}

// NextProtos is what the HTTPS listener offers: HTTP/2, HTTP/1.1 and the
// tls-alpn-01 challenge.
var NextProtos = []string{"h2", "http/1.1", acme.ALPNProto}
