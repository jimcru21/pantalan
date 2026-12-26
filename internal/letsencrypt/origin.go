package letsencrypt

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
)

// Cloudflare Origin CA Certificates are signed through Pantalan (ADR
// 0015), so no autocert gets them: Request makes the key and its CSR
// here, and Install keeps what Cloudflare signed for it. Their files
// are in the Origin CA's own directory, as autocert's are: by hostname,
// the private key then the chain, and by hostname+requestSuffix, the key
// of the latest request.

const requestSuffix = "+request"

// Request makes and keeps a new ECDSA P-256 private key for hostname's
// Certificate from authority, Cloudflare Origin CA, and returns its CSR,
// in PEM. The Certificate held meanwhile stays served.
func (a *Authorities) Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) ([]byte, error) {
	if authority != domain.AuthorityCloudflareOriginCA {
		return nil, fmt.Errorf("%s needs no request: it signs its own", authority)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: hostname}, DNSNames: []string{hostname}}, key)
	if err != nil {
		return nil, err
	}
	release, err := installationstate.Lock(ctx, a.dataDir)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := a.origin.Put(context.WithoutCancel(ctx), hostname+requestSuffix, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}), nil
}

// Install keeps chain, in PEM, leaf first, as hostname's Certificate
// from authority, Cloudflare Origin CA, and returns when it expires. It
// must be signed for the key of hostname's latest Request.
func (a *Authorities) Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (time.Time, error) {
	if authority != domain.AuthorityCloudflareOriginCA {
		return time.Time{}, fmt.Errorf("%s installs its own Certificates", authority)
	}
	release, err := installationstate.Lock(ctx, a.dataDir)
	if err != nil {
		return time.Time{}, err
	}
	defer release()
	ctx = context.WithoutCancel(ctx)
	keyPEM, err := a.origin.Get(ctx, hostname+requestSuffix)
	if err != nil {
		return time.Time{}, fmt.Errorf("the key of %s's Certificate request: %w", hostname, err)
	}
	cert, err := tls.X509KeyPair(chain, keyPEM)
	if err != nil {
		return time.Time{}, fmt.Errorf("the Certificate signed for %s: %w", hostname, err)
	}
	if err := a.origin.Put(ctx, hostname, append(keyPEM, chain...)); err != nil {
		return time.Time{}, err
	}
	a.mu.Lock()
	delete(a.served, hostname)
	a.mu.Unlock()
	if err := a.origin.Delete(ctx, hostname+requestSuffix); err != nil {
		return time.Time{}, err
	}
	return cert.Leaf.NotAfter, nil
}

// Discard deletes hostname's Certificate from authority, Cloudflare
// Origin CA, and its keys, and returns its serial number in decimal; ""
// when none was held.
func (a *Authorities) Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (string, error) {
	if authority != domain.AuthorityCloudflareOriginCA {
		return "", fmt.Errorf("%s keeps its own Certificates", authority)
	}
	release, err := installationstate.Lock(ctx, a.dataDir)
	if err != nil {
		return "", err
	}
	defer release()
	ctx = context.WithoutCancel(ctx)
	serial := ""
	if data, err := a.origin.Get(ctx, hostname); err == nil {
		if leaf, ok := leafOf(data); ok {
			serial = leaf.SerialNumber.String()
		}
	} else if !errors.Is(err, autocert.ErrCacheMiss) {
		return "", err
	}
	return serial, a.forgetOrigin(ctx, hostname)
}

func (a *Authorities) forgetOrigin(ctx context.Context, hostname string) error {
	a.mu.Lock()
	delete(a.served, hostname)
	a.mu.Unlock()
	for _, key := range []string{hostname, hostname + requestSuffix} {
		if err := a.origin.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// originCertificate is hostname's Cloudflare Origin CA Certificate, read
// once from its file.
func (a *Authorities) originCertificate(hostname string) (*tls.Certificate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cert, ok := a.served[hostname]; ok {
		return cert, nil
	}
	data, err := a.origin.Get(context.Background(), hostname)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return nil, err
	}
	a.served[hostname] = &cert
	return &cert, nil
}
