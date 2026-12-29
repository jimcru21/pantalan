package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"golang.org/x/sys/unix"
)

const (
	rotationEventPrefix = "# Pantalan Admin Token rotation: "
	rotationReceiptFile = "admin-token-notification.receipt"
	rotationIDLength    = 26
)

func rotationEvent(record string) (string, time.Time) {
	raw, ok := strings.CutPrefix(record, rotationEventPrefix)
	if !ok {
		return "", time.Time{}
	}
	id, rawTime, ok := strings.Cut(strings.TrimSuffix(raw, "\n"), " ")
	if !ok || len(id) != rotationIDLength || strings.IndexFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '2' || r > '7')
	}) >= 0 {
		return "", time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, rawTime)
	if err != nil {
		return "", time.Time{}
	}
	return id, at
}

// AdminTokenJournal exposes only credential-free rotation events to the daemon.
type AdminTokenJournal struct {
	Path, DataDir string
	last          os.FileInfo
}

func (j *AdminTokenJournal) Pending() ([]domain.Notification, func() error, error) {
	info, err := os.Lstat(j.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if j.last != nil && os.SameFile(j.last, info) && j.last.Sys().(*syscall.Stat_t).Ctim == info.Sys().(*syscall.Stat_t).Ctim {
		return nil, nil, nil
	}
	events, err := readAdminTokenRotations(j.Path)
	if err != nil {
		return nil, nil, err
	}
	return events, func() error {
		if len(events) != 0 {
			if err := acknowledgeAdminTokenRotations(j.DataDir, events[len(events)-1].ID); err != nil {
				return err
			}
		}
		j.last = info
		return nil
	}, nil
}

func readAdminTokenRotations(path string) ([]domain.Notification, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !safeEnvironmentFile(info) {
		return nil, os.ErrPermission
	}
	data, err := readEnvironmentFile(file)
	if err != nil {
		return nil, err
	}
	var events []domain.Notification
	err = walkEnvironmentFile(data, func(key, _, record string) {
		if key == "" {
			if id, at := rotationEvent(record); id != "" {
				events = append(events, domain.AdminTokenRotated.Notification(id, at))
			}
		}
	})
	return events, err
}

// The advisory receipt lets the next rotation compact the settings journal.
func acknowledgeAdminTokenRotations(dataDir, id string) error {
	file, err := os.CreateTemp(dataDir, ".admin-token-receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(id)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dataDir, rotationReceiptFile))
}

func rotationReceipt(dataDir string) string {
	// The service owns this receipt; the root rotation command must not
	// follow a link or block on a nonregular file in that directory.
	fd, err := unix.Open(filepath.Join(dataDir, rotationReceiptFile), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	file := os.NewFile(uintptr(fd), rotationReceiptFile)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != rotationIDLength {
		return ""
	}
	var id [rotationIDLength]byte
	if _, err := io.ReadFull(file, id[:]); err != nil {
		return ""
	}
	return string(id[:])
}
