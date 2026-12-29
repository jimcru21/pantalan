package config

import (
	"io"
	"os"
	"path/filepath"
	"strings"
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

// ReadAdminTokenRotations reads only credential-free event IDs and timestamps
// from the settings journal, never returning any setting values.
func ReadAdminTokenRotations(path string) ([]domain.Notification, error) {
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

// AcknowledgeAdminTokenRotations lets the next rotation compact the settings
// journal. SQLite commits the events before we publish this advisory receipt.
func AcknowledgeAdminTokenRotations(dataDir, id string) error {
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
