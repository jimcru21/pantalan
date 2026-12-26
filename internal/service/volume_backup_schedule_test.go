package service_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeBackupScheduleDoesNotReplayDowntimeAfterRestart(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	app := h.createApp(t, "scheduled")
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	deps := service.DeployerDeps{Apps: h.store, VolumeBackupSchedules: h.store, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler), Notifications: service.NewNotificationService(service.NotificationDeps{Repo: h.store, Now: func() time.Time { return now }})}
	d := service.NewDeployer(deps)
	if _, err := d.SetVolumeBackupSchedule(ctx, app.ID, domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: "02:00"}, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(75 * time.Minute)
	d = service.NewDeployer(deps)
	for range 2 {
		if err := d.CheckVolumeBackupSchedules(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.VolumeBackupSchedule(ctx, app.ID)
	if err != nil || got.LastSlot == nil || got.LastSlot.Status != domain.VolumeBackupSlotMissed || !got.LastSlot.ScheduledAt.Equal(now.Add(-15*time.Minute)) {
		t.Fatalf("missed restart window: %+v (%v)", got.LastSlot, err)
	}
	notices, err := deps.Notifications.List(ctx)
	if err != nil || len(notices) != 2 {
		t.Fatalf("want stale and missed notifications once: %+v (%v)", notices, err)
	}
}
