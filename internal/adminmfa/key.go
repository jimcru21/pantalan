// Package adminmfa protects authenticator seeds with a dedicated Node key.
package adminmfa

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// KeyFilename is relative to the data directory. Recovery copies do not need it.
const KeyFilename = "admin-mfa.key"

// Key is the installation's authenticator key, kept separate from SQLite.
// A new key may only be provisioned during CLI-authorized enrollment with
// no existing authenticator. The running service never caches the key.
type Key struct{ Dir string }

const keySize = 32

// Retire removes an exposed or invalid key after revoking its authenticator.
// The next authorized enrollment provisions its replacement.
func (k Key) Retire() error {
	dir, err := os.Open(k.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Unlink(filepath.Join(k.Dir, KeyFilename)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return dir.Sync()
}

func (k Key) Seal(seed []byte, provision bool) ([]byte, error) {
	aead, err := k.cipher(provision)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, seed, nil), nil
}

func (k Key) Open(sealed []byte) ([]byte, error) {
	aead, err := k.cipher(false)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nil, sealed, nil)
}

func (k Key) cipher(provision bool) (cipher.AEAD, error) {
	path := filepath.Join(k.Dir, KeyFilename)
	key, err := readKey(path)
	if provision && errors.Is(err, os.ErrNotExist) {
		if err := k.provision(path); err != nil {
			return nil, fmt.Errorf("provision authenticator key: %w", err)
		}
		key, err = readKey(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read authenticator key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func readKey(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != keySize {
		return nil, errors.New("authenticator key must be a regular 32-byte file with mode 0600")
	}
	key := make([]byte, keySize)
	_, err = io.ReadFull(f, key)
	return key, err
}

func (k Key) provision(path string) error {
	f, err := os.CreateTemp(k.Dir, ".admin-mfa-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	var key [keySize]byte
	rand.Read(key[:])
	if _, err := f.Write(key[:]); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	dir, err := os.Open(k.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
