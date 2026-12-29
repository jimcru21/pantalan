package service

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// webhookBackoff is the wait before each retry: a Notification gets
// len+1 attempts, then is dropped.
var webhookBackoff = []time.Duration{5 * time.Second, 30 * time.Second}

// testKind is the kind of the test message, which is no Notification.
const testKind domain.NotificationKind = "test"

// Webhook answers the Notification Webhook's host, "" when none is set.
// The URL itself is never answered: Discord's and Slack's carry a token.
func (s *NotificationService) Webhook(ctx context.Context) (string, error) {
	u, err := s.webhook(ctx)
	if u == nil || err != nil {
		return "", err
	}
	return u.Host, nil
}

// SetWebhook saves raw as the Notification Webhook, or turns it off when
// raw is empty, and answers its host.
func (s *NotificationService) SetWebhook(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	host := ""
	if raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", domain.InvalidField("url", "the Notification Webhook must be an absolute http or https URL")
		}
		host = u.Host
	}
	if err := s.repo.SetNotificationWebhook(ctx, raw); err != nil {
		return "", err
	}
	return host, nil
}

// TestWebhook sends a test message to the Notification Webhook, once,
// and answers why it failed, an ErrWebhook. It records no Notification.
func (s *NotificationService) TestWebhook(ctx context.Context) error {
	u, err := s.webhook(ctx)
	if err != nil {
		return err
	}
	if u == nil {
		return domain.InvalidField("url", "no Notification Webhook is set")
	}
	return s.webhookSender.Send(ctx, u, domain.Notification{
		Kind:      testKind,
		Message:   "A test message from Pantalan: Notifications will be sent here.",
		CreatedAt: s.now().UTC(),
	})
}

func (s *NotificationService) webhook(ctx context.Context) (*url.URL, error) {
	raw, err := s.repo.NotificationWebhook(ctx)
	if raw == "" || err != nil {
		return nil, err
	}
	return url.Parse(raw)
}

// sendToWebhook sends n to the Notification Webhook, if one is set, in
// the background, so a slow or broken one never holds up what failed.
func (s *NotificationService) sendToWebhook(ctx context.Context, n domain.Notification) {
	if s.webhookSender == nil {
		return
	}
	u, err := s.webhook(ctx)
	if err != nil {
		s.log.Error("read the notification webhook", "err", err)
	}
	if u == nil {
		return
	}
	go s.deliver(u, n)
}

// deliver tries to send n until one attempt succeeds, waiting
// webhookBackoff between them, then logs the last failure and drops it.
// Nothing outlives a restart.
func (s *NotificationService) deliver(u *url.URL, n domain.Notification) {
	for attempt := 0; ; attempt++ {
		err := s.webhookSender.Send(context.Background(), u, n)
		if err == nil {
			return
		}
		if attempt == len(webhookBackoff) {
			// The host only: the URL carries a token.
			s.log.Warn("notification not sent", "host", u.Host, "attempts", attempt+1, "err", err)
			return
		}
		<-s.after(webhookBackoff[attempt])
	}
}
