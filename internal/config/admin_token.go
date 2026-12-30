package config

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const adminTokenKey = "PANTALAN_ADMIN_TOKEN"

// InstalledAdminToken checks the file identity for every bearer request so
// the atomic replacement takes effect without a restart or a reload window.
// A missing or unreadable token never falls back to the startup credential.
func InstalledAdminToken(ctx context.Context, path string) func() string {
	var mu sync.Mutex
	var cached os.FileInfo
	var opened *os.File
	var token string
	context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if opened != nil {
			opened.Close()
		}
	})
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return ""
		}
		info, err := os.Lstat(path)
		if err != nil || !safeEnvironmentFile(info) {
			return ""
		}
		if cached != nil && os.SameFile(cached, info) && cached.Sys().(*syscall.Stat_t).Ctim == info.Sys().(*syscall.Stat_t).Ctim {
			return token
		}
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		var keep bool
		defer func() {
			if !keep {
				f.Close()
			}
		}()
		info, err = f.Stat()
		if err != nil || !safeEnvironmentFile(info) {
			return ""
		}
		data, err := readEnvironmentFile(f)
		if err != nil {
			return ""
		}
		var current string
		if err := walkEnvironmentFile(data, func(key, value, _ string) {
			if key == adminTokenKey {
				current = value
			}
		}); err != nil {
			return ""
		}
		// Pin the inode so two rapid replacements cannot recycle its identity.
		if opened != nil {
			opened.Close()
		}
		opened, cached, token, keep = f, info, current, true
		return token
	}
}

// RotateInstalledAdminToken replaces the Admin Token and journals the rotation
// in the installed settings. The caller holds the installer and Firewall locks.
func RotateInstalledAdminToken(path string, at time.Time, checkAccess func(string) error) (string, error) {
	dir := filepath.Dir(path)
	parent, err := os.Lstat(dir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0o022 != 0 || !ownedByCaller(parent) {
		return "", errors.New("the installed settings directory is missing or unsafe; check its ownership and permissions")
	}
	info, err := os.Lstat(path)
	if err != nil || !safeEnvironmentFile(info) || !ownedByCaller(info) {
		return "", errors.New("the installed settings file is missing or unsafe; check that it is a regular root:pantalan file with mode 0640")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open installed settings: %w", err)
	}
	data, err := readEnvironmentFile(file)
	file.Close()
	if err != nil {
		return "", err
	}

	var secret [32]byte
	rand.Read(secret[:])
	token := fmt.Sprintf("%x", secret)
	var next strings.Builder
	var journal []string
	var dataDir string
	found := false
	if err := walkEnvironmentFile(data, func(key, value, record string) {
		switch key {
		case adminTokenKey:
			if !found {
				fmt.Fprintf(&next, "%s=%s\n", adminTokenKey, token)
				found = true
			}
		case "PANTALAN_DATA_DIR":
			dataDir = value
			next.WriteString(record)
		case "":
			if id, _ := rotationEvent(record); id != "" {
				journal = append(journal, record)
			} else {
				next.WriteString(record)
			}
		default:
			next.WriteString(record)
		}
	}); err != nil {
		return "", err
	}
	if len(journal) > 0 {
		receipt := rotationReceipt(DataDir(func(string) string { return dataDir }))
		for i, record := range journal {
			if id, _ := rotationEvent(record); id == receipt {
				journal = journal[i+1:]
				break
			}
		}
	}
	var events strings.Builder
	for _, record := range journal {
		events.WriteString(record)
		if !strings.HasSuffix(record, "\n") {
			events.WriteByte('\n')
		}
	}
	// The token and a credential-free event are published by the same rename.
	fmt.Fprintf(&events, "%s%s %s\n", rotationEventPrefix, domain.NewID(), at.UTC().Format(time.RFC3339Nano))
	if !found || events.Len()+next.Len() > environmentFileLimit {
		return "", errors.New("the installed settings are missing the Admin Token assignment or would exceed the supported size")
	}
	directory, err := os.Open(dir)
	if err != nil {
		return "", fmt.Errorf("open installed settings directory: %w", err)
	}
	defer directory.Close()
	stage, err := os.CreateTemp(dir, ".pantalan.env.*")
	if err != nil {
		return "", fmt.Errorf("create replacement settings: %w", err)
	}
	defer os.Remove(stage.Name())
	if _, err = stage.WriteString(events.String()); err == nil {
		_, err = stage.WriteString(next.String())
	}
	owner := info.Sys().(*syscall.Stat_t)
	if err := errors.Join(err, stage.Chown(-1, int(owner.Gid)), stage.Chmod(0o640), stage.Sync(), stage.Close()); err != nil {
		return "", fmt.Errorf("write replacement settings: %w", err)
	}
	if err := checkAccess(stage.Name()); err != nil {
		return "", errors.New("the installed Pantalan service cannot read the replacement settings; check directory access and root:pantalan ownership")
	}
	if err := os.Rename(stage.Name(), path); err != nil {
		return "", fmt.Errorf("publish replacement settings: %w", err)
	}
	if err := directory.Sync(); err != nil {
		return "", errors.New("the replacement may already be active, but its durability could not be confirmed; address the filesystem error and rotate again before updating clients")
	}
	return token, nil
}

func safeEnvironmentFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm() & ^os.FileMode(0o640) == 0
}

func ownedByCaller(info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}
