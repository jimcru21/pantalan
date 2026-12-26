package installationbackup

import (
	"archive/tar"
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
)

const (
	databaseName   = "pantalan.db"
	settingsName   = "settings.json"
	dashboardCert  = "tls/cert.pem"
	dashboardKey   = "tls/key.pem"
	maxSettings    = 64 << 10
	maxCertificate = 1 << 20
)

var certificateDirs = []string{
	"certs/" + string(domain.AuthorityLetsEncrypt),
	"certs/" + string(domain.AuthorityLetsEncryptStaging),
	"certs/" + string(domain.AuthorityCloudflareOriginCA),
}

type files map[string][]byte

// readFiles is allowlist-based: adding a file elsewhere in the data directory
// cannot add it to Installation Backups, even if it contains a private key.
func readFiles(dataDir string, out files) (files, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, errors.New("cannot open Installation Backup data directory")
	}
	defer root.Close()
	remaining := maxBytes - len(out[databaseName]) - len(out[settingsName])
	if remaining <= 0 {
		return nil, errors.New("Installation Backup exceeds the supported size")
	}
	read := func(name string) error {
		if len(out) >= maxFiles {
			return errors.New("Installation Backup has too many files")
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing or non-regular Installation Backup file: %s", name)
		}
		limit := min(remaining, maxCertificate)
		if info.Size() > int64(limit) {
			return fmt.Errorf("Installation Backup file exceeds the supported size: %s", name)
		}
		f, err := root.Open(name)
		if err != nil {
			return fmt.Errorf("cannot read Installation Backup file: %s", name)
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
		if err != nil || int64(len(data)) != info.Size() || len(data) > limit {
			return fmt.Errorf("cannot read complete Installation Backup file: %s", name)
		}
		remaining -= len(data)
		out[name] = data
		return nil
	}
	if ok, err := directory(root, "tls"); err != nil || !ok {
		return nil, errors.New("Dashboard TLS identity is missing or not a directory")
	}
	for _, name := range []string{dashboardCert, dashboardKey} {
		if err := read(name); err != nil {
			return nil, err
		}
	}
	if ok, err := directory(root, "certs"); err != nil || !ok {
		return out, err
	}
	for _, dir := range certificateDirs {
		if ok, err := directory(root, dir); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			return nil, fmt.Errorf("cannot list Installation Backup certificate directory: %s", dir)
		}
		for _, entry := range entries {
			if _, ok := certificateKind(dir, entry.Name()); ok {
				if err := read(path.Join(dir, entry.Name())); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

func directory(root *os.Root, name string) (bool, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() {
		return false, fmt.Errorf("cannot read Installation Backup directory: %s", name)
	}
	return true, nil
}

// The ACME caches store private keys and chains in one file, plus their
// account key. Transient ACME challenges are not backup members.
// Origin CA uses the same PEM layout and keeps an outstanding CSR's key.
func certificateKind(dir, name string) (keyOnly, allowed bool) {
	if !slices.Contains(certificateDirs, dir) || strings.Contains(name, "/") {
		return false, false
	}
	if dir == certificateDirs[2] {
		host, request := strings.CutSuffix(name, "+request")
		return request, cacheHostname(host)
	}
	if name == "acme_account+key" || name == "acme_account.key" {
		return true, true
	}
	host := strings.TrimSuffix(name, "+rsa")
	return false, cacheHostname(host)
}

func cacheHostname(host string) bool {
	return !strings.HasPrefix(host, ".") && !strings.ContainsAny(host, "+\\\x00") && domain.ValidateHostname(host) == nil
}

func memberLimit(name string) int {
	switch name {
	case databaseName:
		return maxBytes
	case settingsName:
		return maxSettings
	case dashboardCert, dashboardKey:
		return maxCertificate
	}
	if _, ok := certificateKind(path.Dir(name), path.Base(name)); ok && path.Clean(name) == name {
		return maxCertificate
	}
	return 0
}

func (f files) write(ctx context.Context, w *tar.Writer) error {
	for _, name := range slices.Sorted(maps.Keys(f)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		data := f[name]
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}); err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func readArchive(ctx context.Context, r *tar.Reader) (files, error) {
	entries := files{}
	remaining := int64(maxBytes)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := r.Next()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, errors.New("cannot authenticate or read Installation Backup contents; check for damage or truncation")
		}
		_, duplicate := entries[h.Name]
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || duplicate || h.Size > int64(memberLimit(h.Name)) || h.Size > remaining || len(entries) >= maxFiles {
			return nil, errors.New("Installation Backup contains an unexpected, duplicate or oversized member")
		}
		data := make([]byte, int(h.Size))
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, errors.New("cannot read complete Installation Backup member; check for damage or truncation")
		}
		entries[h.Name] = data
		remaining -= h.Size
	}
}

func (f files) validate(now time.Time) ([]string, error) {
	for _, name := range []string{databaseName, settingsName, dashboardCert, dashboardKey} {
		if len(f[name]) == 0 {
			return nil, fmt.Errorf("incomplete Installation Backup: missing %s", name)
		}
	}
	var settings map[string]string
	if err := json.Unmarshal(f[settingsName], &settings); err != nil {
		return nil, errors.New("invalid Installation Backup settings")
	}
	if err := config.CheckInstallationSettings(settings); err != nil {
		return nil, err
	}
	var expired []string
	check := func(name string, cert, key []byte) error {
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return fmt.Errorf("invalid or mismatched Certificate and private key: %s", name)
		}
		chainExpired := false
		for _, der := range pair.Certificate {
			c, err := x509.ParseCertificate(der)
			if err != nil {
				return fmt.Errorf("invalid Certificate chain: %s", name)
			}
			chainExpired = chainExpired || !now.Before(c.NotAfter)
		}
		if chainExpired {
			expired = append(expired, name)
		}
		return nil
	}
	if err := check(dashboardCert, f[dashboardCert], f[dashboardKey]); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(f)) {
		keyOnly, isCert := certificateKind(path.Dir(name), path.Base(name))
		if !isCert {
			continue
		}
		data := f[name]
		if keyOnly {
			if !privateKey(data) {
				return nil, fmt.Errorf("invalid Certificate request or ACME account key: %s", name)
			}
		} else if err := check(name, data, data); err != nil {
			return nil, err
		}
	}
	return expired, nil
}

func privateKey(data []byte) bool {
	block, rest := pem.Decode(data)
	if block == nil || len(strings.TrimSpace(string(rest))) != 0 {
		return false
	}
	switch block.Type {
	case "EC PRIVATE KEY":
		_, err := x509.ParseECPrivateKey(block.Bytes)
		return err == nil
	case "RSA PRIVATE KEY":
		_, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		return err == nil
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		_, ok := key.(crypto.Signer)
		return err == nil && ok
	}
	return false
}
