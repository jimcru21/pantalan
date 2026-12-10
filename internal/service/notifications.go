package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// How often the same failure of the same thing may notify, and how many
// Notifications are kept.
const (
	notifyEvery       = time.Hour
	keptNotifications = 100
)

type NotificationDeps struct {
	Repo NotificationRepository
	Now  func() time.Time
	// Webhook sends to the Notification Webhook.
	Webhook WebhookSender
	// After times the wait between attempts; nil is time.After.
	After func(time.Duration) <-chan time.Time
	Log   *slog.Logger
}

// NotificationService keeps the Notifications and sends them to the
// Notification Webhook. Notify is the one way one is recorded.
type NotificationService struct {
	repo          NotificationRepository
	now           func() time.Time
	webhookSender WebhookSender
	after         func(time.Duration) <-chan time.Time
	log           *slog.Logger
}

func NewNotificationService(deps NotificationDeps) *NotificationService {
	if deps.After == nil {
		deps.After = time.After
	}
	return &NotificationService{repo: deps.Repo, now: deps.Now, webhookSender: deps.Webhook, after: deps.After, log: deps.Log}
}

// Notify records a Notification of kind about subject, unless one of the
// same kind about the same subject was recorded in the last hour, and
// keeps only the newest hundred. A dropped repeat is no error. The Node's
// status getting worse has no hourly limit: each time is news. A recorded
// one is sent to the Notification Webhook in the background.
func (s *NotificationService) Notify(ctx context.Context, kind domain.NotificationKind, subject domain.NotificationSubject, message string) error {
	now := s.now().UTC()
	n := domain.Notification{ID: domain.NewID(), Kind: kind, Subject: subject, Message: message, CreatedAt: now}
	since := now.Add(-notifyEvery)
	if kind == domain.NotificationNodeStatusWorse {
		since = now // none is recorded after now
	}
	stored, err := s.repo.AddNotification(ctx, n, since, keptNotifications)
	if err != nil {
		return fmt.Errorf("record notification: %w", err)
	}
	if stored {
		s.sendToWebhook(ctx, n)
	}
	return nil
}

// projectName is the name of the Project with ID id for a Notification,
// or id when it can't be read: the Notification is recorded anyway.
func projectName(ctx context.Context, projects ProjectRepository, id string) string {
	if p, err := projects.GetProject(ctx, id); err == nil {
		return p.Name
	}
	return id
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
