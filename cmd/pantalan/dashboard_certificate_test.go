package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/dashtls"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

func TestAFailedRenewalOfTheDashboardCertificateNotifies(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "tls")
	// 825-day certificate made 800 days ago: 25 days left.
	if _, err := dashtls.Generate(t.Context(), dataDir, time.Now().Add(-800*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	certs, _, err := dashtls.Open(t.Context(), dataDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// A file where the folder was: the new certificate can't be written.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	notifications := service.NewNotificationService(service.NotificationDeps{Repo: store, Now: time.Now, Log: slog.New(slog.DiscardHandler)})

	renewCertificate(t.Context(), slog.New(slog.DiscardHandler), certs, notifications)

	ns, err := notifications.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].Kind != "dashboard_certificate_failed" || ns[0].Subject.Name != "Dashboard certificate" ||
		!strings.HasPrefix(ns[0].Message, "The Dashboard certificate can't be renewed: ") {
		t.Errorf("Notifications = %+v, want one dashboard_certificate_failed", ns)
	}
}
