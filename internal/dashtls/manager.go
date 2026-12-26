package dashtls

import (
	"bytes"
	"context"
	"crypto"
	"crypto/tls"
	"errors"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/pantalan/pantalan/internal/installationstate"
)

// Manager serves the certificate in a directory and replaces it, without
// a restart, when it nears expiry.
type Manager struct {
	dataDir string
	cur     atomic.Pointer[Cert]
}

// Open loads the certificate in dataDir/tls, generating one first when
// there is none. generated reports whether it did.
func Open(ctx context.Context, dataDir string, now time.Time) (m *Manager, generated bool, err error) {
	release, err := installationstate.Lock(ctx, dataDir)
	if err != nil {
		return nil, false, err
	}
	defer release()
	dir := filepath.Join(dataDir, "tls")
	c, err := load(dir)
	if errors.Is(err, ErrNoCertificate) {
		c, err = generateNew(dir, now)
		generated = true
	}
	if err != nil {
		return nil, false, err
	}
	m = &Manager{dataDir: dataDir}
	m.cur.Store(c)
	return m, generated, nil
}

// OpenRestored loads the restored Dashboard identity without minting a new
// key when it is missing. Added Nodes already trust the restored key.
func OpenRestored(dataDir string) (*Manager, error) {
	c, err := load(filepath.Join(dataDir, "tls"))
	if err != nil {
		return nil, err
	}
	m := &Manager{dataDir: dataDir}
	m.cur.Store(c)
	return m, nil
}

// Current is the certificate being served.
func (m *Manager) Current() *Cert { return m.cur.Load() }

// GetCertificate serves the current certificate; it is meant for
// tls.Config.GetCertificate.
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return &m.cur.Load().tls, nil
}

// RenewIfExpiring replaces the certificate, on disk and in service, when
// fewer than RenewWithin remain at now. The new one is for the same key,
// so the Node agents, which trust the key (KeyPin), keep trusting it. renewed reports whether it did. On
// error the current certificate stays in service.
func (m *Manager) RenewIfExpiring(ctx context.Context, now time.Time) (renewed bool, err error) {
	if m.Current().Leaf().NotAfter.Sub(now) >= RenewWithin {
		return false, nil
	}
	release, err := installationstate.Lock(ctx, m.dataDir)
	if err != nil {
		return false, err
	}
	defer release()
	current := m.Current()
	if current.Leaf().NotAfter.Sub(now) >= RenewWithin {
		return false, nil
	}
	dir := filepath.Join(m.dataDir, "tls")
	onDisk, err := load(dir)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(onDisk.Leaf().RawSubjectPublicKeyInfo, current.Leaf().RawSubjectPublicKeyInfo) {
		return false, errors.New("the Dashboard certificate's key changed on disk; restart Pantalan before renewal")
	}
	c, err := generate(dir, now, current.tls.PrivateKey.(crypto.Signer))
	if err != nil {
		return false, err
	}
	m.cur.Store(c)
	return true, nil
}
