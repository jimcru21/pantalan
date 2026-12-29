package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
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
	changes       *broadcaster
}

func NewNotificationService(deps NotificationDeps) *NotificationService {
	if deps.After == nil {
		deps.After = time.After
	}
	return &NotificationService{repo: deps.Repo, now: deps.Now, webhookSender: deps.Webhook, after: deps.After, log: deps.Log, changes: &broadcaster{subs: map[chan struct{}]struct{}{}}}
}

// Notify records a Notification of kind about subject, unless one of the
// same kind about the same subject was recorded in the last hour, and
// keeps only the newest hundred. Node status transitions and automatic
// Upgrade deferrals are already deduplicated by condition.
func (s *NotificationService) Notify(ctx context.Context, kind domain.NotificationKind, subject domain.NotificationSubject, message string) error {
	hourly := kind != domain.NotificationNodeStatusWorse && kind != domain.NotificationUpgradeDeferred && kind != domain.NotificationUpgradeFailed
	return s.notify(ctx, kind, subject, message, subject.ID, hourly)
}

// NotifyFailure is Notify with the hourly limit counted per failure of
// subject, whatever its kind: the same failure notifies at most once an
// hour, another one still does.
func (s *NotificationService) NotifyFailure(ctx context.Context, kind domain.NotificationKind, subject domain.NotificationSubject, failure, message string) error {
	return s.notify(ctx, kind, subject, message, subject.ID+"/"+failure, true)
}

func (s *NotificationService) notify(ctx context.Context, kind domain.NotificationKind, subject domain.NotificationSubject, message, limit string, hourly bool) error {
	now := s.now().UTC()
	n := domain.Notification{ID: domain.NewID(), Kind: kind, Subject: subject, Message: message, CreatedAt: now}
	since := now // none is recorded after now
	if hourly {
		since = now.Add(-notifyEvery)
	}
	stored, err := s.repo.AddNotification(ctx, n, limit, since, keptNotifications)
	if err != nil {
		return fmt.Errorf("record notification: %w", err)
	}
	if stored {
		s.changes.signal()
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

// MarkSeen marks the Notifications with ids seen: only those the Admin
// was shown, so one recorded since stays unseen. An unknown id (pruned
// since, say) is no error.
func (s *NotificationService) MarkSeen(ctx context.Context, ids []string) error {
	if err := s.repo.MarkNotificationsSeen(ctx, ids); err != nil {
		return err
	}
	s.changes.signal()
	return nil
}

// Clear removes only the named Notifications; it does not reset repeat limits.
func (s *NotificationService) Clear(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := s.repo.ClearNotifications(ctx, ids); err != nil {
		return err
	}
	s.changes.signal()
	return nil
}

// Changes subscribes to the Notifications changing: one is recorded, or
// some are marked seen or cleared. The channel holds one waiting signal; more while
// it waits are dropped, since they mean the same. stop unsubscribes.
func (s *NotificationService) Changes() (changed <-chan struct{}, stop func()) {
	return s.changes.subscribe()
}

// broadcaster signals each subscriber without ever waiting on one. It is
// in memory: only the running service records Notifications.
type broadcaster struct {
	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

func (b *broadcaster) subscribe() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	b.mu.Lock()
	b.subs[c] = struct{}{}
	b.mu.Unlock()
	return c, func() {
		b.mu.Lock()
		delete(b.subs, c)
		b.mu.Unlock()
	}
}

func (b *broadcaster) signal() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.subs {
		select {
		case c <- struct{}{}:
		default: // one is already waiting
		}
	}
}
