package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ErrWebhook is a Notification Webhook that couldn't be reached or didn't
// answer 2xx.
var ErrWebhook = errors.New("the Notification Webhook failed")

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
	return s.send(ctx, u, domain.Notification{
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
		err := s.send(context.Background(), u, n)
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

// send POSTs n to u, shaped for u's host. Its error names u's host, never
// u.
func (s *NotificationService) send(ctx context.Context, u *url.URL, n domain.Notification) error {
	body, err := json.Marshal(webhookBody(u, n))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %s: bad request", ErrWebhook, u.Host)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			if uerr.Timeout() {
				return fmt.Errorf("%w: %s didn't answer in time", ErrWebhook, u.Host)
			}
			err = uerr.Err // without the URL
		}
		return fmt.Errorf("%w: can't reach %s: %v", ErrWebhook, u.Host, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("%w: %s answered %s", ErrWebhook, u.Host, res.Status)
	}
	return nil
}

// discordMax is the most characters a Discord message holds.
const discordMax = 2000

// slackEscape escapes the characters Slack reads as markup.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// webhookBody is n as u's host takes it: a Discord message for a Discord
// webhook, a Slack message for a Slack incoming webhook, plain JSON for
// anything else.
func webhookBody(u *url.URL, n domain.Notification) any {
	switch host := u.Hostname(); {
	case (host == "discord.com" || host == "discordapp.com") && strings.HasPrefix(u.Path, "/api/webhooks/"):
		text := n.Message
		if r := []rune(text); len(r) > discordMax {
			text = string(r[:discordMax-1]) + "…"
		}
		// No mentions: an error message saying @everyone mustn't ping.
		return map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case host == "hooks.slack.com":
		return map[string]any{"text": slackEscape.Replace(n.Message)}
	default:
		return struct {
			Kind    domain.NotificationKind    `json:"kind"`
			Subject domain.NotificationSubject `json:"subject"`
			Message string                     `json:"message"`
			Time    time.Time                  `json:"time"`
		}{n.Kind, n.Subject, n.Message, n.CreatedAt}
	}
}
