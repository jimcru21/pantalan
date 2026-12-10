package service

import (
	"context"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// How often the same failure of the same thing may notify, and how many
// Notifications are kept.
const (
	notifyEvery       = time.Hour
	keptNotifications = 100
)

// NotificationService keeps the Notifications. Notify is the one way
// one is recorded.
type NotificationService struct {
	repo NotificationRepository
	now  func() time.Time
}

func NewNotificationService(repo NotificationRepository, now func() time.Time) *NotificationService {
	return &NotificationService{repo: repo, now: now}
}

// Notify records a Notification of kind about subject, unless one of the
// same kind about the same subject was recorded in the last hour, and
// keeps only the newest hundred. A dropped repeat is no error. The Node's
// status getting worse has no hourly limit: each time is news.
func (s *NotificationService) Notify(ctx context.Context, kind domain.NotificationKind, subject domain.NotificationSubject, message string) error {
	now := s.now().UTC()
	n := domain.Notification{ID: domain.NewID(), Kind: kind, Subject: subject, Message: message, CreatedAt: now}
	since := now.Add(-notifyEvery)
	if kind == domain.NotificationNodeStatusWorse {
		since = now // none is recorded after now
	}
	// shortcut: the hour is checked against the kept Notifications, so a repeat whose last one was pushed out by 100 newer ones in the hour notifies again; keep a separate last-notified table if that floods.
	if _, err := s.repo.AddNotification(ctx, n, since, keptNotifications); err != nil {
		return fmt.Errorf("record notification: %w", err)
	}
	return nil
}

// List returns the Notifications, newest first.
func (s *NotificationService) List(ctx context.Context) ([]domain.Notification, error) {
	return s.repo.ListNotifications(ctx)
}

// Unseen counts the Notifications the Admin hasn't seen.
func (s *NotificationService) Unseen(ctx context.Context) (int, error) {
	return s.repo.CountUnseenNotifications(ctx)
}

// MarkAllSeen marks every Notification seen.
func (s *NotificationService) MarkAllSeen(ctx context.Context) error {
	return s.repo.MarkNotificationsSeen(ctx)
}
